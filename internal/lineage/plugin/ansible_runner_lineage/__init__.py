"""ansible-runner plugin that writes lineage.json for terraform-provider-ansible.

ansible-runner loads every entry point in the ``ansible_runner.plugins`` group
when it is imported, and calls two module-level hooks:

* ``event_handler(runner_config, event_data)`` for every job event;
* ``status_handler(runner_config, status_data)`` for every status change.

On a terminal status (successful, failed, timeout, canceled, error) this
plugin writes ``lineage.json`` into ``runner_config.artifact_dir``. In
``ansible-runner worker`` mode the runner streams the artifact dir back after
the final status callback, so the lineage rides back to the provider with the
other artifacts.

The lineage never holds secrets on purpose: it records counts, host names, task
names, and a bounded failure message per failed host. Runner raises any
exception from a plugin straight into the run, so both hooks swallow their own
errors: a broken lineage must never fail a playbook run.
"""

import datetime
import json
import os
import sys
import threading

__all__ = ["event_handler", "status_handler"]

LINEAGE_VERSION = 1
FILE_NAME = "lineage.json"
RUN_ID_ENV = "ANSIBLE_TF_RUN_ID"
TERMINAL = frozenset(("successful", "failed", "timeout", "canceled", "error"))
COUNTERS = (
    ("ok", "ok"),
    ("changed", "changed"),
    ("failures", "failures"),
    ("dark", "unreachable"),
    ("skipped", "skipped"),
    ("rescued", "rescued"),
    ("ignored", "ignored"),
)
MAX_MSG = 512
MAX_FAILED_TASKS = 50

_lock = threading.Lock()
_runs = {}


def _now():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()


def _ident(runner_config, data):
    ident = getattr(runner_config, "ident", None)
    if ident is None and isinstance(data, dict):
        ident = data.get("runner_ident")
    return str(ident) if ident is not None else ""


def _run(ident):
    run = _runs.get(ident)
    if run is None:
        run = {
            "started": None,
            "stats": None,
            "artifact_data": None,
            "failed_tasks": [],
        }
        _runs[ident] = run
    return run


def _bounded(text):
    if text is None:
        return ""
    if not isinstance(text, str):
        try:
            text = json.dumps(text, default=str)
        except Exception:  # noqa: BLE001
            text = str(text)
    if len(text) > MAX_MSG:
        return text[: MAX_MSG - 3] + "..."
    return text


def _failure_msg(res):
    if not isinstance(res, dict):
        return ""
    if "censored" in res:
        return _bounded(res.get("censored"))
    for key in ("msg", "reason", "stderr", "module_stderr"):
        if res.get(key):
            return _bounded(res.get(key))
    return ""


def event_handler(runner_config, event_data):
    try:
        _event(runner_config, event_data)
    except Exception:  # noqa: BLE001
        pass


def _event(runner_config, event_data):
    if not isinstance(event_data, dict):
        return
    name = event_data.get("event")
    data = event_data.get("event_data") or {}
    with _lock:
        run = _run(_ident(runner_config, event_data))
        if run["started"] is None and name == "playbook_on_start":
            run["started"] = event_data.get("created") or _now()
        if name == "playbook_on_stats":
            keys = [k for k, _ in COUNTERS] + ["processed"]
            run["stats"] = {k: dict(data.get(k) or {}) for k in keys}
            run["artifact_data"] = data.get("artifact_data") or None
        elif name in ("runner_on_failed", "runner_on_unreachable"):
            if data.get("ignore_errors"):
                return
            if len(run["failed_tasks"]) >= MAX_FAILED_TASKS:
                return
            run["failed_tasks"].append(
                {
                    "host": data.get("host") or "",
                    "task": data.get("task") or "",
                    "unreachable": name == "runner_on_unreachable",
                    "msg": _failure_msg(data.get("res")),
                }
            )


def _runner_rc():
    """Best effort: the Runner sets self.rc before its final status_callback.

    Runner passes only (runner_config, status_data) to plugins, so look one or
    two frames up for the Runner object. lineage.Read in the provider replaces
    this value with the rc artifact file whenever that file exists.
    """
    try:
        frame = sys._getframe(2)
    except Exception:  # noqa: BLE001
        return None
    for _ in range(4):
        if frame is None:
            return None
        obj = frame.f_locals.get("self")
        rc = getattr(obj, "rc", None)
        if isinstance(rc, int) and not isinstance(rc, bool):
            return rc
        frame = frame.f_back
    return None


def _run_id(runner_config, ident):
    run_id = os.environ.get(RUN_ID_ENV)
    if not run_id:
        env = getattr(runner_config, "env", None)
        if isinstance(env, dict):
            run_id = env.get(RUN_ID_ENV)
    return run_id or ident


def _runner_version():
    try:
        from importlib.metadata import version

        return version("ansible-runner")
    except Exception:  # noqa: BLE001
        return ""


def status_handler(runner_config, status_data):
    try:
        _status(runner_config, status_data)
    except Exception:  # noqa: BLE001
        pass


def _status(runner_config, status_data):
    if not isinstance(status_data, dict):
        return
    status = status_data.get("status")
    ident = _ident(runner_config, status_data)
    with _lock:
        run = _run(ident)
        if status == "starting" and run["started"] is None:
            run["started"] = _now()
        if status not in TERMINAL:
            return
        # In `ansible-runner process` the config is a MockConfig without
        # artifact_dir: nothing to write there.
        artifact_dir = getattr(runner_config, "artifact_dir", None)
        if not artifact_dir:
            return
        lineage = _lineage(runner_config, ident, status, run)
    _write(artifact_dir, lineage)


def _lineage(runner_config, ident, status, run):
    raw = run["stats"] or {}
    hosts = set()
    for key in raw:
        hosts.update(raw.get(key, {}).keys())
    stats = {}
    for host in sorted(hosts):
        stats[host] = {out: int(raw.get(key, {}).get(host, 0) or 0) for key, out in COUNTERS}
    playbook = getattr(runner_config, "playbook", None)
    if not isinstance(playbook, str):
        playbook = ""
    return {
        "lineage_version": LINEAGE_VERSION,
        "source": "plugin",
        "run_id": _run_id(runner_config, ident),
        "ident": ident,
        "playbook": playbook,
        "status": status,
        "rc": _runner_rc(),
        "started": run["started"] or "",
        "finished": _now(),
        "stats": stats,
        "changed_hosts": [h for h in sorted(stats) if stats[h]["changed"] > 0],
        "failed_hosts": [h for h in sorted(stats) if stats[h]["failures"] > 0],
        "unreachable_hosts": [h for h in sorted(stats) if stats[h]["unreachable"] > 0],
        "failed_tasks": list(run["failed_tasks"]),
        "artifact_data": run["artifact_data"],
        "runner_version": _runner_version(),
    }


def _write(artifact_dir, lineage):
    os.makedirs(artifact_dir, exist_ok=True)
    path = os.path.join(artifact_dir, FILE_NAME)
    tmp = path + ".tmp"
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        json.dump(lineage, f, default=str, sort_keys=True)
    os.replace(tmp, path)
