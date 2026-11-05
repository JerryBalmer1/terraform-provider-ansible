# internal/runner

Go implementation of the two controller-side halves of ansible-runner's
remote-job protocol (`ansible-runner transmit` and `ansible-runner process`),
so the provider never needs Python on the controller. Only
`ansible-runner worker` runs, inside the execution-environment container.

| package   | role |
|-----------|------|
| `datadir` | renders a private data dir in memory (`DataDir.Files`, `DataDir.Entries`) |
| `stream`  | `Encode` (= transmit) and `Decode` (= process) |
| `events`  | job event / status types, typed `event_data` (`ParseEventData`) |

Everything below was observed in real bytes captured with
ansible-runner 2.4.3 / ansible-core 2.21.6 / Python 3.12.15 on UBI9
(`testdata/VERSIONS`). The capture is reproducible with
`testdata/capture/` (Containerfile + `capture.sh` + `sorted_walk.py`).

## Goldens (`testdata/`)

| scenario  | what it covers | worker result |
|-----------|----------------|---------------|
| `basic`   | debug, set_fact, set_stats, changed command, ignored failure, skipped task, loop, handler + notify, an unreachable ssh host, a play matching no hosts (warning) | `failed`, rc 4 |
| `secrets` | `env/passwords`, vault password file + vaulted var, `env/extravars` | `successful`, rc 0 |

`env/ssh_key` is deliberately not in any golden: a checked-in private key trips
secret scanning and GitHub push protection. `stream.TestDockerWorkerSSHKey`
(opt-in, `ANSIBLE_RUNNER_DOCKER_TEST=1`) covers it with an ed25519 key generated
at test time: the key reaches the worker's ssh-agent, and its material appears
nowhere in the worker output or the artifacts.

Per scenario: `input/` (the private data dir exactly as `datadir.Files`
renders it), `transmit.bin`, `worker.bin`, `processed/` (the
`artifacts/<ident>/` dir written by `ansible-runner process`, nothing
stripped), `processed-ls.txt` (its modes, which a Windows checkout loses),
`process.stdout`. `testdata/.gitattributes` sets `* -text` so
`core.autocrlf=true` never rewrites a golden. All secret values are fake
and prefixed `FAKE-`.

## Transmit stream (controller -> `ansible-runner worker` stdin)

```
{"kwargs": {...}}\n
{"zipfile": N}\n
<base64 of the N-byte zip: standard alphabet, padded, NO newlines>{"eof": true}\n
```

Note there is no newline between the base64 and `{"eof": true}`:

```
...AABQAwAAAAA={"eof": true}\n          (tail of testdata/basic/transmit.bin)
```

The worker reads the kwargs line, then on `{"zipfile": N}` reads base64 until
N decoded bytes (Base64IO skips whitespace), then `readline()`s the next
JSON line. JSON is Python `json.dumps` default formatting: `", "` and `": "`
separators, `ensure_ascii=True`.

### kwargs header

The CLI always sends this exact key set, in this order (from
`testdata/basic/transmit.bin`, with `--omit-env-files`):

```
{"kwargs": {"ident": "fixed-ident", "binary": null, "playbook": "site.yml", "module": null,
 "module_args": null, "host_pattern": null, "verbosity": null, "quiet": false, "rotate_artifacts": 0,
 "json_mode": false, "omit_event_data": false, "only_failed_event_data": false, "inventory": null,
 "forks": null, "project_dir": null, "artifact_dir": null, "roles_path": null, "process_isolation": null,
 "process_isolation_executable": null, "process_isolation_path": null, "process_isolation_hide_paths": null,
 "process_isolation_show_paths": null, "process_isolation_ro_paths": null, "container_image": null,
 "container_volume_mounts": null, "container_options": null, "directory_isolation_base_path": null,
 "cmdline": null, "limit": null, "suppress_env_files": true}}
```

(one line in the stream). `private_data_dir` is not sent (the worker gets
it from `--private-data-dir`); `keepalive_seconds` is stripped by transmit.
`Encode` sends the same keys/order/defaults, overrides values from
`DataDir.Ident`, `DataDir.Playbook`, `DataDir.Kwargs` in place, appends
unknown kwargs sorted, and refuses kwargs that must travel as files
(`envvars`, `extravars`, `passwords`, `ssh_key`, `settings`, `cmdline`) or are
not job kwargs. The CLI sends `forks` as a string (`"3"`); Encode sends
numbers (runner `str()`s it either way), and integral float64 values are
written as integers.

### private data dir zip (CPython `zipfile`, from `stream_dir`)

- `ZipFile(tmp, "w", ZIP_DEFLATED, allowZip64=True, strict_timestamps=False)`,
  one `archive.write(path)` per walk entry, written to a seekable temp file.
- Entry order is `os.walk` order: per directory (top-down, depth-first),
  its files then its subdirectories, each in readdir order. Readdir order is
  filesystem hash order, so the capture sorts the walk (`sorted_walk.py`);
  `datadir.Entries` emits that sorted order. Observed for `secrets`:
  `env/ inventory/ project/ env/cmdline env/extravars env/passwords
  env/settings env/vault_password inventory/hosts
  project/site.yml project/vars/ project/vars/vaulted.yml`.
- Directory entries: name with `/`, method 0, CRC 0, size 0,
  external attr `(S_IFDIR|perm)<<16 | 0x10` (`0x41ed0010` for 0755).
- Files: method 8 (deflate, zlib level 6), external attr `(S_IFREG|perm)<<16`
  (`0x81a40000` 0644, `0x81800000` 0600). Modes survive to the worker.
- Local header: version needed 20, flags 0 (0x800 only for non-ASCII names),
  no extra field, no data descriptor. Central directory: version made by
  `0x0314` (UNIX, 2.0), internal attr 0. EOCD without comment.
- Timestamps: MS-DOS local time of the transmit host (UTC in the capture);
  goldens use a fixed mtime 2000-01-01 00:00:00 (`datadir.ModTime`).
- FIFOs are skipped; symlinks are stored with mode `0xA1FF` and the link
  target as content. ZIP64 only past 2 GiB (`datadir`/`stream` refuse that).

```
local header of env/ :  50 4b 03 04 14 00 00 00 00 00 00 00 21 28 00 00 00 00 00 00 00 00 00 00 00 00 04 00 00 00 65 6e 76 2f
central dir of env/  :  50 4b 01 02 14 03 14 00 00 00 00 00 00 00 21 28 00 00 00 00 00 00 00 00 00 00 00 00 04 00 00 00
                        00 00 00 00 00 00 10 00 ed 41 00 00 00 00 65 6e 76 2f
EOCD                 :  50 4b 05 06 00 00 00 00 07 00 07 00 8e 01 00 00 50 03 00 00 00 00
```

### Byte equality of `Encode`

`Encode(golden DataDir)` is byte-identical to `transmit.bin` **except the
deflate payloads** (and the sizes/offsets derived from their lengths):
CPython compresses with zlib, Go with `compress/flate`, which emits
different (equally valid) deflate streams. Matching it would mean porting
zlib's deflate, and the result would still depend on which zlib the
Python build links (zlib vs zlib-ng give different bytes too), so it is not
a protocol property. The tests prove the rest:

- `TestEncodeByteExactWithReplayedDeflate`: with the golden's own deflate
  payloads substituted for Go's, the whole stream (header, zipfile line,
  every zip header byte, central directory, EOCD, base64, eof) is
  byte-identical to `transmit.bin`, for both scenarios.
- `TestEncodeSemanticallyEqualToGolden`: with Go's deflate, headers are
  identical field by field (except compressed size) and every entry
  decompresses to the same bytes.
- `TestDockerWorkerRoundTrip` (opt-in): real `ansible-runner worker`
  accepts Encode's output and produces the same status/event sequence and rc.

## Worker stream (`ansible-runner worker` stdout -> controller)

One JSON object per line, dispatched in this order (as `Processor.run`):

| line has      | meaning |
|---------------|---------|
| `status`      | status change: `starting` (adds `command`, `env`, `cwd`: sensitive), `running`, terminal `successful`/`failed`/`timeout`/`canceled`, or `error` with `job_explanation` (and `result_traceback`) when the worker could not parse/extract the transmit stream |
| `zipfile`     | `{"zipfile": N}\n` then base64 of a zip of the worker's `artifacts/<ident>/`, no newline, then the next line |
| `eof`         | `{"eof": true}\n`, last line |
| `event` == `keepalive` | `{"event": "keepalive", "counter": 0, "uuid": 0}`, only with `--keepalive-seconds`/`ANSIBLE_RUNNER_KEEPALIVE_SECONDS`; ignored |
| otherwise     | a job event (see `events.Event`); skipped if `counter` or `uuid` is falsy |

Observed order (`testdata/basic/worker.bin`, 49 lines): `starting`,
`running`, 44 job events, `failed`, the artifacts zip, eof:

```
...2335"}}\n{"status": "failed", "runner_ident": "fixed-ident"}\n{"zipfile": 2786}\nUEsDBBQAAAAIAGsUZV0P...
...YAAAAACQAJAP8BAADNCAAAAAA={"eof": true}\n
```

The worker's status/rc files are written before the artifacts are zipped, so
the terminal status precedes the zip, and `rc`/`status` are in it.

**The artifacts zip contains no job event files.** In worker mode runner's
event handler returns falsy, so `job_events/` is an empty directory in the
zip; `ansible-runner process` writes `job_events/<counter>-<uuid>.json` itself
from the event lines (`json.dump(event)`, which reproduces the line bytes).
Worker zip entries observed: `stdout stderr command status rc fact_cache/
job_events/ fact_cache/<host>...` (readdir order), modes 0600/0644,
`job_events/` 0700, mtimes = worker local time. `command` holds the full
argv, cwd and environment of ansible-playbook (sensitive: never persist).
`ssh_key_data` is a FIFO and is not shipped.

### `Decode` vs `ansible-runner process`

`Decode(worker.bin)` reproduces `processed/` exactly: same file set
(including `job_events/` with one file per event and empty-of-zip dirs) and
byte-identical contents (`TestDecodeGoldenMatchesProcess`). Event files are
the raw event lines. Expected differences, none visible in contents:

- zip DOS timestamps are applied as UTC (Python uses the processing host's
  local zone); on Windows only the read-only bit of modes is applied;
- `WithArtifactsDir(dir)` is the equivalent of process's
  `<private_data_dir>/artifacts/<ident>/` (Decode does not add `<ident>`);
- process turns an unexpected EOF into a synthetic `error` status; Decode
  returns an error wrapping `ErrTruncated` instead and does not fabricate a
  status;
- `Result.RC` comes from the unpacked `rc` file (`process` itself never sets
  rc); `RCUnknown` (-1) if the stream had no artifacts (e.g. `error` status).

Decode also rejects zip entries or event uuids that would escape the
artifacts dir, accepts lines up to `MaxLineBytes`, and checks ctx between
lines (callers must close the reader to interrupt a blocked read).

## Secrets: where they go (observed, `secrets` scenario)

- `env/passwords`, `env/ssh_key`, `env/vault_password` (0600) travel only in
  the transmit stream. None of `FAKE-ssh-password-2222`,
  `FAKE-vault-password-0000`, the vaulted plaintext or the key material
  appear anywhere in `worker.bin`, `processed/` or `process.stdout`
  (`TestDecodeSecretsDoNotLeak`).
- The vault password is referenced as
  `--vault-id default@../env/vault_password` in `env/cmdline`: runner runs
  ansible-playbook with cwd `<pdd>/project` (`command` shows
  `"cwd": "/runner/project"`), so the path is independent of where the
  worker unpacks. Keep the file non-executable (ansible would execute it).
- ssh key: runner wraps the command as `ssh-agent sh -c "trap 'rm -f
  .../ssh_key_data' EXIT && ssh-add .../ssh_key_data && rm -f ... &&
  ansible-playbook ..."`; the image needs `ssh-agent`/`ssh-add`. A `verbose`
  event "Identity added: ... (comment)" leaks the key **comment**
  (observed in `TestDockerWorkerSSHKey`).
- `env/extravars` is passed as `-e @/runner/env/extravars`; its values show
  up wherever the playbook prints them (they are not secrets by contract).
- `env/envvars` values land in the `starting` status `env`, in
  `artifacts/<ident>/command`: never put secrets there.
- **`suppress_env_files` is not a setting.** runner 2.4.3 reads it only as
  a kwarg (`--omit-env-files`), and it only stops runner from *writing*
  kwargs-supplied envvars/extravars/passwords/ssh_key/cmdline into `env/`.
  It does not stop `env` leaking into the `starting` status or `command`.
  `env/settings` still carries it (contract), and Encode always sends the
  kwarg `"suppress_env_files": true`.

## Calling it (for the execution target)

```
docker run -i --rm <EE image> ansible-runner worker --private-data-dir=/runner
stdin  <- stream.Encode(ctx, dd)
stdout -> stream.Decode(ctx, stdout, sink, stream.WithArtifactsDir(dir))
```

`/runner` must be writable by the container user (the capture image
pre-creates it owned by 1001:0). The worker exits with the playbook rc
(4 for `basic`), but use `Result.Status`/`Result.RC` from the stream.
`--keepalive-seconds N` is a worker argv option. The worker's stderr is not
part of the protocol.
