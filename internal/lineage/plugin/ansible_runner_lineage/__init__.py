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

Run lineage: the run's own run_id, parent_run_id, root_run_id, depth,
max_depth and budget come from the ``tfansible_*`` extra variables (read from
``<private_data_dir>/env/extravars`` and ``runner_config.extra_vars``, never
from the environment). Spawns: a ``runner_on_ok`` or ``runner_on_failed``
whose result carries a ``tfansible_spawn`` object (the tfansible.harness.spawn
module's return; also inside looped ``results``, since a looped task's final
event may be ``runner_on_failed`` while some items were accepted) is recorded
in ``spawns`` with the task that spawned it. The record keeps
``{child_run_id, playbook, depth, max_depth, budget}``, ``status`` (``ok``
when absent; ``failed`` for a rejected spawn), ``message`` (the rejection
reason, when given) and ``request`` (an accepted spawn's request, when it is
an object). A record is taken once per child_run_id (the first wins). Only
the child_run_id of a record with status ``ok`` goes into ``children``. The
contract is collections/ansible_collections/tfansible/harness/README.md
("Contract: the tfansible_spawn result").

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
# exec.ExtraVar* in the provider.
EV_RUN_ID = "tfansible_run_id"
EV_PARENT_RUN_ID = "tfansible_parent_run_id"
EV_ROOT_RUN_ID = "tfansible_root_run_id"
EV_DEPTH = "tfansible_depth"
EV_MAX_DEPTH = "tfansible_max_depth"
EV_BUDGET = "tfansible_budget"
SPAWN_KEY = "tfansible_spawn"
SPAWN_OK = "ok"
SPAWN_TASK_FIELDS = ("task", "task_uuid", "task_action", "play_uuid", "host")
MAX_SPAWNS = 1000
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
            "spawns": [],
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


def _int(value):
    if isinstance(value, bool):
        return 0
    if isinstance(value, int):
        return value
    if isinstance(value, float) and value.is_integer():
        return int(value)
    if isinstance(value, str):
        try:
            return int(value.strip())
        except ValueError:
            return 0
    return 0


def _str(value):
    return value if isinstance(value, str) else ""


def _spawn(value):
    if not isinstance(value, dict):
        return None
    child = value.get("child_run_id")
    if not isinstance(child, str) or not child:
        return None
    spawn = {
        "child_run_id": child,
        "playbook": _str(value.get("playbook")),
        "depth": _int(value.get("depth")),
        "max_depth": _int(value.get("max_depth")),
        "budget": _int(value.get("budget")),
        "status": _str(value.get("status")) or SPAWN_OK,
    }
    message = _str(value.get("message"))
    if message:
        spawn["message"] = message
    request = value.get("request")
    if isinstance(request, dict):
        spawn["request"] = dict(request)
    return spawn


def _spawns_from_result(res):
    """tfansible_spawn of the result itself, then of each looped item, from a
    runner_on_ok or runner_on_failed res."""
    if not isinstance(res, dict):
        return []
    found = [_spawn(res.get(SPAWN_KEY))]
    items = res.get("results")
    if isinstance(items, list):
        found.extend(_spawn(i.get(SPAWN_KEY)) for i in items if isinstance(i, dict))
    return [s for s in found if s is not None]


def _record_spawns(run, data):
    for spawn in _spawns_from_result(data.get("res")):
        if len(run["spawns"]) >= MAX_SPAWNS:
            return
        if any(s["child_run_id"] == spawn["child_run_id"] for s in run["spawns"]):
            continue
        for field in SPAWN_TASK_FIELDS:
            spawn[field] = _str(data.get(field))
        run["spawns"].append(spawn)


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
        elif name == "runner_on_ok":
            _record_spawns(run, data)
        elif name in ("runner_on_failed", "runner_on_unreachable"):
            if name == "runner_on_failed":
                _record_spawns(run, data)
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


def _extra_vars(runner_config):
    """Best effort: env/extravars (JSON as the provider writes it, else YAML
    when PyYAML is importable), overlaid with runner_config.extra_vars when it
    is a dict (runner passes it after -e @env/extravars, so it wins)."""
    out = {}
    pdd = getattr(runner_config, "private_data_dir", None)
    if isinstance(pdd, str) and pdd:
        try:
            with open(os.path.join(pdd, "env", "extravars"), encoding="utf-8") as f:
                text = f.read()
            try:
                loaded = json.loads(text)
            except ValueError:
                import yaml  # noqa: PLC0415

                loaded = yaml.safe_load(text)
            if isinstance(loaded, dict):
                out.update(loaded)
        except Exception:  # noqa: BLE001
            pass
    extra = getattr(runner_config, "extra_vars", None)
    if isinstance(extra, dict):
        out.update(extra)
    return out


def _run_id(runner_config, ident, extra_vars):
    run_id = extra_vars.get(EV_RUN_ID)
    if isinstance(run_id, str) and run_id:
        return run_id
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
    extra_vars = _extra_vars(runner_config)
    run_id = _run_id(runner_config, ident, extra_vars)
    parent = _str(extra_vars.get(EV_PARENT_RUN_ID))
    root = _str(extra_vars.get(EV_ROOT_RUN_ID)) or (run_id if not parent else "")
    spawns = [dict(s) for s in run["spawns"]]
    children = []
    for s in spawns:
        if s.get("status") == SPAWN_OK and s["child_run_id"] not in children:
            children.append(s["child_run_id"])
    return {
        "lineage_version": LINEAGE_VERSION,
        "source": "plugin",
        "run_id": run_id,
        "parent_run_id": parent,
        "root_run_id": root,
        "depth": _int(extra_vars.get(EV_DEPTH)),
        "max_depth": _int(extra_vars.get(EV_MAX_DEPTH)),
        "budget": _int(extra_vars.get(EV_BUDGET)),
        "children": children,
        "spawns": spawns,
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
