# 05: Why can Docker Desktop's engine not reach a registry published on 127.0.0.1?

Up: [Experiments](README.md)

**Answer:** Confirmed, for the scope below. On Docker Desktop 4.78.0 (engine 29.5.3, WSL2 backend, `NetworkType = "gvisor"`), a container started with `-p 127.0.0.1::5000` (the engine chooses the host port) is reachable on one port number from Windows (`docker port` reports it) and listens on a different port number in the engine's own network namespace. The engine performs pushes and pulls from that namespace, so `127.0.0.1:<Windows port>` is refused. With a fixed host port (`-p 127.0.0.1:5077:5000`) both sides use the same number and push and pull succeed. Not tested: Hyper-V backend, macOS, other Docker Desktop versions, Podman machine. See "Not tested".

This experiment has no `run.ps1` and no throwaway provider. The evidence is three diagnostic scripts and their output, kept in `temp\` (not committed):

| Script | Output | What it shows |
|---|---|---|
| `temp\diag-docker-loopback.ps1` | `temp\diag-docker-loopback.txt` (2026-12-05) | Two registries with engine-chosen ports, one on `127.0.0.1`, one on `0.0.0.0`; ports, owners, reachability from both sides, the failing push |
| `temp\diag-docker-fixedport.ps1` | `temp\diag-docker-fixedport.txt` (2026-12-05) | A registry on fixed port 5077; listeners, wget, push, pull |
| `temp\diag-docker-vmport.ps1` | `temp\diag-docker-vmport.txt` (2026-12-05) | Added in this experiment: diffs the engine-side listeners before and after starting a random-port registry, then reaches and pushes through the VM-side number |

## Setup

| Item | Value | Source |
|---|---|---|
| Docker Desktop | 4.78.0 (229452) | loopback.txt, `docker version` |
| Engine | 29.5.3, API 1.54, linux/amd64, kernel 6.6.87.2-microsoft-standard-WSL2 | loopback.txt, `docker version`, `docker info` |
| Client | 29.5.3, context `desktop-linux` (`npipe:////./pipe/dockerDesktopLinuxEngine`) | loopback.txt |
| Backend | WSL2 (WSL 2.5.9.0, distro `docker-desktop` running) | loopback.txt, `wsl -l -v` |
| Settings | `NetworkType = "gvisor"`, `UseVpnkit = true`, `OverrideWindowsDockerdPort = -1`, `ExposeDockerAPIOnTCP2375 = false` | loopback.txt, settings-store.json |
| Engine insecure registries | `hubproxy.docker.internal:5555`, `::1/128`, `127.0.0.0/8` | loopback.txt, `docker info` |
| Host | Windows 11 10.0.26300 | loopback.txt |
| Registry image | `registry:2.8.3`; probe image `busybox:1.37` | scripts |

## Results

### Engine-chosen port (`-p 127.0.0.1::5000`)

Own run, `diag-docker-vmport.txt`:

| What | Value |
|---|---|
| `docker port` / `docker inspect` (Windows side) | `127.0.0.1:59007` |
| Engine-side listeners before | `:::111`, `:::48175`, `0.0.0.0:111`, `0.0.0.0:51811` |
| Engine-side listeners after (from `docker run --network host busybox:1.37 netstat -tln`) | the same four plus `127.0.0.1:32771` |
| HTTP `GET http://127.0.0.1:59007/v2/` from Windows | 200 |
| `wget 127.0.0.1:59007` from a `--network host` container | `Connection refused` |
| `wget 127.0.0.1:32771` from a `--network host` container | OK |
| `docker push 127.0.0.1:59007/diag/b:1` | `Get "http://127.0.0.1:59007/v2/": dial tcp 127.0.0.1:59007: connect: connection refused` |
| `docker push 127.0.0.1:32771/diag/b:1` | pushed, digest `sha256:63bb1322...` |

So the engine's namespace has the registry at `127.0.0.1:32771`, never at `127.0.0.1:59007`, and the push only works when addressed with the engine-side number. The `docker push` runs in the engine, so the engine is the one that dials.

Earlier run, `diag-docker-loopback.txt`, same pattern with two registries: Windows ports 60282 (loopback) and 60283 (any) are owned by `com.docker.backend` (60283 `::1` by `wslrelay`); the engine namespace shows `127.0.0.1:32770` and `0.0.0.0:32769` and no listener on 60282/60283. From a `--network host` container `127.0.0.1:60282`, `127.0.0.1:60283` and `localhost:*` are refused; `host.docker.internal:60282` and `:60283` answer, and so does the bridge IP `172.17.0.2:5000`. A push to `127.0.0.1:60282` fails with `connection refused`. A push to `localhost:60283` timed out (`Client.Timeout exceeded while awaiting headers`): a timeout, not a refusal; the reason for the difference was not investigated. Both forms must count as connection errors for a hint.

### Fixed port (`-p 127.0.0.1:5077:5000`)

`diag-docker-fixedport.txt`: `docker ps` shows `127.0.0.1:5077->5000/tcp`; the engine namespace listens on `127.0.0.1:5077` (the same number); `wget 127.0.0.1:5077/v2/` from a `--network host` container prints OK; `docker push 127.0.0.1:5077/diag/b:1` pushes; after `docker rmi`, `docker pull 127.0.0.1:5077/diag/b:1` prints `Status: Downloaded newer image`.

## What this does and does not establish

- Established (observed): for an engine-chosen port, Windows and the engine namespace use different numbers, `docker port` reports only the Windows one, and the engine's own dials need the engine-side one. For a fixed port both numbers are equal.
- Inferred, not measured: that Docker Desktop's backend (`com.docker.backend`, `wslrelay`) forwards the Windows port to the VM-side port, and why the engine-chosen number differs. Whether a fixed port is exactly mirrored by design or by luck was not tested beyond port 5077.
- The engine-side port came from a before/after diff of listeners with one registry running; with unrelated containers starting at the same time the diff could be ambiguous. The loopback run corroborates it with two registries (32770 loopback-bound, 32769 any-bound).
- Workaround `host.docker.internal:<Windows port>` plus an `insecure-registries` entry: measured on 2026-12-06, see "Measurement: host.docker.internal and insecure-registries". It works for a fixed port and cannot be set up for an engine-chosen port.

## Measurement: host.docker.internal and insecure-registries

Run on 2026-12-06, same machine and versions as Setup (Docker Desktop 4.78.0, engine 29.5.3, client 29.5.3). Question: can the engine push to and pull from a registry published on an engine-chosen port by addressing it as `host.docker.internal:<Windows port>` and listing that address in `insecure-registries`? (This was "Fix 2" of the pull-error hint.) Engine config file: `C:\Users\jlbal\.docker\daemon.json`; its original was copied to `temp\daemon.json.orig` (sha256 `9D5E8407...886F09`, no `insecure-registries` key) and restored at the end.

| Step | Command | Result |
|---|---|---|
| 1 | `docker run -d --name tpa-exp05 --restart always -p 127.0.0.1::5000 registry:2.8.3`, then `docker port tpa-exp05` | `5000/tcp -> 127.0.0.1:55530`; `GET http://127.0.0.1:55530/v2/` from Windows: 200 |
| 2, control, config unchanged | `docker tag busybox:1.37 host.docker.internal:55530/diag/b:1`; `docker push host.docker.internal:55530/diag/b:1` | `Get "https://host.docker.internal:55530/v2/": http: server gave HTTP response to HTTPS client` (the engine reached the registry but will not use plain HTTP) |
| 3 | `daemon.json` gets `"insecure-registries": ["host.docker.internal:55530"]`; `docker desktop restart`; `docker info` | the entry is listed, `Secure: false`. `docker port tpa-exp05` now reports `127.0.0.1:53897`: **the engine-chosen port changed with the restart** |
| 4 | `docker push host.docker.internal:53897/diag/b:1` (current port, no entry) | the same HTTPS-to-HTTP error as in step 2 |
| 5 | `docker push host.docker.internal:55530/diag/b:1` (old port, entry present) | `denied: connecting to host.docker.internal:55530: connecting to localhost:55530: dial tcp [::1]:55530: connectex: No connection could be made because the target machine actively refused it.` Docker Desktop forwards `host.docker.internal:<port>` to Windows `localhost:<port>`, and nothing listens on 55530 any more |
| 6 | second registry `docker run -d --name tpa-exp05-fixed --restart always -p 127.0.0.1:5078:5000 registry:2.8.3`; `daemon.json` insecure list = `host.docker.internal:53897` and `host.docker.internal:5078`; `docker desktop restart`; `docker ps` | fixed registry still `127.0.0.1:5078->5000/tcp`; engine-chosen registry now `127.0.0.1:57419->5000/tcp`: **changed again** (55530, 53897, 57419) |
| 7 | `docker tag busybox:1.37 host.docker.internal:5078/diag/b:1`; `docker push host.docker.internal:5078/diag/b:1` | pushed, `digest: sha256:63bb1322b9692d0a4ba0084a8168277d767a73048fc79a4869b912fe32d26bee` |
| 8 | `docker rmi host.docker.internal:5078/diag/b:1`; `docker pull host.docker.internal:5078/diag/b:1` | `Status: Downloaded newer image for host.docker.internal:5078/diag/b:1`; the same digest |
| 9 | `docker push host.docker.internal:57419/diag/b:1` (engine-chosen, current port, no entry) | the same HTTPS-to-HTTP error |

Restore: both test containers and the tagged images were removed, `Copy-Item temp\daemon.json.orig` over `daemon.json`, `docker desktop restart`. The SHA-256 of the restored file equals the original's (`9D5E8407F2B1DF733991A4EB86CF2244352ECC4ADB8F93AF27E1375098886F09`), `fc.exe` reports no differences, and `docker info` lists only `hubproxy.docker.internal:5555` as an insecure registry again (plus the CIDRs `::1/128` and `127.0.0.0/8`).

**Result.**

- The address works: with a matching entry, push and pull through `host.docker.internal:5078` both succeeded (steps 7 and 8). Registry `registry:2.8.3`, one run.
- It cannot be set up for the case the hint is about, an engine-chosen port. The entry has to name the port, applying the engine config restarts the engine, and the restart made Docker Desktop choose a new port for the registry both times (steps 3 and 6; two restarts, so not a statistical claim). By the time the entry exists, the registry is on a different port. Removing and recreating the container would also give a new engine-chosen port (not separately measured). Only an address that does not depend on the engine's choice, a fixed port, works, and for a fixed port `-p 127.0.0.1:<port>:5000` already works with no change to the engine config (see "Fixed port").
- Decision: the pull-error hint no longer offers this as a fix. `internal/exec/container/loopback.go` prints only the fixed-port fix.
- Not tested: an `insecure-registries` CIDR entry for the IP that `host.docker.internal` resolves to (it would match any port; that IP was not looked up); a registry started without `--restart always` (its port after a restart); whether Settings, Docker Engine behaves differently from editing the file.

## Not tested

- Hyper-V backend (this machine runs WSL2).
- macOS Docker Desktop, Docker Desktop for Linux.
- Docker Desktop versions other than 4.78.0, other engine versions, `NetworkType` other than `gvisor`.
- Podman machine (experiment 04 covers Podman on Linux only).
- Fixed ports other than 5077; a fixed port already in use on the Windows side.
- TLS or authenticated registries on a published port (the provider's gated registry test covers authentication against a real registry).
