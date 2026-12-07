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
- Workaround seen working but not recorded as a script here: `host.docker.internal:<Windows port>` answers from inside the engine (loopback.txt). It also needs the engine to accept plain HTTP for that host, which is not in the insecure registry list above.

## Not tested

- Hyper-V backend (this machine runs WSL2).
- macOS Docker Desktop, Docker Desktop for Linux.
- Docker Desktop versions other than 4.78.0, other engine versions, `NetworkType` other than `gvisor`.
- Podman machine (experiment 04 covers Podman on Linux only).
- Fixed ports other than 5077; a fixed port already in use on the Windows side.
- TLS or authenticated registries on a published port (the provider's gated registry test covers authentication against a real registry).
