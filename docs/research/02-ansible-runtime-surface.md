# 02 — Ansible runtime and distributed surface area (Lane 2)

Status: research only. No Go code. Research date 2026-11-04.
Sources were read from shallow clones of the upstream repos (HEADs listed below) plus PyPI JSON and vendor docs. Where I cite `devel`/`main` paths, the line-level behavior was read at these commits:

| Repo | Latest release (PyPI / GitHub) | Release date | HEAD read |
|---|---|---|---|
| ansible/ansible-runner | 2.4.3 (`requires_python >=3.9` on PyPI; `devel` pyproject says `>=3.10`) | 2026-03-16 (PyPI upload) | `fb826c2` 2026-09-10 |
| ansible/ansible-builder | 3.2.0 (`>=3.11`) | 2026-10-13 | `2f793bf` 2026-10-27 |
| ansible/receptor (+ receptorctl) | v1.6.9 / receptorctl 1.6.9 (`>=3.10`) | 2026-09-18 | `6940312` 2026-11-04 |
| ansible/ansible-navigator | 26.10.0 (`>=3.10`) | 2026-10-12 | `b412709` |
| ansible/ansible-rulebook | 1.3.2 (`>=3.9`) | 2026-09-25 | `a8e9df8` |

PyPI: https://pypi.org/pypi/ansible-runner/json, https://pypi.org/pypi/ansible-builder/json, https://pypi.org/pypi/receptorctl/json, https://pypi.org/pypi/ansible-navigator/json, https://pypi.org/pypi/ansible-rulebook/json. Receptor release assets: https://github.com/ansible/receptor/releases/tag/v1.6.9.

---

## 0. Headline findings that affect the locked decisions

1. **ansible-runner does not run on native Windows.** `src/ansible_runner/utils/__init__.py` does `import fcntl` and `import pwd` at module top (POSIX-only stdlib modules); pyproject classifier is `Operating System :: POSIX` only; ansible-core itself states "Windows without WSL is not natively supported as a control node". Sources: https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/utils/__init__.py, https://github.com/ansible/ansible-runner/blob/devel/pyproject.toml, https://docs.ansible.com/ansible/latest/installation_guide/intro_installation.html. Also the container wrapper calls `os.getuid()` for Docker (`--user=...`), which does not exist on Windows: https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/config/_base.py (`wrap_args_for_containerization`).
   **Consequence (does not break the decisions, but constrains implementation):** "Windows as controller host" is only achievable if the *provider* (Go, runs natively on Windows) never needs Python ansible-runner on the host. The clean way is: **the provider implements the `transmit` and `process` halves of the runner streaming protocol in Go** (spec in §1.7, it is small) and always runs `ansible-runner worker` *inside the EE* — either as a one-shot container or via a receptor mesh. This makes "local", "container" and "receptor" execution targets the same wire protocol. A "local" target on a Windows controller would then mean "local container engine" (Docker Desktop / WSL), not a native Python process.

2. **The "lineage plugin in the base EE image" only fires if ansible-runner itself runs inside the EE.** Runner plugins are loaded via `importlib_metadata.entry_points(group='ansible_runner.plugins')` in the process that imports `ansible_runner` (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/__init__.py). In classic `ansible-runner run --process-isolation --container-image X`, runner runs on the *host* and only `ansible-playbook` runs in the container (`podman|docker run --rm ... <image> ansible-playbook ...`, see `wrap_args_for_containerization`); the host's plugins fire, the image's do not. In `ansible-runner worker` mode inside the EE (the AWX/receptor model, and the model recommended in finding 1), the image's plugins fire. **This strongly favors the "worker-in-EE" execution model for every target.**

3. **Plugins have only two hooks: `status_handler(runner_config, status_data)` and `event_handler(runner_config, event_data)`.** There is no plugin `artifacts_handler` (that is a Python-API callback, not a plugin hook). See `Runner.event_callback` / `Runner.status_callback` (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/runner.py) and `docs/external_interface.rst` (https://github.com/ansible/ansible-runner/blob/devel/docs/external_interface.rst). The task brief's "artifacts_handler" plugin hook does not exist; the lineage plugin must write its output into `runner_config.artifact_dir` from `status_handler` on the terminal status — that file then rides back in the artifacts zip (ordering proven in §1.6).

4. **Secrets leak surface:** the `starting` status message includes `command`, `env`, `cwd` (runner.py `status_callback`), and the `artifacts/<ident>/command` file contains `{"command","cwd","env"}`; containerized runs also write `artifacts/<ident>/env.list` with every env var as `K=V`. Source: https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/runner.py. **Do not pass Vault-ephemeral secrets via `envvars`.** Prefer `env/passwords` / vault password file in `env/` or (better) a FIFO; and set `suppress_env_files`. This matters for the "Vault is an EPHEMERAL" decision.

5. **ansible-builder requires RPM/dnf base images** ("Non-RPM images (Debian, Ubuntu, Alpine, etc.) are not supported"): https://github.com/ansible/ansible-builder/blob/devel/docs/definition.rst. PowerShell is installable on RHEL/UBI 8/9/10 via packages.microsoft.com RPM (https://learn.microsoft.com/en-us/powershell/scripting/install/install-rhel), so pwsh-in-EE is fine (§2.6).

6. **Docs vs code discrepancy:** runner docs say `status` file is one of `success|failed|timeout`; code writes `successful|failed|timeout|canceled` (runner.py lines ~358-364). Trust code.

---

## 1. ansible-runner

Docs: https://ansible.readthedocs.io/projects/runner/en/latest/ (source rst: https://github.com/ansible/ansible-runner/tree/devel/docs). Current release 2.4.3 (PyPI). Python: PyPI metadata `>=3.9`; devel `>=3.10` (https://github.com/ansible/ansible-runner/blob/devel/pyproject.toml). Latest devel commit removed the `python-daemon` dependency (`fb826c2`, "Remove the python-daemon dependency (#1547)"). Native Windows: **no** (finding 1).

### 1.1 Input directory ("private data dir") layout

From https://github.com/ansible/ansible-runner/blob/devel/docs/intro.rst and demo tree https://github.com/ansible/ansible-runner/tree/devel/demo:

```
<private_data_dir>/
├── env/
│   ├── envvars      # YAML/JSON map: env vars ADDED to inherited env
│   ├── extravars    # YAML/JSON map: passed as -e
│   ├── passwords    # YAML/JSON map: regex-of-prompt -> response (pexpect)
│   ├── cmdline      # raw string of extra ansible-playbook args (lower priority than runner's own; can't override inventory/limit)
│   ├── settings     # runner's own settings (below)
│   └── ssh_key      # single private key; runner wraps the call in ssh-agent
├── inventory/       # file, script, or dir (absolute path recommended)
├── project/         # playbook root; becomes CWD (/runner/project in containers)
├── roles/           # for `--role` execution (runner synthesizes a playbook)
├── artifacts/       # output (see 1.2)
└── profiling_data/  # optional resource profiling
```

Every `env/*` file may be a **named pipe** (docs: "Each of these files can also be represented by a named pipe"). Note `stream_dir` *skips FIFOs* when zipping for transmit (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/utils/streaming.py), so FIFOs do not survive the remote/worker path — secrets must be real file content in the stream (they're in the stream either way; the stream itself must be the protected channel).

`env/settings` keys (docs §runnersettings + code): `idle_timeout` (600), `job_timeout` (3600), `pexpect_timeout` (10), `pexpect_use_poll` (True), `suppress_output_file` (False), `suppress_ansible_output` (False), `fact_cache` ('fact_cache'), `fact_cache_type` ('jsonfile'), `process_isolation` (False), `process_isolation_executable` (docs say `bwrap`; **code default is `podman`**, https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/defaults.py), `process_isolation_path` (/tmp), `process_isolation_hide_paths|show_paths|ro_paths` (bwrap only), `container_volume_mounts`, and also `container_image` and `container_auth_data` are read from settings (`_base.py` line ~231; `execution_environments.rst`).

### 1.2 Artifacts layout

Per run, `artifacts/<ident>/` (ident = caller-supplied or uuid4). Files written by code (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/runner.py, https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/config/_base.py):

| Path | Content |
|---|---|
| `command` | JSON `{"command":[...], "cwd": "...", "env": {...}}` (contains env — sensitive) |
| `job_events/<counter>-<uuid>.json` | one JSON event per file (written atomically via `.tmp` + rename) |
| `job_events/<uuid>-partial.json` | transient partial written by the display callback; merged and removed |
| `stdout` / `stderr` | raw text (unless `suppress_output_file`) |
| `rc` | integer exit code (254 on timeout/cancel) |
| `status` | `successful` \| `failed` \| `timeout` \| `canceled` |
| `fact_cache/<host>` | jsonfile fact cache (sets `ANSIBLE_CACHE_PLUGIN_CONNECTION`) |
| `env.list` | containerized only: `K=V` lines passed via `--env-file` (sensitive) |
| `callback/` | containerized only: copy of runner's `awx_display` callback, mounted at `/runner/artifacts/<ident>/callback` |
| `ssh_key_data` | FIFO/file for ssh-agent when `ssh_key` provided |
| `profiling_data/*.json` (under private dir) | RFC 7464 JSON text sequences of cpu/memory/pids per task (only if profiling on) |

`rotate_artifacts=N` keeps N artifact dirs.

### 1.3 Status values

`starting` → `running` → one of `successful|failed|timeout|canceled` (runner.py). Streaming layers add `error` with `job_explanation` and optional `result_traceback` (streaming.py). Status messages: `{"status": "...", "runner_ident": "..."}`; `starting` adds `command`, `env`, `cwd`.

### 1.4 Job events — every type and its shape

Emitted by the `awx_display` stdout callback (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/display_callback/callback/awx_display.py). The callback encodes each event as base64 JSON inside ANSI escape sequences in stdout (`\x1b[K` … `\x1b[<n>D` … `\x1b[K`) which runner's `OutputEventFilter` decodes — **the provider must never parse this; read job_events or the worker stream.**

Envelope (every event; from `get_begin_dict` + `Runner.event_callback`):

```json
{
  "uuid": "…", "counter": 5, "parent_uuid": "…",   // parent = task_uuid|play_uuid|playbook_uuid
  "event": "runner_on_ok",
  "stdout": "…", "start_line": 5, "end_line": 7,
  "pid": 10640, "created": "ISO-8601",
  "runner_ident": "…",
  "verbosity": 0,                                   // only on some events
  "job_id": 1, "ad_hoc_command_id": 1, "project_update_id": 1,   // only if env JOB_ID/AD_HOC_COMMAND_ID/PROJECT_UPDATE_ID set
  "event_data": { … }
}
```

Global context merged into every `event_data` when in scope: `playbook`, `playbook_uuid`, `play`, `play_uuid`, `play_pattern`, `task`, `task_uuid`, `task_action`, `resolved_action`, `task_args` (only if `DISPLAY_ARGS_TO_STDOUT`), `task_path`, `role`, `resolved_role`, `pid`.

Event types and their specific `event_data` keys:

| event | specific keys |
|---|---|
| `playbook_on_start` | (uuid = generated playbook_uuid) |
| `playbook_on_vars_prompt` | `varname, private, prompt, encrypt, confirm, salt_size, salt, default, unsafe` |
| `playbook_on_include` | `included_file` |
| `playbook_on_play_start` | `name, pattern, uuid` (uuid may get `_N` suffix under free strategy/serial) |
| `playbook_on_import_for_host`, `playbook_on_not_import_for_host`, `playbook_on_setup` | none (legacy, "Not used by Ansible 2.x") |
| `playbook_on_task_start` | `name, is_conditional, uuid` (also used for handlers & cleanup tasks with `is_conditional: true`) |
| `playbook_on_no_hosts_matched`, `playbook_on_no_hosts_remaining` | none |
| `playbook_on_notify` | `host, handler` |
| `playbook_on_stats` | `changed, dark, failures, ignored, ok, processed, rescued, skipped` (each `{host: count}`), `artifact_data` (= `set_stats` data under `_run`) |
| `runner_on_start` | `host` |
| `runner_on_ok` | `host, remote_addr, res, start, end, duration, event_loop` (`ansible_env` stripped from setup facts) |
| `runner_on_failed` | `host, remote_addr, res, start, end, duration, ignore_errors, event_loop` |
| `runner_on_skipped` | `host, remote_addr, start, end, duration, event_loop` |
| `runner_on_unreachable` | `host, remote_addr, res, start, end, duration` |
| `runner_on_no_hosts` | (legacy) |
| `runner_on_async_poll` / `runner_on_async_ok` / `runner_on_async_failed` | `host, res, jid` (legacy per comments) |
| `runner_on_file_diff` | `host, diff` |
| `runner_item_on_ok` / `runner_item_on_failed` / `runner_item_on_skipped` | `host, res` |
| `runner_retry` | `host, res` |
| `verbose`, `debug`, `deprecated`, `warning`, `system_warning`, `error` | events synthesized for display output without a callback event |
| `keepalive` | worker stream only: `{"event":"keepalive","counter":0,"uuid":0}` |

Size/redaction controls: `res` replaced by `{"censored": "..."}` for `no_log`; `res` dropped if `len(str(res)) > MAX_EVENT_RES` (default 700000) except stats; env `RUNNER_OMIT_EVENTS` / `RUNNER_ONLY_FAILED_EVENTS` (API: `omit_event_data`, `only_failed_event_data`). The string `runner_on_item_failed` is referenced but not emitted.

Examples of full JSON (task_start, stats) are in https://github.com/ansible/ansible-runner/blob/devel/docs/intro.rst §artifactevents. I did not run a playbook to capture a fresh sample (see "could not verify").

### 1.5 Python API

`ansible_runner.run(**kwargs) -> Runner`, `ansible_runner.run_async(**kwargs) -> (threading.Thread, Runner)`, `ansible_runner.interface.init_runner(**kwargs) -> Runner|Transmitter|Worker|Processor`; also `run_command[_async]`, `get_plugin_docs[_async]`, `get_plugin_list`, `get_role_list`, `get_role_argspec`, `get_inventory`, `get_ansible_config`. Source: https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/interface.py, https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/__init__.py.

`run()` kwargs (docstring + `BaseConfig.__init__`): `private_data_dir, ident, json_mode, playbook (path|list of plays), module, module_args, host_pattern, inventory (path|dict|INI str|list), role, roles_path, envvars, extravars, passwords, settings, ssh_key, cmdline, suppress_env_files, limit, forks, verbosity, quiet, artifact_dir, project_dir, rotate_artifacts, timeout, streamer ('transmit'|'worker'|'process'), _input, _output, event_handler, cancel_callback, finished_callback, status_handler, artifacts_handler, process_isolation, process_isolation_executable, process_isolation_path, process_isolation_hide_paths, process_isolation_show_paths, process_isolation_ro_paths, container_image, container_volume_mounts, container_options, container_workdir, container_auth_data ({host,username,password,verify_ssl}), host_cwd, directory_isolation_base_path, fact_cache, fact_cache_type, omit_event_data, only_failed_event_data, check_job_event_data, keepalive_seconds, debug, logfile, ignore_logging`.

Callback signatures: `event_handler(event_data) -> bool` (False = don't write the event file), `status_handler(status_data, runner_config)`, `artifacts_handler(artifact_dir)`, `cancel_callback() -> bool`, `finished_callback(runner)`.

### 1.6 Plugin interface (entry-point group `ansible_runner.plugins`)

Loaded at `import ansible_runner`: `plugins = {ep.name: ep.load() for ep in entry_points(group='ansible_runner.plugins')}`. Each loaded object must expose module-level `status_handler(runner_config, status_data)` and `event_handler(runner_config, event_data)`. Exceptions propagate ("If there are any errors in your plugin they will be raised immediately and Runner will fail"). Sources: https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/__init__.py, https://github.com/ansible/ansible-runner/blob/devel/docs/external_interface.rst. Reference plugins: https://github.com/ansible/ansible-runner-http, https://github.com/ansible/ansible-runner-zeromq.

Ordering inside `Runner.run()` (runner.py): final `status_callback(...)` (plugins called) → write `status` and `rc` files → `artifacts_handler(artifact_dir)` (in worker mode this zips and streams the artifact dir) → `finished_callback`. Therefore a file written into `runner_config.artifact_dir` from the plugin's `status_handler` on a terminal status **is included in the streamed artifacts**. In `process` mode the plugin also fires, but `runner_config` is a `MockConfig` (only `settings, command, cwd, env`; no `artifact_dir`) — the plugin must guard (`getattr(runner_config, "artifact_dir", None)`).

Minimal lineage plugin (illustrative only; lives in the base EE image, not in this repo):

```toml
# pyproject.toml of package "tf_lineage"
[project]
name = "tf-lineage"
version = "0.1.0"
[project.entry-points."ansible_runner.plugins"]
tf_lineage = "tf_lineage"
```

```python
# tf_lineage/__init__.py
import json, os
_events = []
TERMINAL = {"successful", "failed", "timeout", "canceled", "error"}

def event_handler(runner_config, event_data):
    if event_data.get("event") in ("runner_on_ok", "runner_on_failed", "runner_on_unreachable", "playbook_on_stats"):
        ed = event_data.get("event_data", {})
        _events.append({"event": event_data["event"], "host": ed.get("host"),
                        "task_uuid": ed.get("task_uuid"), "changed": (ed.get("res") or {}).get("changed")})

def status_handler(runner_config, status_data):
    art = getattr(runner_config, "artifact_dir", None)
    if art and status_data.get("status") in TERMINAL:
        with open(os.path.join(art, "tf_lineage.json"), "w") as f:
            json.dump({"runner_ident": status_data.get("runner_ident"),
                       "status": status_data["status"], "events": _events}, f)
```

Alternative with zero image code: playbooks call `ansible.builtin.set_stats` and the provider reads `playbook_on_stats.event_data.artifact_data`. Lane 5/1 may already rely on this.

### 1.7 Remote mode: `transmit | worker | process` byte-level contract

Docs: https://github.com/ansible/ansible-runner/blob/devel/docs/remote_jobs.rst. Code: https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/streaming.py, https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/utils/streaming.py, https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/utils/base64io.py.

Framing is newline-delimited JSON with embedded raw base64 blobs:

**Transmit → worker (stdin of worker):**
```
{"kwargs": {...run() kwargs, minus callbacks; paths relative to private_data_dir...}}\n
{"zipfile": <N>}\n             # N = byte size of the *raw* zip (omitted if only_transmit_kwargs)
<base64 of the N-byte zip, no line breaks, standard alphabet, padded>
{"eof": true}\n               # follows the base64 immediately (no separator)
```
Zip: DEFLATE, zip64, symlinks stored with `0xA000` mode bits, FIFOs skipped, file modes preserved via `external_attr`; mtimes preserved on extract. `Base64IO` reader ignores whitespace and reads exactly `N` decoded bytes.

**Worker → process (stdout of worker):** a sequence of lines, each one of:
- status: `{"status": "starting", "runner_ident": ..., "command": [...], "env": {...}, "cwd": ...}` / `{"status":"running"|"successful"|"failed"|"timeout"|"canceled"|"error", ...}`
- event: the full event envelope from §1.4 (no wrapper key; recognized by absence of `status`/`zipfile`/`eof`)
- keepalive: `{"event":"keepalive","counter":0,"uuid":0}` (only if `--keepalive-seconds N` or `ANSIBLE_RUNNER_KEEPALIVE_SECONDS`)
- artifacts: `{"zipfile": N}\n` + base64 zip of `artifacts/<ident>/` (no line breaks)
- terminator: `{"eof": true}\n`

Processor writes events to `artifact_dir/job_events/<counter>-<uuid>.json`, unzips artifacts into `artifact_dir` (`<private_data_dir>/artifacts[/<ident>]`), and errors with `status: error` on empty line / bad JSON. Worker kwargs forced: `quiet=True`, `suppress_ansible_output=True`. Worker CLI: `ansible-runner worker [--private-data-dir D] [--delete] [--keepalive-seconds N] [--worker-info]`, plus `ansible-runner worker cleanup --file-pattern ... [--grace-period] [--remove-images] [--image-prune]` (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/__main__.py).

**Implication:** a Go provider can produce transmit streams and consume worker streams without any Python on the controller — ~200 lines (zip + base64 + JSON lines). This is exactly what AWX does in Python (`ansible_runner.interface.run(streamer='transmit', _output=socket)` → `receptor_ctl.submit_work(payload=...)` → `streamer='process'`): https://github.com/ansible/awx/blob/devel/awx/main/tasks/receptor.py.

### 1.8 EE selection knobs

`process_isolation=True` + `process_isolation_executable` (`podman` default, or `docker`) + `container_image` (required when executable is a container engine) + `container_options` (list appended verbatim before the image) + `container_volume_mounts` (`host:container[:opts]`) + `container_workdir` + `container_auth_data`. Generated command: `<engine> run --rm [--tty] --interactive --workdir /runner/project -v <pdd>:/runner/:Z ... --env-file <artifact>/env.list [--quiet (podman)] [--user=<uid> (docker)] --name ansible_runner_<ident> <container_options...> <image> ansible-playbook ...`. Podman also adds `--group-add=root --ipc=host` (for ansible-commands mode). Source: `wrap_args_for_containerization` in https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/config/_base.py. The bwrap path options are ignored for container engines.

For our design the provider should **not** use this mode (runner would have to run on the host). Instead: `docker|podman run -i --rm <EE> ansible-runner worker --private-data-dir=/runner` with the transmit stream on stdin — this is exactly what AWX does for container groups (`container['args'] = ['ansible-runner', 'worker', '--private-data-dir=/runner']`, https://github.com/ansible/awx/blob/devel/awx/main/tasks/receptor.py).

---

## 2. ansible-builder v3

Docs: https://ansible.readthedocs.io/projects/builder/en/latest/definition/ (source https://github.com/ansible/ansible-builder/blob/devel/docs/definition.rst); schema https://github.com/ansible/ansible-builder/blob/devel/src/ansible_builder/ee_schema.py. Version 3.2.0, Python >=3.11, classifier POSIX only. Apache-2.0.

### 2.1 Top-level keys (v3)

`version` (int, must be 3; default 1 if absent), `images`, `dependencies`, `additional_build_files`, `additional_build_steps`, `options`, `build_arg_defaults`. (v1/v2-only keys in the schema: `ansible_config`, `images.builder_image`.)

- `images.base_image`: `{name, signature_original_name}`. Image verification via podman `--container-policy` (`ignore_all|system|signature_required`).
- `build_arg_defaults`: `ANSIBLE_GALAXY_CLI_COLLECTION_OPTS`, `ANSIBLE_GALAXY_CLI_ROLE_OPTS`, `PKGMGR_PRESERVE_CACHE` (plus internal `EE_BASE_IMAGE`). Hard-coded into the Containerfile; CLI `--build-arg` wins.
- `additional_build_files`: list of `{src, dest}`; src abs path or relative glob; dest is under `_build/` in context, no `..`.
- `options`: `container_init {cmd (default ["bash"]), entrypoint (default ["/opt/builder/bin/entrypoint","dumb-init"]), package_pip (default dumb-init==1.2.5)}`, `package_manager_path` (default /usr/bin/dnf; microdnf allowed; **RPM only**), `skip_ansible_check`, `skip_pip_install`, `relax_passwd_permissions` (default true), `workdir` (default /runner), `user` (default 1000), `tags` (default `ansible-execution-env:latest`).

### 2.2 `dependencies` sub-keys

`ansible_core {package_pip}`, `ansible_runner {package_pip}`, `galaxy` (filename | dict | multiline requirements.yml), `python` (filename | list; PEP 508), `system` (filename | list; bindep), `python_interpreter {package_system, python_path}`, `exclude {python[], system[], all_from_collections[]}` (exact or `~regex` full-match, case-insensitive; top-level collection deps only; requires builder >=3.1).

### 2.3 How collections' own requirements are merged (introspect)

Per https://github.com/ansible/ansible-builder/blob/devel/docs/collection_metadata.rst and `containerfile.py`/`_target_scripts/introspect.py`:
1. Galaxy stage installs collections.
2. Builder stage runs `$PYCMD /output/scripts/introspect.py introspect --user-pip=... --user-bindep=... [--exclude-*-reqs=...] --write-bindep=/tmp/src/bindep.txt --write-pip=/tmp/src/requirements.txt` over installed collections.
3. Per collection: read `meta/execution-environment.yml` → `dependencies.python` / `dependencies.system` file paths; else fall back to root `requirements.txt` and `bindep.txt`. Files excluded by the collection's `build_ignore` are absent from the artifact and so ignored.
4. Python reqs from all collections are concatenated (with `# from collection X` provenance), minus `EXCLUDE_REQUIREMENTS` (`ansible, ansible-base, python, ansible-core, tox, pycodestyle, yamllint, pylint, flake8, pytest, pytest-xdist, coverage, mock, testinfra, ansible-lint, molecule, galaxy-importer, voluptuous, yaml, pyyaml, json`) and minus user `exclude`. User-supplied reqs are not filtered.
5. bindep: only profile-less entries go to the final image; `compile` profile = builder-only; `epel` profile enables EPEL first.
6. `assemble` builds wheels in builder stage; final stage installs wheels + runtime bindep packages.

### 2.4 Stages and custom-step injection points

Containerfile stages (`containerfile.py`): `FROM $EE_BASE_IMAGE AS base` → (`FROM base AS galaxy`, only if galaxy deps) → `FROM base AS builder` (v3 dynamic builder) → `FROM base AS final`. Hooks (string or list each): `prepend_base, append_base, prepend_galaxy, append_galaxy, prepend_builder, append_builder, prepend_final, append_final`. In the final stage, order is: `prepend_final` → check_ansible → copy galaxy content → system runtime deps → relax passwd → workdir → dumb-init → **`append_final`** → `rm -rf /output` → labels → `USER <options.user>` → ENTRYPOINT/CMD. So `append_final` runs as root before `USER` — safe for package installs. Docs warn: do not put `USER` in build steps.

Context layout (`ansible-builder create`): `context/Containerfile` (or `Dockerfile` with `--output-filename`) + `context/_build/` (requirements files, `scripts/{assemble,install-from-bindep,introspect.py,check_galaxy,check_ansible,pip_install,entrypoint}`, user files). Defaults in https://github.com/ansible/ansible-builder/blob/devel/src/ansible_builder/constants.py (`default_build_context='context'`, `user_content_subfolder='_build'`).

### 2.5 Base image constraints

RPM/dnf or microdnf only; Python + pip must be installable; `check_ansible` verifies ansible-core and ansible-runner unless `skip_ansible_check`. Known-good bases listed in the docs: `docker.io/redhat/ubi9`, `quay.io/rockylinux/rockylinux:9`, `quay.io/centos/centos:stream9`, `registry.fedoraproject.org/fedora:38`. Reference real-world EE: AWX's own EE uses `quay.io/centos/centos:stream9`, python3.12, `ansible-core<2.19`, includes `pywinrm[kerberos,credssp]`, `pypsrp[kerberos,credssp]`, `ansible.windows`, and copies the receptor binary in `append_final` (`COPY --from=quay.io/ansible/receptor:devel /usr/bin/receptor /usr/bin/receptor`): https://github.com/ansible/awx-ee/blob/devel/execution-environment.yml.

### 2.6 PowerShell (pwsh) + PSResourceGet in the EE

Facts: Microsoft supports PowerShell on RHEL 8/9/10 and tests on UBI; repo package `https://packages.microsoft.com/config/rhel/<major>/packages-microsoft-prod.rpm`; current LTS 7.6 (7.6.6 rpm), `$PSHOME=/opt/microsoft/powershell/7`, shared modules at `/usr/local/share/powershell/Modules` (https://learn.microsoft.com/en-us/powershell/scripting/install/install-rhel). PowerShell 7.4+ ships `Microsoft.PowerShell.PSResourceGet` (https://learn.microsoft.com/en-us/powershell/gallery/powershellget/install-powershellget).

Proposed clean extension — a provider-owned `powershell:` block (NOT an ansible-builder key; `schema_v3` has `"additionalProperties": False` at the top level, so unknown keys are rejected — https://github.com/ansible/ansible-builder/blob/devel/src/ansible_builder/ee_schema.py) that the provider *lowers* into standard v3 `additional_build_files` + `additional_build_steps`:

Provider-level (HCL-ish input, schema extension):
```yaml
x_powershell:            # provider extension, compiled away before emitting execution-environment.yml
  version: "7.6.6"       # or "repo" to take latest from PMC
  repository: PSGallery  # or a custom NuGet v2/v3 feed
  modules:
    - name: Az.Accounts
      version: "[3.0.0,4.0.0)"
    - name: Pester
      version: "5.6.1"
```

Emitted execution-environment.yml fragment:
```yaml
version: 3
images:
  base_image:
    name: quay.io/centos/centos:stream9      # or registry.access.redhat.com/ubi9/ubi
additional_build_files:
  - src: files/psresources.psd1             # generated by the provider from x_powershell.modules
    dest: powershell
additional_build_steps:
  append_final:
    - RUN curl -sSL -o /tmp/pmc.rpm https://packages.microsoft.com/config/rhel/9/packages-microsoft-prod.rpm && rpm -i /tmp/pmc.rpm && rm -f /tmp/pmc.rpm
    - RUN $PKGMGR install -y powershell && $PKGMGR clean all
    - COPY _build/powershell/psresources.psd1 /tmp/psresources.psd1
    - >-
      RUN pwsh -NoLogo -NoProfile -NonInteractive -Command
      "Set-PSResourceRepository -Name PSGallery -Trusted;
      Install-PSResource -RequiredResourceFile /tmp/psresources.psd1 -Scope AllUsers -TrustRepository -Reinstall -ErrorAction Stop"
      && rm -f /tmp/psresources.psd1
```
`psresources.psd1` (generated): `@{ 'Az.Accounts' = @{ version = '[3.0.0,4.0.0)'; repository = 'PSGallery' }; 'Pester' = @{ version = '5.6.1' } }`.

Notes: `$PKGMGR` is the builder's build-arg for dnf/microdnf (seen in the definition.rst example `RUN $PKGMGR module enable ...`). Pinning the PowerShell RPM URL from GitHub releases (`https://github.com/PowerShell/PowerShell/releases/download/v7.6.6/powershell-7.6.6-1.rh.x86_64.rpm`) is more reproducible than the repo. `-RequiredResourceFile` and `-Scope AllUsers` are PSResourceGet parameters I am confident of but did not re-verify against the cmdlet reference page in this pass. For `Install-Module` (PowerShellGet v2) the equivalent is `Install-Module -Name X -RequiredVersion Y -Scope AllUsers -Force -AcceptLicense`. AllUsers installs land in `/usr/local/share/powershell/Modules`, readable by the non-root runtime UID 1000.

---

## 3. receptor

Docs: https://ansible.readthedocs.io/projects/receptor/en/latest/ (source https://github.com/ansible/receptor/tree/devel/docs/source). Go module `github.com/ansible/receptor`, Go 1.25, Apache-2.0. Release v1.6.9 ships **Windows amd64/arm64** binaries (https://github.com/ansible/receptor/releases/tag/v1.6.9), and workceptor has a Windows build of command detach (`pkg/workceptor/command_detach_windows.go`). Unix control sockets are POSIX-y; on Windows use the control service `tcplisten` (+ `tcptls`).

### 3.1 Node config schema

Two config formats exist:
- **v1 (default)**: YAML list of single-key maps. Used by AWX and the runner docs.
- **v2**: map with plural keys, enabled only with `--config-v2` (`cmd/receptor-cl/receptor.go`), keys `node, log-level, control-services, tls-clients, tls-servers, work-commands, work-kubernetes, work-signing, work-verification, tcp-clients, tcp-servers, udp-clients, udp-servers, unix-socket-clients, unix-socket-servers, cert-init, cert-makereqs, cert-signreqs, tcp-listeners, udp-listeners, ws-listeners, tcp-peers, udp-peers, ws-peers, local-only` (https://github.com/ansible/receptor/blob/devel/cmd/config.go). Receptor 2 roadmap/porting docs are still "TBD" (https://github.com/ansible/receptor/blob/devel/docs/source/roadmap/ROADMAP_2.rst). **Recommend v1 format** for compatibility.

Fields (https://github.com/ansible/receptor/blob/devel/docs/source/user_guide/configuration_options.rst):
- `node`: `id` (a-zA-Z0-9 . - _ @ :), `datadir` (/tmp/receptor), `firewallrules`, `maxidleconnectiontimeout`.
- `control-service`: `service` (control), `filename` (unix socket), `permissions` (0600), `tls`, `tcplisten`, `tcptls`.
- `tcp-listener`: `port` (req), `bindaddr` (0.0.0.0), `cost` (1.0), `nodecost`, `tls`, `allowedpeers`.
- `tcp-peer`: `address` (req), `cost`, `redial` (true), `tls`, `allowedpeers`.
- `ws-listener`: `port`, `bindaddr`, `path` (/), `cost`, `nodecost`, `tls`, `allowedpeers`. `ws-peer`: `address` (ws:// or wss://), `extraheader`, `redial`, `tls`, `cost`, `allowedpeers`.
- `udp-listener` / `udp-peer`: analogous.
- `tls-server`: `name, cert, key, clientcas, requireclientcert, mintls13 (true), pinnedclientcert, skipreceptornamescheck`. `tls-client`: `name, cert, key, rootcas, insecureskipverify, mintls13, pinnedservercert, skipreceptornamescheck`.
- `work-command`: `worktype` (req), `command` (req), `params`, `allowruntimeparams` (false), `verifysignature` (false).
- `work-kubernetes`: pod-based work (AWX container groups). `work-python`: deprecated.
- `work-signing`: `privatekey` (PKCS1 RSA), `tokenexpiration` (e.g. `30m`). `work-verification`: `publickey` (PKIX).
- `cert-init` / `cert-makereq` / `cert-signreq`: built-in CA tooling. Also `log-level`, `local-only`, IP router and TCP/UDP/unix proxy services.

### 3.2 Work units, receptorctl, lifecycle

From https://github.com/ansible/receptor/blob/devel/docs/source/user_guide/workceptor.rst and `pkg/workceptor`:
- States: `0 Pending, 1 Running, 2 Succeeded, 3 Failed, 4 Canceled` (`pkg/workceptor/workunitbase.go`). Pending→Running when the command starts (local) or when remote status reports Running.
- `work submit <worktype> [runtime params] [--node N] [-p file|-] [-l literal] [-n] [-f] [--rm] [--signwork] [--tls-client T] [--ttl 1h20m30s] [-a key=value]` (https://github.com/ansible/receptor/blob/devel/docs/source/receptorctl/receptorctl_work_submit.rst). Remote submit creates **two units**: a local unit of type `remote` (streams stdout/status back to local disk) and the actual unit on the target node, linked via `ExtraData.RemoteUnitID`.
- `work results <unit> [startpos]` streams stdout; `work status <unit>`; `work list` (JSON map unitID → `{State, StateName, Detail, StdoutSize, WorkType, ExtraData}`); `work cancel` (stops; retried if remote down); `work release` (cancel + delete local & remote files; pending if remote down); `work force-release` (one attempt remote, then delete local); `work adopt --node N <unit>` (co-own a unit submitted elsewhere).
- On disk: `{datadir}/{nodeID}/{unitID}/{status,status.lock,stdin,stdout}`; work survives receptor restarts.

Control-socket wire protocol (what a Go client speaks; https://github.com/ansible/receptor/blob/devel/receptorctl/receptorctl/socket_interface.py): server greets `Receptor Control, node <id>\n`; client sends one JSON line, e.g. `{"command":"work","subcommand":"submit","node":"w1","worktype":"ansible-runner","tlsclient":"…","ttl":"…","signwork":"true","params":"--private-data-dir=/runner --delete"}`; server replies `Work unit created with ID <id>. Send stdin data and EOF.`; client streams payload then half-closes (shutdown write); server replies a JSON line (`{"unitid": ...}`) or `ERROR: ...`. Results: send `work results <id> <startpos>\n`, expect `Streaming results for work unit <id>`, then raw stdout bytes. (The receptor Go packages are also importable, so an embedded node is possible; I did not evaluate API stability.)

### 3.3 Signed work

One RSA keypair; private key (PKCS1) on submitters (`work-signing`), public key (PKIX) on executors (`work-verification`) with `verifysignature: true` on the `work-command`; submit with `--signwork`/`"signwork":"true"`; signature is a JWT whose `expiresAt` = `tokenexpiration`. Same source as 3.2. AWX enables it when `work-signing` is configured (`sign_work` in https://github.com/ansible/awx/blob/devel/awx/main/tasks/receptor.py).

### 3.4 AWX's use of `ansible-runner worker`

Execution-node work-command: `worktype: ansible-runner`, `command: ansible-runner`, `params: worker`, `allowruntimeparams: true` (+ `verifysignature` when signing); hybrid/control node uses `worktype: local` with the same command (`awx/main/tasks/receptor.py` ~line 852). Runtime params `--private-data-dir=<dir> [--delete]`; `--worker-info` for capacity checks; `worker cleanup` for reaping. Container groups use `work-kubernetes` with pod args `['ansible-runner','worker','--private-data-dir=/runner']`. Flow: `transmit` → socketpair → `submit_work(payload=…)` → `get_work_results` → `process`. The runner docs give the minimal CLI form: `ansible-runner transmit ./demo -p test.yml | receptorctl --socket ./control.sock work submit -f --node primary -p - ansible-runner | ansible-runner process ./demo` (https://github.com/ansible/ansible-runner/blob/devel/docs/remote_jobs.rst).

### 3.5 Compose/Swarm-shaped topology (describe only — Docker provider builds it)

```
                      ┌──────────────────────────────┐
  Terraform provider  │ receptor-control (1 replica) │
  (Go, any OS) ──TLS──▶ control-service tcplisten:8888 (tcptls: ctl-server)
                      │ tcp-listener :27199 (tls: mesh-server, allowedpeers: worker-*)
                      │ work-signing privatekey       │
                      └──────────────▲───────────────┘
                                     │ tcp-peer (mTLS), redial
          ┌──────────────────────────┼──────────────────────────┐
  ┌───────┴────────┐        ┌────────┴───────┐        ┌─────────┴──────┐
  │ worker-1 (EE)  │  ...   │ worker-i (EE)  │  ...   │ worker-N (EE)  │
  │ receptor + ansible-runner + collections + pwsh (the EE image)      │
  │ work-command ansible-runner → `ansible-runner worker`             │
  │ work-verification publickey; verifysignature: true               │
  └────────────────┘        └────────────────┘        └────────────────┘
```

- Image: the EE image built from our Containerfile, with receptor binary added in `append_final` exactly like awx-ee; entrypoint `receptor --config /etc/receptor/receptor.conf`.
- Control node config (v1): `node{id: control, datadir: /var/lib/receptor}`, `tls-server` x2, `control-service{service: control, tcplisten: 8888, tcptls: ctl-server}`, `tcp-listener{port: 27199, tls: mesh-server}`, `work-signing{privatekey, tokenexpiration: 30m}`.
- Worker config (v1): `node{id: worker-{{.Task.Slot}}}` (Swarm template) or `worker-<n>` (Compose scale), `tls-client{name: mesh-client, …}`, `tcp-peer{address: receptor-control:27199, tls: mesh-client}`, `work-verification{publickey}`, `work-command{worktype: ansible-runner, command: ansible-runner, params: worker, allowruntimeparams: true, verifysignature: true}`.
- Node IDs must be unique and stable for the provider to target `--node`; Swarm `{{.Task.Slot}}` gives stable slot IDs; Compose `deploy.replicas` does not give per-replica env, so N named services are cleaner for Compose. Workers only dial out (no inbound ports) — good for NAT/edge.
- Outputs the Docker provider must expose to roots: control address, CA cert, client cert/key (or a way to mint them), list of worker node IDs, signing private key reference.

---

## 4. ansible-navigator — recommendation: **No (do not depend on it)**

What it adds over runner: curses TUI, settings file (`ansible-navigator.yml`), EE image pull policy (`execution-environment.pull.policy`), playbook artifact JSON save/replay (`playbook-artifact.enable/replay/save-as`), wrappers `exec`, `builder`, `doc`, `config`, `inventory`, `collections`, `images`, `lint` (https://github.com/ansible/ansible-navigator/blob/main/docs/subcommands.md, https://github.com/ansible/ansible-navigator/blob/main/src/ansible_navigator/configuration_subsystem/navigator_configuration.py). It depends on `ansible-runner >=2.3.1,<3`, `ansible-builder >=3.0.0`, `ansible-lint` (https://github.com/ansible/ansible-navigator/blob/main/.config/requirements.in). Windows support is via WSL2 only (https://github.com/ansible/ansible-navigator/blob/main/docs/installation.md).

Reasons for No: (a) it is a human UX layer on top of runner — the provider needs the machine layer (runner streams/artifacts); (b) it runs runner *on the host*, which defeats Windows-controller and in-image-plugin goals (findings 1–2); (c) its playbook-artifact JSON is a re-packaging of runner events we already get; (d) image pull policy is the Docker provider's job. Possible later use: document that users can `ansible-navigator` against the same EE image for local debugging — zero code.

## 5. Event-Driven Ansible (ansible-rulebook) — recommendation: **No for v1**

ansible-rulebook is a long-running event loop requiring JDK >= 17 and `drools_jpy` (https://github.com/ansible/ansible-rulebook/blob/main/docs/installation.rst, https://github.com/ansible/ansible-rulebook/blob/main/setup.cfg); its actions (`run_playbook`, `run_module`, `run_job_template`, …) call ansible-runner or AWX (https://github.com/ansible/ansible-rulebook/blob/main/docs/actions.rst). A daemon reacting to events does not fit Terraform's plan/apply/action model — it is a *service* the Docker provider would run. v1 scope: none. v2 candidate: a `rulebook` content-source kind and an EE/decision-environment emission (same builder schema) so the Docker provider can run it; no runtime primitive in this provider.

---

## What I found

- Current releases: ansible-runner 2.4.3, ansible-builder 3.2.0, receptor/receptorctl 1.6.9, ansible-navigator 26.10.0, ansible-rulebook 1.3.2 (https://pypi.org/pypi/ansible-runner/json, https://pypi.org/pypi/ansible-builder/json, https://pypi.org/pypi/receptorctl/json, https://pypi.org/pypi/ansible-navigator/json, https://pypi.org/pypi/ansible-rulebook/json, https://github.com/ansible/receptor/releases/tag/v1.6.9).
- ansible-runner Python: PyPI 2.4.3 `>=3.9`, devel `>=3.10`; POSIX-only classifier (https://github.com/ansible/ansible-runner/blob/devel/pyproject.toml). ansible-builder `>=3.11`, POSIX classifier (https://github.com/ansible/ansible-builder/blob/devel/pyproject.toml).
- ansible-runner cannot import on native Windows (`fcntl`, `pwd` top-level imports) (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/utils/__init__.py); ansible-core: "Windows without WSL is not natively supported as a control node" (https://docs.ansible.com/ansible/latest/installation_guide/intro_installation.html).
- Receptor ships Windows amd64/arm64 binaries (https://github.com/ansible/receptor/releases/tag/v1.6.9).
- Runner input dir / env files / settings defaults (idle_timeout 600, job_timeout 3600, pexpect_timeout 10) (https://github.com/ansible/ansible-runner/blob/devel/docs/intro.rst); code default isolation executable is `podman` (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/defaults.py).
- Artifacts files `command, job_events/, stdout, stderr, rc, status, fact_cache/, env.list, callback/` and status values `successful|failed|timeout|canceled`, rc 254 on timeout/cancel (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/runner.py, https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/config/_base.py).
- Full event-type list and per-type fields; `MAX_EVENT_RES` default 700000; no_log censoring (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/display_callback/callback/awx_display.py).
- Plugins: entry-point group `ansible_runner.plugins`, hooks `status_handler`/`event_handler` only (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/__init__.py, https://github.com/ansible/ansible-runner/blob/devel/docs/external_interface.rst).
- Final status → status/rc files → artifacts_handler ordering (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/runner.py).
- Transmit/worker/process framing: JSON lines + `{"zipfile":N}` + unbroken base64 + `{"eof":true}`; keepalive event; FIFOs skipped (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/streaming.py, https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/utils/streaming.py, https://github.com/ansible/ansible-runner/blob/devel/docs/remote_jobs.rst).
- Container wrapper args incl. `--env-file`, docker `--user=os.getuid()`, `/runner` mount (https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/config/_base.py).
- Builder v3 keys, dependency sub-keys, options defaults (user 1000, workdir /runner, entrypoint dumb-init), RPM-only constraint, `exclude` requires >=3.1 (https://github.com/ansible/ansible-builder/blob/devel/docs/definition.rst, https://github.com/ansible/ansible-builder/blob/devel/src/ansible_builder/ee_schema.py).
- Introspection rules and `EXCLUDE_REQUIREMENTS` (https://github.com/ansible/ansible-builder/blob/devel/docs/collection_metadata.rst, https://github.com/ansible/ansible-builder/blob/devel/src/ansible_builder/_target_scripts/introspect.py); stage order with `append_final` before `USER` (https://github.com/ansible/ansible-builder/blob/devel/src/ansible_builder/containerfile.py).
- PowerShell on RHEL 8/9/10 via PMC RPM, 7.6 LTS, module paths (https://learn.microsoft.com/en-us/powershell/scripting/install/install-rhel); PSResourceGet bundled from 7.4 (https://learn.microsoft.com/en-us/powershell/gallery/powershellget/install-powershellget).
- AWX EE pattern (centos stream9, receptor copied in append_final, pywinrm/pypsrp) (https://github.com/ansible/awx-ee/blob/devel/execution-environment.yml).
- Receptor config fields and defaults (https://github.com/ansible/receptor/blob/devel/docs/source/user_guide/configuration_options.rst); v2 config only with `--config-v2` (https://github.com/ansible/receptor/blob/devel/cmd/receptor-cl/receptor.go, https://github.com/ansible/receptor/blob/devel/cmd/config.go).
- Work states 0–4 (https://github.com/ansible/receptor/blob/devel/pkg/workceptor/workunitbase.go); remote work = two units; release/force-release/cancel semantics; signed work JWT (https://github.com/ansible/receptor/blob/devel/docs/source/user_guide/workceptor.rst); submit options (https://github.com/ansible/receptor/blob/devel/docs/source/receptorctl/receptorctl_work_submit.rst); adopt (https://github.com/ansible/receptor/blob/devel/docs/source/receptorctl/receptorctl_work_adopt.rst); control-socket protocol (https://github.com/ansible/receptor/blob/devel/receptorctl/receptorctl/socket_interface.py).
- AWX uses `ansible-runner worker` as the receptor work-command and `streamer='transmit'/'process'` around `submit_work` (https://github.com/ansible/awx/blob/devel/awx/main/tasks/receptor.py).
- Navigator deps and WSL2-only Windows story (https://github.com/ansible/ansible-navigator/blob/main/.config/requirements.in, https://github.com/ansible/ansible-navigator/blob/main/docs/installation.md).
- ansible-rulebook needs JDK >= 17 and drools_jpy (https://github.com/ansible/ansible-rulebook/blob/main/docs/installation.rst, https://github.com/ansible/ansible-rulebook/blob/main/setup.cfg).

## How far I got / what I could not verify

- Everything above was read from source/docs; **I executed nothing** (no playbook run, no builder build, no receptor mesh). The byte-level stream contract is derived from reading `streaming.py` and `base64io.py`, not from captured bytes; a golden-capture test (`ansible-runner transmit … | ansible-runner worker | tee`) is needed before writing the Go codec.
- Specifically unverified: (a) that the base64 payload is followed by the next JSON line with no separator in all cases (inferred from `stream_dir` + `Base64IO.close`); (b) exact `{"unitid": …}` JSON shape returned after submit (only seen `result['unitid']` in AWX); (c) [resolved: `schema_v3` sets `additionalProperties: False`, so provider extensions must be compiled away before emitting the YAML]; (d) `Install-PSResource -RequiredResourceFile` / `-Scope AllUsers` flags on Linux (not re-read from the cmdlet reference); (e) whether ansible-builder runs on native Windows (classifier says POSIX; I did not test) — this matters only if we shell out to it; (f) receptor control service over TCP from a Windows client end-to-end; (g) the receptor Go packages' API stability for embedding.
- Clone was shallow, so I could not identify which runner release first contained a given line; I cited `devel`. The 2.4.3 tag and devel may differ in small ways (e.g. Python floor 3.9 vs 3.10).
- I did not read AWX execution-node install bundle templates (the receptor.conf AWX ships to execution nodes); the work-command fields I quote are from AWX's `receptor.py`.
- EDA review was survey-level only.
- I don't know the current ansible-core release / Python matrix for the EE (Lane 3 / Lane 1 territory).

## Needs from other lanes

1. **Lane 4:** Can a Terraform *action* (TF 1.14) stream progress (e.g., per-event `runner_on_*` diagnostics) during apply, and what is the max payload for action results/outputs? This decides whether events are surfaced live or only as a summary. Assumption: actions can emit progress messages but not structured outputs; the summary goes into a separate resource/data read.
2. **Lane 4:** Can an ephemeral resource's value be passed into an action's input without being persisted? Needed so Vault secrets go into the transmit stream (`env/passwords` or vault-pass file) but never state. Assumption: yes via ephemeral-capable write-only attributes.
3. **Lane 3:** Confirm minimum ansible-core / Python for `ansible.windows` + `microsoft.ad` + pywinrm/pypsrp in an RPM EE, and whether any Windows-target module needs pwsh on the *controller/EE* (vs on the target). Assumption: pwsh in EE is only needed for PSResource prefetch/`ansible.windows` local tooling, not for WinRM/PSRP targets.
4. **Lane 3:** For a Windows *controller host*, confirm the only supported path is "Go provider + container engine (Docker Desktop/WSL2) or remote receptor" — i.e., no native Python runner. Assumption: yes.
5. **Lane 5:** Does marshallford/terraform-provider-ansible shell out to `ansible-navigator`/`ansible-runner` on the host, and does it parse job_events or the navigator playbook artifact? If it already has a Go reader for job_events, reuse its schema mapping. Assumption: it runs navigator on the host (Linux-only).
6. **Lane 1:** Does the official ansible/terraform-provider-ansible `ansible_playbook` resource use ansible-runner at all, or `ansible-playbook` directly? Any reusable inventory-to-file rendering? Assumption: it calls `ansible-playbook` directly and parses nothing structured.
7. **Lane 4:** Is there a plugin-framework "list" resource kind in TF 1.14 suitable for enumerating receptor work units / EE images? Assumption: yes (`list` blocks with `terraform query`), but low priority.
8. **Docker provider owners (via orchestrator):** will the Docker provider run *one-shot* containers (stdin stream in, stdout stream out) for the "container" execution target, or must the Ansible provider talk to the engine itself? Assumption: the Ansible provider runs one-shot worker containers itself via the Docker Engine API (run-only, no build), because actions need synchronous stdin/stdout; image building stays in the Docker provider.

## Proposed provider primitives from this lane

| Primitive | Kind | Purpose | Key attributes |
|---|---|---|---|
| `ansible_execution_environment` | resource | Validates an EE definition (builder v3 + provider extensions like `x_powershell`) and renders Containerfile + build context to a directory/tarball for the Docker provider. No building. | `base_image`, `ansible_core`, `ansible_runner`, `galaxy` (collections/roles), `python[]`, `system[]`, `python_interpreter`, `exclude{}`, `additional_build_files[]`, `additional_build_steps{prepend_*/append_*}`, `options{}`, `build_arg_defaults{}`, `powershell{version, repository, modules[]}`, `include_receptor` (bool), `include_lineage_plugin` (bool); computed `context_path`, `containerfile_sha256`, `context_sha256`, `definition_yaml` |
| `ansible_execution_environment_definition` | data | Pure render (no files) of the builder YAML/Containerfile text for review/diff. | same inputs; computed `execution_environment_yaml`, `containerfile` |
| `ansible_runner_job` (name TBD w/ Lane 4) | action | Builds a private-data-dir in memory, emits transmit stream, runs `ansible-runner worker` on the chosen execution target, consumes the worker stream, persists artifacts locally. | `content_source{local|git|galaxy|tarball}`, `playbook`, `inventory` (ref to inventory resources), `extravars` (dynamic), `envvars` (non-secret only), `secrets` (ephemeral input → env/passwords / vault-pass), `limit`, `tags`, `skip_tags`, `forks`, `verbosity`, `check_mode`, `diff`, `timeouts{idle,job}`, `target{local_container{image, engine_host, volumes} | receptor{endpoint, node, worktype, tls, sign}}`, `artifacts_dir`, `keepalive_seconds`; outputs: `status`, `rc`, `stats{ok,changed,failures,dark,skipped,rescued,ignored per host}`, `artifact_data` (set_stats), `lineage` |
| `ansible_runner_artifacts` | data | Reads an artifacts dir (or `ident`) back into typed values (status, rc, stats, lineage, filtered events) — bridges action results into plan-time values. | `artifacts_dir`, `ident`; computed `status`, `rc`, `stats`, `artifact_data`, `lineage_json`, `failed_hosts[]`, `changed_hosts[]`, `events` (filtered by `event_types[]`, `hosts[]`) |
| `ansible_receptor_node_config` | data | Renders receptor v1 YAML for control/worker roles so the Docker provider can mount it (describe only; Docker builds/runs). | `role` (control/worker), `node_id`, `datadir`, `listeners[]`, `peers[]`, `control_service{tcplisten,tls}`, `tls_servers[]`, `tls_clients[]`, `work_commands[]` (default ansible-runner worker), `work_signing{}`, `work_verification{}`; computed `config_yaml` |
| `ansible_receptor_mesh` | data | Probes a running mesh via control service (`status`), returns node IDs, work types, and `--worker-info` capacity. | `endpoint`, `tls{ca,cert,key}`; computed `nodes[]{id, worktypes[], capacity}` |
| `ansible_receptor_work_units` | list (or data) | Enumerates/cleans work units (`work list`, release) for drift and orphan cleanup. | `endpoint`, `tls`, `node`; per item `unit_id, state, work_type, remote_node, stdout_size` |
| `ansible_receptor_work_signing_key` | ephemeral | Supplies the PKCS1 signing key to actions without persisting it. | `source` (file/env/vault ref); returns `private_key_pem` |
| `ansible_vault` (Lane 1/4 owns final shape) | ephemeral | Unchanged from decisions; this lane only requires it be consumable as an action input. | — |

(Host/group/inventory resources are owned by other lanes; the action consumes them by rendering `inventory/hosts.json`.)

## Dependency order

1. `ansible_execution_environment_definition` / `ansible_execution_environment` — no deps. Its rendered context is consumed by the **Docker provider** (build + push to local registry) → yields an image ref/digest output in the root module.
2. **Docker provider** builds/pushes the EE image (and, for receptor targets, deploys the control + worker topology using `ansible_receptor_node_config` output and the same image with `include_receptor = true`).
3. `ansible_receptor_node_config` — depends only on inputs (and cert material); must exist before the Docker provider deploys the mesh.
4. `ansible_receptor_work_signing_key` (ephemeral) and the Vault ephemeral — independent; must be available at action time.
5. Inventory/host/group resources (other lanes) — independent of the above.
6. `ansible_receptor_mesh` (data) — depends on the Docker-provider-deployed mesh being up.
7. `ansible_runner_job` (action) — depends on: EE image digest (from Docker provider), inventory resources, ephemerals, and for receptor target the mesh endpoint/certs (from Docker provider) and optionally `ansible_receptor_mesh` for node selection.
8. `ansible_runner_artifacts` (data) — depends on an action run having produced artifacts (next plan/refresh reads them).
9. `ansible_receptor_work_units` (list) — depends on the mesh; used for cleanup/drift, last.

Docker-provider dependencies: step 1's output → Docker build; step 2 output (image digest, mesh endpoint, TLS material) → steps 6–7. The lineage plugin and receptor binary must be in the base EE before step 7 if `lineage` output is required.
