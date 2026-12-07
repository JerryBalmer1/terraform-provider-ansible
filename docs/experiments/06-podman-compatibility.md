# 06: What in the provider and its tests assumes Docker rather than a Docker-compatible API, and what will Podman do with the six gates that never ran on it?

Up: [Experiments](README.md)

**Answer:** Partly measured, mostly read. Measured: run 47871710714 (commit fa8b416) confirms the two `podman` jobs still pass the Exec and Runner gates and that both skip checks call `tools/ci/no-skips.sh`. Read, not measured: an inventory of 25 Docker assumptions in `internal/exec`, `internal/provider`, the tests and `tools/`, each marked with what is known about Podman rootful and rootless. Not measured: the other six gates (EEBuild, E2E, Content, Drift, SSH, Registry) on Podman. They are added to the CI `podman` jobs in this change, with a prediction for each below, so the first run after the push can be read against it. Lane C (local run) did not happen: this machine has no `podman` (see "Lane C"). Nothing here covers Podman 5.x, SELinux enforcing, Podman on Windows or macOS, or RHEL.

This experiment has no `run.ps1` and no throwaway provider. Evidence is CI job logs saved as `temp\podman-rootful-run-47871710714.log` and `temp\podman-rootless-run-47871710714.log` (not committed), the repository source at commit fa8b416, and Podman source and docs fetched on 2026-12-07 (cited by URL). Where a Podman page could not be fetched the item says "not established".

## Lane A: the last push

Run 47871710714, commit fa8b416 ("CI: podman jobs call tools/ci/no-skips.sh for their skip checks"), read at 2026-12-07 about 17:00 UTC, while the run was still in progress.

| Job | Status | Conclusion |
|---|---|---|
| test (terraform 1.16.x) | completed | success |
| test (terraform latest) | completed | success |
| test EE image and tfansible.harness | completed | success |
| podman rootful (exec and runner gates) | completed | success |
| podman rootless (exec and runner gates) | completed | success |
| acceptance (terraform latest) | in progress | none yet |

The workflow run itself had no conclusion when read; the acceptance job was still running. Re-read it before relying on the table (the report that accompanied this file gives the status at the end of the task).

Both podman jobs call the shared script from both gate steps (job logs, step commands echoed):

| Leg | `bash tools/ci/no-skips.sh exec.log` | `bash tools/ci/no-skips.sh runner.log` |
|---|---|---|
| rootful | log line 413 | log line 702 |
| rootless | log line 464 | log line 761 |

No `--- SKIP` line and no "a gated test skipped" line appears in either log. The Exec gate's `-skip TestDockerRegistryAuth` is why no skip appears for the registry test.

## Setup of the change under test

`.github/workflows/ci.yml`, job `podman` (both legs). Each gate is its own step with `if: always()`, tees to its own log and ends with `bash tools/ci/no-skips.sh <log>`; the job keeps `continue-on-error: true`.

| Step | Variables, package, `-run` | New |
|---|---|---|
| Exec | `ANSIBLE_EXEC_DOCKER_TEST`, `./internal/exec/container/`, `-skip TestDockerRegistryAuth` | no |
| Runner | `ANSIBLE_RUNNER_DOCKER_TEST`, `./internal/runner/stream/`, `-run Docker`, image `localhost/tpa-runner-capture:podman` | no |
| EEBuild | `ANSIBLE_EE_BUILD`, `./internal/provider/`, `-run TestExecutionEnvironmentDockerBuild` | yes |
| E2E | `ANSIBLE_ACC_E2E`, `TF_ACC`, `./internal/provider/`, `-run TestAccEndToEndBuildRunReadBack` | yes |
| Content | `CONTENT_NETWORK`, `./internal/content/`, `-run TestNetwork` | yes |
| Drift | `ANSIBLE_BUILDER_DRIFT`, `./internal/builder/`, `-run TestDrift` | yes |
| SSH | `ANSIBLE_ACC_SSH`, `TF_ACC`, `ANSIBLE_E2E_IMAGE=localhost/tfansible-test-ee:dev`, `./internal/provider/`, `-run TestAccSSHTargetsE2E` | yes |
| Registry | `ANSIBLE_EXEC_REGISTRY_TEST`, `./internal/exec/container/`, `-run TestDockerRegistryAuth` | yes |

Podman-specific setup, all in the workflow, no provider code changed:

| Need | What the workflow does | Why |
|---|---|---|
| EE image for SSH | the job `needs: ee`, downloads the `tfansible-test-ee` artifact and runs `podman load` (`sudo podman` rootful); the gate gets `localhost/tfansible-test-ee:dev` | The image the Docker jobs use, so the comparison is like for like; avoids relying on `podman build --build-context` (the option exists, `docs/source/markdown/options/build-context.md` on main; the version that introduced it is not established) |
| `docker build` in the E2E, EEBuild and SSH gates | job env `DOCKER_BUILDKIT=0`, so the docker CLI uses the classic builder (`POST /build`) | Podman v4.9.3's `_ping` sets an empty `BuildKit-Version` header and has no Builder-Version header ([ping.go at v4.9.3](https://raw.githubusercontent.com/containers/podman/v4.9.3/pkg/api/handlers/compat/ping.go)); `register_images.go` on main registers `/build` and no `/session` or `/grpc` route ([register_images.go](https://raw.githubusercontent.com/containers/podman/main/pkg/api/server/register_images.go)). That the CLI would have tried BuildKit without the variable was not measured |
| Terraform | `hashicorp/setup-terraform` step | `TF_ACC` tests need the CLI; the old podman job did not |
| Image names | fully qualified (`localhost/...`) wherever the workflow chooses the name | Experiment 04: bare names are expanded to `docker.io` |
| Ports below 1024 (rootless) | nothing | No gate publishes a port below 1024: the registry test uses a kernel-chosen free port ([registry_test.go:63](../../internal/exec/container/registry_test.go)), the sshd containers publish none. [rootless.md](https://raw.githubusercontent.com/containers/podman/main/rootless.md): "Podman can not create containers that bind to ports < 1024" unless `net.ipv4.ip_unprivileged_port_start` is lowered |
| Socket path | unchanged (steps from experiment 04) | |
| Registry auth and insecure registries | nothing | the provider sends credentials per pull and sets no insecure option (inventory items 3 and 12) |

## Predicted outcome of each new step

To be compared with the first run after the push. "Confidence" is mine, not measured.

| Step | Rootful | Rootless | Why |
|---|---|---|---|
| Exec | pass | pass | Measured in experiment 04 and run 47871710714 |
| Runner | pass | pass | Same |
| Content | pass | pass | `internal/content` never touches an engine; needs only network (galaxy.ansible.com, github.com). Fails only if the runner cannot reach them |
| EEBuild | pass (medium) | pass (medium) | `docker build` of a rendered Containerfile through the classic builder; the only Podman-specific risk is that the CLI or the compat build endpoint rejects `--progress=plain` or a flag in the rendered file. No `RUN --mount`, heredoc or `# syntax` line appears in `internal/builder/render.go` (grep) |
| Drift | pass (medium) | **fail** (medium-high) | `driftDocker` bind-mounts a temp dir and the in-container trap runs `chown -R "$HOST_UID:$HOST_GID"` ([builder_test.go:178-190](../../internal/builder/builder_test.go)). Rootful: container root really is root, so chown to the runner's uid works. Rootless: container root already is the runner user, uid 1001 inside the user namespace is a sub-uid on the host, so the chown hands files to a sub-uid and `t.TempDir` cleanup or the read-back fails with permission denied. The mapping is general user-namespace behaviour; Podman's own text I could fetch is [volume.md](https://raw.githubusercontent.com/containers/podman/main/docs/source/markdown/options/volume.md): "If a container is created in a new user namespace, the UID and GID in the container may correspond to another UID and GID on the host", and the `:U` suffix exists to fix ownership. Not established from Podman docs: `--userns=keep-id` (the page returned 404) |
| Registry | uncertain, leaning fail | uncertain, leaning fail | Two risks. (1) The test needs the engine to push and pull over plain HTTP to `127.0.0.1:<port>` ([registry_test.go:32](../../internal/exec/container/registry_test.go) says it relies on the engine treating 127.0.0.0/8 as insecure by default); what Podman does was not read. The compat pull route has no `tlsVerify` parameter ([register_images.go](https://raw.githubusercontent.com/containers/podman/main/pkg/api/server/register_images.go): only the libpod pull and compat search routes list it), so the provider could not ask for it. (2) `registryAnswered` and `isConnectionError` match Docker's error wording ([loopback.go:49-99, 118-130](../../internal/exec/container/loopback.go)); Podman's wording for "no credentials", 401 and "connection refused" was never captured, and the test asserts on `RegistryReachable` ([registry_test.go:331-345](../../internal/exec/container/registry_test.go)) |
| E2E | uncertain, leaning fail | uncertain, leaning fail | The test builds `tfpa-acc-e2e:pass1` with the docker CLI and then hands that bare name to the provider's `ImageInspect`/`ImagePull`. Podman stores it as `localhost/tfpa-acc-e2e:pass1`. Experiment 04 saw a bare name expand to `docker.io/library/...` and a pull attempt; whether a bare name finds a `localhost/` image through the compat inspect was not measured. If it does not, the pull of `docker.io/library/tfpa-acc-e2e` fails |
| SSH | uncertain | uncertain | Needs (a) `docker network create` on Podman with working name resolution between the worker and `tfpa-acc-ssh-node1-<suffix>`: Podman's DNS-on-user-networks doc page returned 404, so **not established**; (b) a classic-builder `docker build --label` of `ubuntu:24.04` (short name) for the sshd image; (c) `docker image ls --filter label=` and `docker ps --format` on Podman. Rootless adds slirp4netns/pasta and aardvark-dns availability on the runner (not recorded in experiment 04) |
| EEBuild, E2E, SSH | | | Also pull `registry.access.redhat.com/ubi9/...` (fully qualified) and run `dnf`/`pip` for several minutes; a network failure there is environment, not Podman |

If the run contradicts a row, record which row and why in the next version of this file; do not edit the prediction.

## Lane B: Docker-specific assumptions

"Podman rootful / rootless" says what is known. **Passing CI** is run 47585833391 (experiment 04) or run 47871710714 (this one), Exec and Runner gates only, Podman 4.9.3, ubuntu-24.04, SELinux off. **Untested** means no run exercised it; it is not a statement that it fails.

### Container target (`internal/exec/container`)

| # | Where | Assumes | Podman rootful / rootless | How known |
|---|---|---|---|---|
| 1 | [container.go:93-99](../../internal/exec/container/container.go) `NewClient` | `client.FromEnv`; with `DOCKER_HOST` unset the default is `unix:///var/run/docker.sock` or `npipe:////./pipe/docker_engine` | Podman's sockets are elsewhere (`/run/tpa-podman/...` chosen by CI; rootless `$XDG_RUNTIME_DIR/podman/podman.sock`), so `DOCKER_HOST` or `engine_host` must be set. Works with it set, both modes | Passing CI. Default Podman socket paths on a real RHEL host and the `podman machine` Windows pipe: untested |
| 2 | [container.go:132-149](../../internal/exec/container/container.go) `HostConfig` | Only `NetworkMode` is set. No `Binds`, `Mounts`, `Privileged`, `UsernsMode`, `SecurityOpt` or `CapAdd`: the worker talks over stdin and stdout | Nothing there to differ under SELinux (no volume labels needed) or user namespaces (no host paths). The worker runs as the image's user in both modes | Read (source). Passing CI for no-network runs; a named `Network` (SSH gate): untested |
| 3 | [container.go:166-190](../../internal/exec/container/container.go) `ensureImage` | `ImageInspect` then `ImagePull` of the reference as written | Short names go through the engine's short-name resolution: `busybox:1.37` became `docker.io/library/busybox:1.37` on the runner (experiment 04). A bare local name was not found and a pull of `docker.io/library/<name>` was tried (experiment 04, setup finding 2). `short-name-mode = "enforcing"` untested | Passing CI (qualified or default-registry names) |
| 4 | [container.go:93](../../internal/exec/container/container.go), `RegistryAuth.header` (line 51 doc) | Credentials go in the pull's `X-Registry-Auth`; no `~/.docker/config.json`, no credential helper | The compat `/images/create` route documents `X-Registry-Auth` as "A base64-encoded auth configuration" ([register_images.go](https://raw.githubusercontent.com/containers/podman/main/pkg/api/server/register_images.go)). The handler (`images_pull.go`) returned 404, so what it does with it is not established. Podman's own `auth.json` is not read by the provider either (same limitation as Docker) | Docs read; behaviour untested (Registry gate never ran on Podman) |
| 5 | [container.go:229-262](../../internal/exec/container/container.go) `ContainerAttach` plus `stdcopy.StdCopy` | Multiplexed stdout/stderr stream without a TTY, stdin half-close | Works, both modes | Passing CI (TestDockerPipesStdinToStdout) |
| 6 | [container.go:240](../../internal/exec/container/container.go) `ContainerWait` with `WaitConditionNextExit`, registered before start | Docker's `next-exit` wait condition | Works, both modes (no missed fast exits observed) | Passing CI (TestDockerEnvAndExitCode, TestDockerContextCancel) |
| 7 | [container.go:276, 349-352](../../internal/exec/container/container.go) kill and `ContainerRemove{Force, RemoveVolumes}` | Kill by API, force remove | Works. SIGTERM-ignoring worker takes the 10 s stop timeout on `Cancel` (experiment 04) | Passing CI |
| 8 | [container.go:29, 129-131, 406-425](../../internal/exec/container/container.go) `Label` and `cancelByLabel` | `ContainerList` with a `label=` filter, then stop and remove each; "not found" and "removal in progress" (conflict) treated as success | Real-engine cancel passes (TestDockerCancel). The error codes Podman returns for a container already gone or being removed are exercised only by the fake engine | Passing CI for the happy path; fake engine (not Podman) for the error codes |
| 9 | [container.go:365-375](../../internal/exec/container/container.go) `Probe`, [controller_runtime_data_source.go:149-155](../../internal/provider/controller_runtime_data_source.go) | `ServerVersion` works; `OS` is `linux`, else "switch Docker Desktop to Linux containers" | Podman 4.9.3 reports `Version:4.9.3 APIVersion:1.41 OS:linux` (experiment 04). `podman machine` OS: untested. The error text names Docker Desktop and "Docker Engine" even when the engine is Podman | Passing CI; wording read |
| 10 | [loopback.go:15-22, 98-112](../../internal/exec/container/loopback.go) `LoopbackHint` | Text assumes Docker Desktop's VM, tells the user to run `docker run ... registry:2`, `docker port`, PowerShell | On Linux Podman (rootful or rootless) the service pulls from the host network, so the Docker Desktop explanation probably does not apply; the hint would be wrong text, not a wrong decision. `podman machine` is a VM and may show the experiment-05 problem: untested | Read; experiment 05 is Docker Desktop only |
| 11 | [loopback.go:49-71, 116-130](../../internal/exec/container/loopback.go) `connectionFailure`, `registryAnswerText` | Error text matched as lower-case strings from Docker 29.5.3 and `registry:2.8.3` ("connection refused", "no basic auth credentials", "denied:", ...) | Podman wraps registry errors in its own text (containers/image). Wording not captured | Untested |
| 12 | [loopback.go:162-186](../../internal/exec/container/loopback.go) `inspectImage` | `DistributionInspect` is available | `GET /distribution/{name}/json` is registered on main ("Return image digest and platform information by contacting the registry", responses 200, 401, 404; [register_distribution.go](https://raw.githubusercontent.com/containers/podman/main/pkg/api/server/register_distribution.go)). Whether v4.9.3 has it and what the handler returns for an unreachable registry: not established | Docs read (main only); untested |
| 13 | [registry_test.go:32, 120-135](../../internal/exec/container/registry_test.go) | A plain-HTTP registry on `127.0.0.1:<fixed port>` is accepted by the engine without configuration; the provider sets no insecure flag anywhere | The compat pull route has no TLS option. Whether containers/image allows HTTP for 127.0.0.0/8 by default was not read | Untested |

### Provider (`internal/provider`)

| # | Where | Assumes | Podman rootful / rootless | How known |
|---|---|---|---|---|
| 14 | [playbook_run_action.go:193-216](../../internal/provider/playbook_run_action.go), [controller_runtime_data_source.go:75-87](../../internal/provider/controller_runtime_data_source.go) | Schema text names Docker Engine, `unix:///var/run/docker.sock`, `npipe:////./pipe/docker_engine`, and says Podman 4.9.3 was tested rootful and rootless (experiment 04) | Accurate for Exec and Runner. Names no Podman socket path | Docs; experiment 04 |
| 15 | [playbook_run_action.go:843](../../internal/provider/playbook_run_action.go) and [spawn_exec.go](../../internal/provider/spawn_exec.go) | "the EE has no Docker socket": spawned children run on the controller side, not from inside the EE | Same under Podman; nothing is mounted | Read |
| 16 | [execution_environment_resource.go:162-163](../../internal/provider/execution_environment_resource.go) | The provider never builds the image; the user points "the Docker provider's image build" at `context_path` with `dockerfile = "Containerfile"` | An image built by a Docker provider against Podman's socket: untested (experiment 04 "Not tested") | Docs; untested |
| 17 | [internal/inventory/connection.go:15-28, 158](../../internal/inventory/connection.go), [inventory_common.go:80-98](../../internal/provider/inventory_common.go) | The container connection type is `docker` and becomes `community.docker.docker`, which drives the docker CLI inside the EE | Not applicable to the worker. For a Podman user whose managed hosts are Podman containers the plugin name would be `containers.podman.podman`, which the provider cannot render. No test covers `docker` connections against any engine | Read. **Not in either gap list** |
| 18 | [internal/runner/stream/stream.go:44](../../internal/runner/stream/stream.go) `container_volume_mounts` | Runner's `settings` key is carried through the stream and ignored | Nothing mounted by the provider | Read |

### Tests and tooling

| # | Where | Assumes | Podman rootful / rootless | How known |
|---|---|---|---|---|
| 19 | [docker_test.go:54, 148, 216](../../internal/runner/stream/docker_test.go), [acceptance_e2e_test.go:61, 99](../../internal/provider/acceptance_e2e_test.go), [acceptance_ssh_e2e_test.go:72-88, 176, 222-229, 294, 305](../../internal/provider/acceptance_ssh_e2e_test.go), [execution_environment_build_test.go:75, 82](../../internal/provider/execution_environment_build_test.go), [builder_test.go:189](../../internal/builder/builder_test.go) | The `docker` CLI is on PATH and talks to the engine through `DOCKER_HOST` (the E2E and SSH tests `t.Fatalf` if `exec.LookPath("docker")` fails) | Requires a docker CLI in front of Podman. On the runner a docker CLI exists; its version was never recorded (experiment 04). A host with only `podman` fails every one of these gates before the engine is involved | Read. Runner gate passes with the runner's docker CLI (passing CI) |
| 20 | `docker build` in [acceptance_e2e_test.go:99](../../internal/provider/acceptance_e2e_test.go), [execution_environment_build_test.go:75](../../internal/provider/execution_environment_build_test.go), [acceptance_ssh_e2e_test.go:289](../../internal/provider/acceptance_ssh_e2e_test.go) | BuildKit by default; `--progress=plain`; `--label` on build | Podman's compat build is the classic `/build` (see Setup). The CI job sets `DOCKER_BUILDKIT=0`. `--progress` with the classic builder: untested | Docs and source read; untested |
| 21 | [builder_test.go:178-190](../../internal/builder/builder_test.go) `driftDocker` | `-v <tempdir>:/work` with no `:z` or `:Z`; the in-container trap `chown`s to `HOST_UID:HOST_GID`; container user is root | Rootful: works as on Docker (prediction). Rootless: the chown targets a sub-uid (prediction above). SELinux enforcing: see the RHEL section. Podman does not relabel by default ([volume.md](https://raw.githubusercontent.com/containers/podman/main/docs/source/markdown/options/volume.md): "By default, Podman does not change the labels set by the OS") | Docs read; untested |
| 22 | [acceptance_ssh_e2e_test.go:94-130](../../internal/provider/acceptance_ssh_e2e_test.go) | A user-created network, `--hostname`, and workers reaching sshd containers by container name | Podman's DNS-on-user-networks text not established (page 404). Network labels and `docker network ls --filter label=`: untested | Untested |
| 23 | Short image names: [container_test.go:28](../../internal/exec/container/container_test.go) `busybox:1.37`, [registry_test.go](../../internal/exec/container/registry_test.go) `registry:2.8.3`, [builder_test.go:18](../../internal/builder/builder_test.go) `python:3.12-slim@sha256:...`, `ubuntu:24.04` in [testdata/ssh_e2e/target/Dockerfile](../../internal/provider/testdata/ssh_e2e/target/Dockerfile) | Docker Hub is the default registry | Resolved by Podman's `unqualified-search-registries` and short-name-mode. The runner's default pulled `busybox:1.37` (experiment 04). Enforcing mode, which prompts and fails without a TTY, untested | Passing CI (default config); untested otherwise |
| 24 | [tools/sweep/Sweep.ps1:14-108](../../tools/sweep/Sweep.ps1), [.build.ps1:359-383](../../.build.ps1) | `docker ps -a -q --no-trunc --filter label=...`, `docker inspect <ids>` as a JSON array with `Id`, `Created`, `Config.Labels`, `docker rm -f -v`, `docker version --format '{{.Server.Version}}'` | The sweep's label (`io.github.jerrybalmer1.terraform-provider-ansible.worker`) is set by the provider and Podman keeps labels (passing CI cancel by label). The sweep itself against a Podman socket, and the shape of Podman's compat `inspect` JSON: untested. CI never runs it | Untested |
| 25 | [.build.ps1:291-310](../../.build.ps1) `Gated` | The gate list and variables are engine-neutral; the tasks call `docker` implicitly through the tests; no `-Engine` switch | On Windows, Podman needs `DOCKER_HOST` set to the machine's pipe and a docker CLI; neither is set up by the task. CI sets `DOCKER_HOST` by hand | Read; untested |

Not an assumption but worth recording: the `ee` and `acceptance` jobs use `docker build --build-context` ([ci.yml](../../.github/workflows/ci.yml), `ee` job). That is Docker-only in this repository; the podman jobs avoid it by loading the image.

### Cross-check with the gap lists in `temp`

`temp\claude.md` and `temp\google.md` were read for Podman and Red Hat items.

| Item | In a gap list | In this inventory | Note |
|---|---|---|---|
| "Podman: Docker Engine API only; your research note says the compatible socket was never tested" (`claude.md` line 9) | yes | yes | Out of date: experiment 04 tested Exec and Runner on 4.9.3 rootful and rootless. The remaining gaps are items 3, 4, 10-13, 16, 19-25 |
| "Podman / Rootless Container Runtime Polish ... rootless volume mount permissions and SELinux `:Z` labeling" (`google.md` line 624) | yes | partly | The worker mounts nothing (items 2, 18). The only bind mount in the repository is the Drift test (item 21). The gap list's premise, that the provider mounts volumes, does not match the code |
| "Linux users running rootless Podman ... or remote `DOCKER_HOST` endpoints may hit friction" (`google.md` line 338) | yes | partly | Remote `DOCKER_HOST` over `tcp://` or SSH is not measured for Docker either; item 1 |
| Authenticated Private Galaxy / Automation Hub, pre-built EE pulls | yes | no | Not engine assumptions. The pre-built image path does exist (`target.container.image`) |
| Private registry pulls for EE images | yes (`claude.md`) | yes (item 4) | Implemented as `registry_auth` (Unreleased in the changelog); the gap list is older. Podman behaviour untested |
| Podman connection plugin for inventory (`containers.podman.podman`) | no | yes (item 17) | New gap |
| Test and tooling dependence on the docker CLI (items 19, 20, 24, 25) | no | yes | New gap |
| Error-text matching and the Docker-Desktop-only hint (items 10-12) | no | yes | New gap |
| Rootless chown in the Drift test (item 21) | no | yes | New gap (predicted, not measured) |
| Podman 5.x | no | listed under "Not tested" | Neither list; experiment 04 covers 4.9.3 only |

## Lane C: local measurement

Not run. On this machine (Windows 11, 2026-12-07): `podman` is not on PATH (`Get-Command podman` returns nothing); WSL lists `docker-desktop` (running) and `Ubuntu` (stopped), no Podman machine; `docker context ls` shows `default` and `desktop-linux` (Docker Desktop). Per the task nothing was installed.

What would be needed to run the eight gates locally against Podman:

1. Podman for Windows installed, then `podman machine init` and `podman machine start` (a WSL2 or Hyper-V machine; this is where Docker Desktop and a Podman machine would share the WSL2 kernel).
2. A `docker` CLI on PATH (Docker Desktop's is present) with `DOCKER_HOST` set to the Podman machine's named pipe or SSH URI, so the gates' `docker` calls reach Podman and not Docker Desktop. Podman's pipe name was not looked up.
3. `$env:DOCKER_BUILDKIT = '0'` for the build-based gates.
4. A pre-loaded `localhost/tfansible-test-ee:dev` (or `podman build`) for the SSH gate, then `Invoke-Build Gated -Gate <name> -LogPath temp\podman-<name>.log` one gate at a time.
5. The classification column the task asked for (provider assumes Docker, test assumes Docker, Podman on Windows differs from Linux, environment) is empty: nothing was run.

## Not tested

- Everything under "Predicted outcome" until the first run after the push.
- Podman 5.x; Podman versions other than 4.9.3.
- SELinux enforcing, RHEL, Fedora; `registries.conf` with `short-name-mode = "enforcing"`.
- `podman machine` on Windows or macOS; remote Podman over `tcp://` or SSH.
- Which `docker` CLI version the runner uses and whether it would pick BuildKit against Podman without `DOCKER_BUILDKIT=0`.
- Podman's `X-Registry-Auth` handling, insecure-registry defaults, `/distribution` on 4.9.3, error wording.
- DNS between containers on a user-created Podman network (docs page not fetched).
- The sweep tooling and `.build.ps1` against Podman.

## Proposed work list

Each item ships alone. "Gate" is what proves it. "Mode" is rootful, rootless or both. Items 1-3 are read-the-run items and should come first; the order after them follows how much each unblocks.

| # | Change | Gate that proves it | Mode |
|---|---|---|---|
| 1 | Push this change; read the first run against the prediction table; record the real results and the failing line of each failing step in an addendum to this file | the eight new steps | both |
| 2 | For every step that fails because of the workflow rather than the provider (image names, BuildKit, DNS, ports), fix the workflow only | the failing step | per failure |
| 3 | Record the docker CLI version and `podman info` network backend (netavark, aardvark-dns, slirp4netns/pasta) in the job | any (informational) | both |
| 4 | Make `LoopbackHint` and the "Docker Desktop" wording in `controller_runtime_data_source.go:149-155` engine-aware: use `Probe`'s engine name, show the Docker-Desktop paragraph only there | Registry (the hint cases) plus `loopback_test.go` | both |
| 5 | Capture Podman's real error text for refused, timed-out, 401 and unauthenticated pulls and extend `connectionFailure` and `registryAnswerText` with fixtures taken from it | Registry | both |
| 6 | Drift test: make the ownership trap work when container root is the host user (for example `--userns=keep-id` with the right uid, or `:U`), and skip the `chown` when ids already match | Drift | rootless |
| 7 | When a pull of a bare name ends at `docker.io` and the engine is Podman, say "use a fully qualified image name" in the error | E2E, Exec | both |
| 8 | Let the tests pick the container CLI (`ANSIBLE_TEST_CONTAINER_CLI`, default `docker`) so a host with only `podman` can run the gates; pass it through `.build.ps1` and `Gated.ps1` | Runner, E2E, EEBuild, SSH, Drift | both |
| 9 | Let the sweep run against any Docker-compatible socket and check the inspect JSON shape on Podman (`Sweep.ps1`, `Invoke-Build Sweep`) | `Invoke-Build ScriptTest` plus a sweep after a gate run | both |
| 10 | Document the Podman socket paths and the `DOCKER_HOST`/`engine_host` setup in the `engine_host` descriptions; keep the "tested" sentence to what is measured | docs drift check | both |
| 11 | Decide whether the inventory `docker` connection type needs a Podman sibling (`containers.podman.podman`); product decision, no gate until decided | none yet; an acceptance case with a Podman container host | both |
| 12 | Run the gates on `podman machine` (needs Podman installed locally, Lane C) and record the experiment-05 behaviour for it | all eight, locally | rootful-like VM |

### RHEL and SELinux items (required before version 1, not in scope now)

| # | Change | Gate | Mode |
|---|---|---|---|
| R1 | A RHEL 9 (or compatible) runner leg with SELinux enforcing, so the gates run where Podman is the platform engine | all eight | both |
| R2 | Bind mounts need `:z` or `:Z` under enforcing SELinux ([volume.md](https://raw.githubusercontent.com/containers/podman/main/docs/source/markdown/options/volume.md): Podman does not relabel by default). The only bind mount today is the Drift test; add the label there and decide how any future provider mount is labelled | Drift | both |
| R3 | `short-name-mode = "enforcing"` (RHEL default is not established here): unqualified image names fail without a TTY; qualify every image the tests use and document the requirement for `target.container.image` | Exec, Registry, SSH, E2E | both |
| R4 | The provider's own behaviour on the Podman that RHEL ships (version not established here): re-run Exec and Runner on that version before saying "tested" | Exec, Runner | both |
| R5 | FIPS, system-wide `registries.conf` and `policy.json` signature policy, and subuid/subgid ranges on enterprise hosts | Registry, Exec | rootless mostly |
