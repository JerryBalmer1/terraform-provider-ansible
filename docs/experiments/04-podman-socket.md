# 04: Do the container target's real-engine tests pass against Podman's Docker-compatible socket?

Up: [Experiments](README.md)

**Answer:** Yes, for the scope below. On Podman 4.9.3 (API version 1.41), rootful and rootless, on a GitHub-hosted `ubuntu-24.04` runner, every real-engine test of the Exec gate and of the Runner gate passed (CI run 47585833391, commit d584515, both `podman` legs). Nothing else was measured: no other Podman version, no SELinux, no registry authentication, no acceptance or end-to-end test, no EE build through the Docker provider, no Podman on Windows or macOS. See "Not tested".

This experiment has no `run.ps1` and no throwaway provider: the measurement is the `podman` job in [.github/workflows/ci.yml](../../.github/workflows/ci.yml) running the repo's own gated tests. The evidence is the two job logs, saved locally as `temp\podman-rootful-run-47585833391.log` and `temp\podman-rootless-run-47585833391.log` (not committed). Line numbers below refer to those files.

## Setup

| Item | Value | Source |
|---|---|---|
| Runner image | GitHub-hosted `ubuntu-24.04`, image version 20261129.29.1, Ubuntu 24.04.5 LTS | both logs, "Runner Image", lines 2-18 |
| Podman | 4.9.3 from the runner image (the job does not install it); buildah 1.33.7, conmon 2.1.10, crun 1.14.1, netavark 1.4.0, Go 1.22.2 | rootful log, "podman version and info" (lines 224-370) |
| API version | Podman `APIVersion: 4.9.3`; the compat API reports `APIVersion:1.41` through the provider's own probe | rootful and rootless "TestDockerProbe" log lines (rootful 453) |
| Security | SELinux disabled, AppArmor disabled, seccomp enabled (rootless `podman info`, lines 347-353). Rootless: cgroup v2, `cgroupManager: systemd`, netavark, slirp4netns 1.2.1 and pasta present | rootless log, lines 274-356 |
| Provider code | commit d584515 (`go test` with Go 1.25.8) | both logs, checkout step |

How the socket was started (both legs run `podman system service --time=0 unix://<socket>`, then poll `_ping` with `curl --unix-socket` until it answers, then export `DOCKER_HOST=unix://<socket>`):

| Mode | Command | `DOCKER_HOST` |
|---|---|---|
| rootful | `sudo nohup podman system service --time=0 unix:///run/tpa-podman/podman.sock`; the directory is created 0700 and the socket is `chown`ed to the runner user, so the tests themselves run unprivileged against a root Podman | `unix:///run/tpa-podman/podman.sock` (rootful log 406) |
| rootless | `nohup podman system service --time=0 unix://$XDG_RUNTIME_DIR/podman/podman.sock` as the runner user, after `sudo loginctl enable-linger runner` created a real systemd user session (`/run/user/1001`, `bus` socket present, `State=lingering`) | `unix:///run/user/1001/podman/podman.sock` (rootless log 456) |

Gate commands (both legs):

- Exec gate: `ANSIBLE_EXEC_DOCKER_TEST=1 go test ./internal/exec/container/ -count=1 -v -timeout 60m`.
- Runner gate: `podman build -t localhost/tpa-runner-capture:podman -f internal/runner/testdata/capture/Containerfile ...` (as root in the rootful leg), then `ANSIBLE_RUNNER_DOCKER_TEST=1 ANSIBLE_RUNNER_DOCKER_IMAGE=localhost/tpa-runner-capture:podman go test ./internal/runner/stream/ -run Docker -count=1 -v -timeout 60m`.
- Both steps fail the job if any `--- SKIP` line appears, so a skipped gated test could not pass silently.

### Which code path was exercised

- **Exec gate:** the provider's own Go Docker client (`internal/exec/container`) talks to Podman's compat API over `DOCKER_HOST`. This is the path a real `ansible_playbook_run` takes with the `container` target.
- **Runner gate:** the tests run `docker run -i --rm <image> ...` through the `docker` CLI with `DOCKER_HOST` pointing at Podman's socket (`internal/runner/stream/*_test.go`: `exec.CommandContext(ctx, "docker", "run", "-i", "--rm", image, ...)`). It tests the runner's stream codec against a worker started by that CLI, not the provider's Go client. The logs do not show which `docker` binary was on the runner; this experiment did not record its version.

## Results

All durations are Go's own test timings from the logs. Every test below printed `--- PASS` in both legs.

### Exec gate: real-engine tests

| Test | rootful | rootless |
|---|---|---|
| TestDockerCancel | 11.58 s | 13.75 s |
| TestDockerPipesStdinToStdout | 1.01 s | 1.51 s |
| TestDockerEnvAndExitCode | 0.50 s | 0.34 s |
| TestDockerIdleTimeout | 3.00 s | 2.91 s |
| TestDockerJobTimeout | 2.50 s | 2.23 s |
| TestDockerContextCancel | 2.13 s | 2.28 s |
| TestDockerProbe | 0.56 s | 0.65 s |

Log lines worth noting:

- TestDockerCancel: `cancel_test.go:121: Run after Cancel: worker exited with code 137` in both legs (rootful 439, rootless 491).
- TestDockerProbe: `engine {Version:4.9.3 APIVersion:1.41 OS:linux Arch:amd64}` in both legs.
- The step ran the whole `./internal/exec/container/` package, so its fake-engine tests also ran and passed. They do not touch Podman and are not counted here. `TestProbeBadHost` is among them.

### Runner gate

| Test | rootful | rootless |
|---|---|---|
| TestDockerWorkerRoundTrip | 3.90 s | 3.14 s |
| TestDockerWorkerRoundTrip/basic | 3.07 s | 2.00 s |
| TestDockerWorkerRoundTrip/secrets | 0.83 s | 1.15 s |
| TestDockerWorkerSSHKey | 1.08 s | 1.36 s |
| TestDockerCaptureImageMatchesVersions | 0.32 s | 0.42 s |

`-run Docker` selected three top-level tests, one of them with two subtests. The task brief called these "four tests"; the log shows three top-level tests, so that is what is reported here.

Capture image build (`podman build`, `FROM registry.access.redhat.com/ubi9/python-312@sha256:19e1e927...`, installs ansible-core 2.21.6 and ansible-runner 2.4.3): succeeded in both legs, about 16 s rootful (05:59:59Z to 06:06:15Z by log timestamps, mostly the base-image pull and `pip install`) and about 15 s rootless (05:59:59Z to 06:06:14Z). Resulting image `localhost/tpa-runner-capture:podman`, 1.13 GB.

## Observations

### "StopSignal SIGTERM failed to stop container ... in 10 seconds, resorting to SIGKILL"

Podman service log, once per leg: rootful `boring_taussig` at 00:05:49Z, rootless `priceless_cohen` at 00:05:47Z. The log line does not name a test. The timestamps match the end of TestDockerCancel in each leg (rootful finished 00:05:49, rootless about 00:05:48), and TestDockerCancel is the only test that runs over 10 s (11.58 s and 13.75 s). It is also the only test whose log shows exit code 137, which is 128 + SIGKILL. The match is by timestamp, not by container name.

What it is: `Cancel` stops the worker container, Podman sends SIGTERM, the container does not exit within Podman's default 10 s stop timeout, and Podman sends SIGKILL. The worker in that test is `sleep 60`. The likely reason SIGTERM does nothing is that `sleep` runs as PID 1 in the container and has no SIGTERM handler, and Linux does not deliver unhandled signals to PID 1. That reason is general Linux behaviour, not something these logs show.

Effect on a run: it adds about 10 s to `Cancel` when the worker ignores SIGTERM, which is why TestDockerCancel is the slowest test. The test passed, the container was removed, and `Run` returned with code 137 as the test expects. How Docker Engine compares on this test was not looked at in this experiment.

### Rootless: "Requested oom_score_adj=0 is lower than the current one, changing to 500"

Rootless service log only (10 occurrences, 00:05:37Z to 00:06:19Z; none in the rootful service log). The line says Podman was asked for `oom_score_adj=0`, found the current value higher, and set 500 instead. The logs do not say why the current value is higher or where 500 comes from; I did not look it up, so the cause is not established here. Effect on a run: none visible. The warning appears alongside passing tests, and no test asserts on the container's OOM score. I cannot tell from the logs whether a worker under memory pressure would be chosen by the kernel OOM killer sooner than under rootful Podman or Docker.

## Setup findings from the earlier failed run

Run 47461046323 failed in the job's own setup before the provider's tests produced results. Two causes, recorded as findings about running these gates on Podman, not about the provider:

1. **Rootless with a private `XDG_RUNTIME_DIR`:** `podman build` failed in crun with `sd-bus call: Interactive authentication required`. The runner user had no systemd user session for crun's systemd cgroup manager to talk to. Fix that worked in run 47585833391: `sudo loginctl enable-linger runner`, wait for `/run/user/<uid>/bus`, and export `XDG_RUNTIME_DIR=/run/user/<uid>` and `DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/<uid>/bus`. The cause of the original error was inferred from the job's own comment in [.github/workflows/ci.yml](../../.github/workflows/ci.yml); that file states no Podman or crun documentation mentions the error itself, and I did not read the failed run's log for this write-up.
2. **A bare image name:** the Docker-compatible API expanded `tpa-runner-capture` to `docker.io/library/tpa-runner-capture` and tried to pull it. Fix that worked: a fully qualified name, `localhost/tpa-runner-capture:podman` (`PODMAN_CAPTURE_IMAGE` and `ANSIBLE_RUNNER_DOCKER_IMAGE`). The same expansion is visible in the passing runs: the Exec gate's default test image `busybox:1.37` was pulled as `docker.io/library/busybox:1.37` (service log, both legs). That pull succeeded on this runner's default configuration; see "Not tested" for short-name enforcement.

Anyone pointing the provider at Podman should therefore give `target.container.image` a fully qualified name. This is a setup finding from the failed run, not a measured limitation of the provider.

## Not tested

- Any Podman 5.x. Only 4.9.3 was run.
- RHEL, Fedora or any distribution other than the Ubuntu 24.04 runner image.
- SELinux enforcing (SELinux was disabled on the runner, rootless `podman info` line 353). Bind mounts and volume labelling were not exercised.
- `target.container.registry_auth` against Podman. No test in these runs sends credentials to a registry.
- Pulls under a `registries.conf` with `short-name-mode = "enforcing"`. The runner's default configuration expanded and pulled `busybox:1.37`; what the effective mode was is not shown in the logs.
- The acceptance tests and the end-to-end test (`TestAccEndToEndBuildRunReadBack`). Neither ran in the `podman` job.
- An execution environment image built through the Docker provider (`kreuzwerker/docker` or the sibling provider) against Podman's socket. The only image built was the Runner gate's capture image, built with `podman build`.
- Podman on Windows or macOS (`podman machine`), and a remote Podman over `tcp://` or SSH.
- Which `docker` binary ran the Runner gate (the logs do not show it), and therefore whether it was Docker's CLI or a Podman shim.
- Tests other than the two gates: the lineage, receptor, content and drift gates.
- Long-running or heavy workloads. The longest test ran 13.75 s.

## Conclusion

The container target's real-engine tests (cancel, stdin to stdout, env and exit code, idle and job timeout, context cancel, probe) and the Runner gate's three tests pass on Podman 4.9.3, rootful and rootless, over the Docker-compatible socket on an Ubuntu 24.04 runner without SELinux. Cancel takes about 10 s longer than on a worker that handles SIGTERM, because Podman waits out its 10 s stop timeout before SIGKILL. The documentation may say Podman 4.9.3 was tested, rootful and rootless, and must not say more than that.
