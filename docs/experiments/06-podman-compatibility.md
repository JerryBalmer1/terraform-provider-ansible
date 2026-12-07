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

(Written before the first run of the widened jobs. Superseded by the reordered list in "Addendum: run 47877620239"; kept as written.)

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

## Addendum: run 47877620239 (first run of the widened podman jobs)

Run 47877620239, commit 7e6a056 ("CI: podman jobs run all eight gates; add experiment 06 Podman compatibility inventory"), started 2026-12-07 17:20:51 UTC, read after it completed. The predictions above are left as written. Job logs: `temp\podman-rootful-run-47877620239.log` (job 146834621578) and `temp\podman-rootless-run-47877620239.log` (job 146834621675), not committed. Result lines were counted from the real `--- PASS/FAIL/SKIP:` lines inside each gate step's own output. No `--- SKIP` line appears in either log and `no-skips.sh` never printed "a gated test skipped".

### The other jobs

| Job | Conclusion |
|---|---|
| test (terraform 1.16.x) | success |
| test (terraform latest) | success |
| test EE image and tfansible.harness | success |
| acceptance (terraform latest) | success (unaffected: it did not need the podman jobs and its steps are unchanged) |
| podman rootful (all gates) | failure (`continue-on-error`) |
| podman rootless (all gates) | failure (`continue-on-error`) |
| workflow run | success, because both podman jobs are `continue-on-error` |

### Per step

Steps are the job's step names; "go test ran" says whether go test produced result lines.

| Step | Rootful | Rootless | go test ran | Result lines (both legs unless noted) |
|---|---|---|---|---|
| Exec | success, 23 s | success, 22 s | yes | 45 top-level and 33 sub-test PASS (the same figure in both legs; includes the fake-engine tests, as in experiment 04), 0 FAIL, 0 SKIP |
| Runner | success, 6 s | success, 5 s | yes | 3 top-level and 2 sub-test PASS |
| `podman load (EE image)` | **failure**, 22 s | **failure**, 20 s | n/a (setup) | see below |
| EEBuild | failure, 24 s | failure, 22 s | yes, one test | `--- FAIL: TestExecutionEnvironmentDockerBuild` (2.2 s, 3.2 s rootless) |
| E2E | failure, 2 s | failure, 1 s | yes, one test | `--- FAIL: TestAccEndToEndBuildRunReadBack` (0.62 s rootful) |
| Content | success, 2 s | success, 3 s | yes | `--- PASS: TestNetwork` (1.47 s rootful) |
| Drift | success, 8 s | failure, 7 s | yes | rootful: PASS `TestDriftOutputUsable` (2.71 s), PASS `TestDrift` (4.69 s). Rootless: FAIL both (2.35 s, 4.21 s) |
| SSH | failure, 18 s | failure, 16 s | yes, one test | `--- FAIL: TestAccSSHTargetsE2E` (17.67 s rootful) |
| Registry | failure, 3 s | failure, 3 s | yes, one test | `--- FAIL: TestDockerRegistryAuth` (2.60 s rootful, 2.86 s rootless) |

### Failing lines

**Setup, before any gate: `podman load (EE image)`** (both legs; a workflow problem, not a gate result). The artifact downloaded and the load worked, then the inspect of the name the workflow expected failed:

```
Loaded image: docker.io/library/tfansible-test-ee:dev
Error: localhost/tfansible-test-ee:dev: image not known
##[error]Process completed with exit code 125.
```

`podman load` keeps the name `docker save` wrote. My comment in the workflow said it would land as `localhost/...`; that was a guess and it was wrong. The step ended the SSH gate's image (see SSH).

**EEBuild and E2E** (both legs, identical text):

```
docker build --progress=plain -f .../ctx/Containerfile -t tfpa-ee-buildtest:c4a9cd147b7f .../ctx: exit status 125
DEPRECATED: The legacy builder is deprecated and will be removed in a future release.
            BuildKit is currently disabled; enable it by removing the DOCKER_BUILDKIT=0
            environment-variable.
unknown flag: --progress
```

E2E: `Step 1/3 error: Check failed: Check 2/2 error: docker build: exit status 125` with the same body. The docker CLI rejected the test's own flag before contacting Podman: `--progress` is a BuildKit flag and the CI job had selected the classic builder with `DOCKER_BUILDKIT=0`. Neither gate reached the image build, the container run or the short-name question.

**Drift, rootless only:**

```
TestDriftOutputUsable: testing.go:1369: TempDir RemoveAll cleanup: unlinkat .../out/c/_build/exclude-collections.txt: permission denied
TestDrift: testing.go:1369: TempDir RemoveAll cleanup: unlinkat .../out/minimal/orig/Containerfile: permission denied
```

`TestDrift` printed `docker output:` with `Complete! The build context can be found at ...` for all five cases before it failed, so its own checks ran and the failure is the cleanup. Rootful passed both tests unchanged.

**SSH** (both legs):

```
Run acc-ssh-6fd633fc (worker exit code -1): container target: pull image
localhost/tfansible-test-ee:dev: Error response from daemon: {"message":"connection refused"}.
Hint: the Docker Engine tried to connect to localhost, the registry address in the image name, and the connection was refused. ...
On Docker Desktop that network is a VM ...
```

Podman service log, rootful: `Trying to pull localhost/tfansible-test-ee:dev... Failed, retrying in 1s ... initializing source docker://localhost/tfansible-test-ee:dev: pinging container registry localhost: Get "https://localhost/v2/": dial tcp [::1]:443: connect: connection refused`. The image was missing locally (see the load failure), so the provider's `ImageInspect` missed, it pulled, and Podman treated `localhost` as a registry host. The test cleanup proof passed (nothing left behind). The step never reached the network, sshd or name resolution.

**Registry** (both legs):

```
registry_test.go:229: push 127.0.0.1:37345/tpa-registry-test/busybox:1.37: Error response from daemon:
{"errorDetail":{"message":"trying to reuse blob sha256:5a9bfd99... at destination: pinging container registry 127.0.0.1:37345:
Get \"https://127.0.0.1:37345/v2/\": http: server gave HTTP response to HTTPS client"}, ...
```

The first step of the test that talks to its own registry, the test's own `ImagePush`, failed: Podman used HTTPS against a plain-HTTP registry on `127.0.0.1`. The provider's `Target` was never reached.

### Comparison with the predictions

| Step | Rootful predicted | Rootful actual | Rootless predicted | Rootless actual |
|---|---|---|---|---|
| Exec | pass | pass | pass | pass |
| Runner | pass | pass | pass | pass |
| Content | pass | pass | pass | pass |
| EEBuild | pass (medium) | **fail** (workflow plus test flag, before the build) | pass (medium) | **fail** (same) |
| Drift | pass (medium) | pass | **fail** (medium-high) | **fail**, as predicted, same mechanism |
| Registry | uncertain, leaning fail | fail (insecure-registry default) | uncertain, leaning fail | fail (same) |
| E2E | uncertain, leaning fail | fail, **for a different reason** (flag; never reached short names) | uncertain, leaning fail | fail, different reason |
| SSH | uncertain | fail, **for a different reason** (image name from `podman load`; never reached DNS) | uncertain | fail, different reason |

Right: Exec, Runner, Content, Drift rootful and rootless, and the direction of Registry. Wrong or unsettled: EEBuild (predicted pass), and the reasons for E2E and SSH. The two things the E2E and SSH predictions were really about, bare-name resolution for a locally built image and DNS between containers, are still unmeasured: both gates failed earlier.

What the inventory got wrong:

- Item 20 listed `--progress` as "untested" and the EEBuild prediction named it as a risk, but the workflow set `DOCKER_BUILDKIT=0` anyway. Setting it was my decision and it caused the failure: the CLI never reaches Podman with a flag the classic builder does not have. The inventory should have said "`--progress` is invalid with `DOCKER_BUILDKIT=0`", which is documented docker CLI behaviour I did not check.
- Item 13 said Podman's treatment of 127.0.0.0/8 was unread. Measured: Podman 4.9.3 does not treat it as insecure by default (the push got an HTTP answer to an HTTPS request).
- The workflow comment on `podman load` was wrong about the resulting name (new item 26).
- Item 10 said the Docker Desktop hint "would be wrong text, not a wrong decision". Observed: it was printed on Podman for a missing local image whose name begins `localhost/`.
- Item 21 was right, with one more fact: the container's own work completes under rootless; only the host-side cleanup fails.

### Classification

| Failure | Class | Inventory item |
|---|---|---|
| `podman load` name | workflow setup | 26 (new) |
| `unknown flag: --progress` in EEBuild and E2E | test assumes Docker (BuildKit flag), triggered by the workflow's `DOCKER_BUILDKIT=0` | 20 |
| Drift rootless cleanup | test assumes Docker (chown to the host uid; rootful and Docker Linux keep host ids, rootless does not) | 21 |
| Registry push over HTTPS | Podman behaviour that needs deciding (no insecure default for 127.0.0.0/8, and the compat API has no TLS option), met by a test that assumes Docker's default | 13 |
| SSH pull of `localhost/...` and the Docker Desktop hint | cause: workflow setup (26); the hint text on Podman is provider-assumes-Docker | 26 (new), 10 (confirmed) |
| Missing local `localhost/` image becomes a pull from a registry named `localhost` | provider assumes Docker's behaviour for a miss; Podman needs deciding | 27 (new) |

New inventory items:

| # | Where | Assumes | Podman rootful / rootless | How known |
|---|---|---|---|---|
| 26 | [ci.yml](../../.github/workflows/ci.yml) `podman load` step | An image saved by Docker loads under a `localhost/` name | It keeps its Docker name, `docker.io/library/tfansible-test-ee:dev`, rootful and rootless | Measured, run 47877620239, both legs |
| 27 | [container.go:166-190](../../internal/exec/container/container.go) `ensureImage`, [loopback.go:23-32](../../internal/exec/container/loopback.go) `registryOf` | A reference whose first component is `localhost` is a registry; a local-image miss goes straight to a pull | Podman 4.9.3 pulled from `https://localhost/v2/` (port 443) and was refused, producing the same error and the Docker Desktop hint. Whether Podman would have found the image under another name was not tested | Measured (SSH step), both legs |

Update to item 10: measured on Podman 4.9.3, the hint text ("On Docker Desktop that network is a VM", `docker run -d --name registry ...`) was printed for a Podman pull failure. Update to item 11: Podman's error body for a refused connection is `{"message":"connection refused"}`, which matches `connectionFailure`; wording for 401 and "no credentials" is still uncaptured because the Registry test stopped at its first push.

### What was fixed in this change (not provider code)

| Failure | Fix | File |
|---|---|---|
| `podman load` name | `podman tag docker.io/library/tfansible-test-ee:dev localhost/tfansible-test-ee:dev` after the load | `.github/workflows/ci.yml` |
| `--progress` with the classic builder | The two tests pass `--progress=plain` only when `DOCKER_BUILDKIT` is not `0` (`buildProgressArgs`); the build and everything the tests assert is unchanged, and no skip was added | `internal/provider/execution_environment_build_test.go`, `internal/provider/acceptance_e2e_test.go` |
| Drift rootless | The trap runs `chown` only when `/work` looks owned by `HOST_UID` from inside the container; `chmod` still always runs | `internal/builder/builder_test.go` |
| Registry insecure default | The test takes an optional `ANSIBLE_EXEC_REGISTRY_TEST_PORT` (unset: a free port as before); the Podman jobs set it to 5077 and declare `127.0.0.1:5077` insecure in a `registries.conf.d` drop-in written before the service starts | `internal/exec/container/registry_test.go`, `.github/workflows/ci.yml` |

None of these has been run on Podman. The Drift fix was not run anywhere: `Invoke-Build` does not run the gated tests, and the trap only runs in a Linux container. That Podman honours the drop-in for the compat push and pull is an expectation. If the Registry step still fails with the same error, the drop-in is not being honoured by the service and the next step is to try `podman system service` restarted after the file is written or the Podman-level `containers.conf`; do not change the provider.

### Provider-assumes-Docker: proposed changes, not made

| Change | Files | Gate step that proves it |
|---|---|---|
| Name the engine in `LoopbackHint` and the pull error: show the Docker Desktop paragraph and the `docker run` fix only when the engine is Docker Desktop (from `Probe`'s engine name, which `ServerVersion` returns); for Podman and other engines say the engine could not reach the registry address | `internal/exec/container/loopback.go`, `container.go` (`pullError`), `internal/provider/controller_runtime_data_source.go:149-155`, `loopback_test.go` | SSH step when the image is missing (it printed the wrong hint), and the Registry step's pull-failure cases |
| When the engine is Podman and an image reference is `localhost/...` and not present, say "the image is not on the engine; load or build it with this name" instead of a registry-connection hint | `container.go` (`ensureImage`, `pullError`), `loopback.go` (`registryOf` stays; the hint branch changes) | SSH step with the load fix removed (negative case) or a new unit case |
| Capture Podman's wording for 401, "no credentials" and unreachable registries and extend `registryAnswerText` / `connectionFailure` | `internal/exec/container/loopback.go` and its tests | Registry step (needs the push to succeed first) |

### Work list, reordered from measured results

Ranked by how many gate steps (rootful plus rootless legs counted separately) the item unblocks or settles. "Mode" is where it applies.

| # | Change | Gate step that proves it | Mode | Why here |
|---|---|---|---|---|
| 1 | Push this change and read the next run | EEBuild, E2E, SSH, Registry, Drift rootless | both | Six of the nine failing gate steps (EEBuild, E2E and SSH, in both modes) never reached the code they test, and the fixes for the rest are untested; the E2E short-name question and the SSH DNS question cannot be answered until then |
| 2 | Registry decision: if the drop-in works, document that Podman users must list their plain-HTTP registry in `registries.conf`; if it does not, decide between a Podman-specific CI step and giving up the Registry gate on Podman. The provider cannot request insecure pulls: the compat pull route has no `tlsVerify` | Registry | both | Blocks 2 steps and decides whether `registry_auth` can be called tested on Podman |
| 3 | Engine-aware hint text (above) | SSH (negative case), Registry | both | Wrong guidance was shown to a user in 2 steps; it is the only provider behaviour seen failing |
| 4 | Image-miss handling for `localhost/` names (above) | SSH, E2E | both | Needed if E2E or SSH show bare or `localhost/` names failing after item 1 |
| 5 | Capture Podman's registry error wording and extend the matched strings | Registry | both | Waits on item 2 |
| 6 | Tests pick the container CLI (`ANSIBLE_TEST_CONTAINER_CLI`, default `docker`) and `.build.ps1`/`Gated.ps1` pass it | Runner, E2E, EEBuild, SSH, Drift | both | Not measured as failing; needed to run the gates on a host with only `podman` |
| 7 | Sweep against any Docker-compatible socket; check the inspect JSON on Podman | `Invoke-Build ScriptTest` plus a sweep after a gate run | both | Untested only |
| 8 | Document the Podman socket paths and the `DOCKER_HOST`/`engine_host` setup; keep the "tested" sentence to what is measured | docs drift check | both | |
| 9 | Decide whether the inventory `docker` connection type needs a Podman sibling | none yet | both | Product decision |
| 10 | Gates on `podman machine` (needs Podman installed locally; not done, per the owner) | all eight, locally | VM | Not in scope while CI on Linux is the test bed |

Item 1 of the earlier list (Drift ownership) is done in this change, pending item 1 above.

First work item: **1, push this change and read the next run.** Three gates in both legs failed before running what they exist to test, and the workflow and test fixes for them, plus the Drift and Registry fixes, exist only on this machine. Until they run, every other item is ranked on a failure that was not the gate's own.

### RHEL and SELinux items (required before version 1, not in scope now)

Unchanged from the section above. This run adds nothing to it: SELinux was off on the runner.

## Addendum 2: run 47880188263 (the fixes from addendum 1, run on Podman)

Run 47880188263, commit fa6b2ab ("Podman CI: fix workflow and test assumptions found in first eight-gate run; record results in experiment 06"), started 2026-12-07 17:33:25 UTC, read after it completed. Earlier predictions and the first addendum are left as written. Job logs: `temp\podman-rootful-run-47880188263.log` (job 146843643988), `temp\podman-rootless-run-47880188263.log` (job 146843643904) and `temp\acceptance-run-47880188263.log` (job 146843643883), not committed. Every figure below was read from `--- PASS/FAIL/SKIP` and `ok`/`FAIL` lines inside each gate step's own output, not from step conclusions. Neither podman log has a `--- SKIP` line or the "a gated test skipped" line (count 0 in each).

### The other jobs

| Job | Conclusion |
|---|---|
| test (terraform 1.16.x) | success |
| test (terraform latest) | success |
| test EE image and tfansible.harness | success |
| acceptance (terraform latest, Docker on Linux) | success. Result lines: `TestDrift` and `TestDriftOutputUsable`, `TestExecutionEnvironmentDockerBuild`, `TestDockerRegistryAuth` and `TestDockerCancel` PASS in the opt-in gates step; `TestAccEndToEndBuildRunReadBack` and `TestAccSSHTargetsE2E` PASS in the TestAcc step. The changed tests still pass on Docker. |
| podman rootful (all gates) | failure (`continue-on-error`); one gate failed, Registry |
| podman rootless (all gates) | failure (`continue-on-error`); one gate failed, Registry |
| workflow run | success, because both podman jobs are `continue-on-error` |

### Per step, run 1 and run 2

Run 1 is 47877620239 (addendum 1). Durations are seconds; "FAIL" is a `--- FAIL` line in the step's own output.

| Step | Rootful run 1 | Rootful run 2 | Rootless run 1 | Rootless run 2 |
|---|---|---|---|---|
| Exec | PASS, 23 s | PASS, 23 s (`ok` 21.9 s) | PASS, 22 s | PASS, 21 s (`ok` 20.8 s) |
| Runner | PASS, 6 s | PASS, 5 s (3 top-level, 2 sub-test PASS) | PASS, 5 s | PASS, 5 s (same) |
| `podman load (EE image)` (setup) | FAIL, 22 s (`image not known`) | success, 20 s | FAIL, 20 s | success, 18 s |
| EEBuild | FAIL, 24 s (`unknown flag: --progress`) | PASS, 57 s (`TestExecutionEnvironmentDockerBuild` 38.0 s) | FAIL, 22 s | PASS, 72 s (53.6 s) |
| E2E | FAIL, 2 s (same flag) | PASS, 19 s (`TestAccEndToEndBuildRunReadBack` 18.3 s) | FAIL, 1 s | PASS, 20 s (19.4 s) |
| Content | PASS, 2 s | PASS, 2 s (`TestNetwork` 1.26 s) | PASS, 3 s | PASS, 1 s (1.21 s) |
| Drift | PASS, 8 s | PASS, 6 s (`TestDriftOutputUsable` 1.71 s, `TestDrift` 4.09 s) | FAIL, 7 s (TempDir cleanup, permission denied) | PASS, 7 s (2.30 s, 4.09 s) |
| SSH | FAIL, 18 s (pull of `localhost/...`) | PASS, 14 s (`TestAccSSHTargetsE2E` 12.9 s) | FAIL, 16 s | PASS, 16 s (15.1 s) |
| Registry | FAIL, 3 s (push over HTTPS) | **FAIL**, 3 s (one sub-test) | FAIL, 3 s | **FAIL**, 4 s (one sub-test) |

Exec has 45 top-level and 33 sub-test PASS lines in both legs of run 2 (counted from the logs), the same figures as run 1, with no FAIL and no SKIP. Seven of the eight gates now pass in both modes, and the only failing step in either job is Registry. Registry's own results, rootful (rootless is the same apart from timings): `no_credentials_are_refused`, `wrong_password_fails_without_leaking_either_password`, `right_credentials_pull_and_run`, `image_present_needs_no_credentials` and `registry_that_wants_a_password_counts_as_reachable` PASS; `closed_loopback_port_is_unreachable_and_carries_the_hint` FAIL.

### The one failing step

```
registry_test.go:351: status = {Present:false RegistryChecked:true RegistryReachable:true Reason:}, want an unreachable registry
--- FAIL: TestDockerRegistryAuth/closed_loopback_port_is_unreachable_and_carries_the_hint (0.00s)
```

Both legs, identical. Does the gate reach the code it tests? **Yes.** The `registries.conf.d` drop-in works for the compat API: the push to `127.0.0.1:5077` succeeded and the provider's authenticated pull ran (`right_credentials_pull_and_run` PASS; three `Trying to pull 127.0.0.1:5077/tpa-registry-test/busybox:1.37...` lines in the service log), so the next step after the first addendum's "do not change the provider" instruction is not needed: the drop-in did what it was expected to do. The failure is in `inspectImage`, which the test calls against a closed local port.

What Podman answered is not in the log: the test printed only the verdict. Source (read, not measured): at v4.9.3 `register_distribution.go` registers `GET /distribution/{name}/json` as `compat.UnsupportedHandler` ([register_distribution.go](https://raw.githubusercontent.com/containers/podman/v4.9.3/pkg/api/server/register_distribution.go)), and that handler answers HTTP 404 with the message `Path <path> is not supported` ([unsupported.go](https://raw.githubusercontent.com/containers/podman/v4.9.3/pkg/api/handlers/compat/unsupported.go)). `registryAnswered` ([loopback.go](../../internal/exec/container/loopback.go)) counts a 404 as the registry answering (`cerrdefs.IsNotFound`), so on Podman 4.9.3 the data source would report `registry_reachable = true` for any registry, reachable or not. The 0.00 s duration fits an answer from the service itself that never dialled the port. This corrects inventory item 12 ("whether v4.9.3 has it ... not established"): it is registered, and unsupported.

The test now prints the engine's raw distribution answer when this assertion fails (`registry_test.go`), so the next run turns the source reading into a measurement. The sub-test before it, `registry_that_wants_a_password_counts_as_reachable`, passes on Podman, but by the same 404, so it proves nothing about Podman until the provider change below.

Classification: **provider assumes Docker** (a 404 from this call means "registry answered") and Podman behaviour that needs deciding (what `registry_reachable` should say when the engine does not implement the call). It is not a test-assumes-Docker failure: the test asserts what the data source promises.

### The two questions run 1 could not answer

**Does a bare image name resolve under Podman in E2E? Yes, for an image built on the engine.** `TestAccEndToEndBuildRunReadBack` passes in both legs. The test builds `tfpa-acc-e2e:pass1` with the docker CLI and passes that bare name as `target.container.image` ([acceptance_e2e_test.go:60, 98](../../internal/provider/acceptance_e2e_test.go)); the provider's `ImageInspect` found it and ran the playbook in it. The service logs of both legs list four distinct pulls (`docker.io/library/busybox:1.37`, `docker.io/library/python@sha256:...`, `docker.io/library/registry:2.8.3`, and the three `127.0.0.1:5077/...` attempts) and no pull of `tfpa-acc-e2e`, so no pull was attempted for it. Not measured: whether an image named `localhost/...` is found by its bare name, and `short-name-mode = "enforcing"`.

**Do containers resolve each other by name on a user-created network in SSH? Yes, rootful and rootless.** `TestAccSSHTargetsE2E` passes in both legs. The test creates a network with `docker network create`, starts two sshd containers named `tfpa-acc-ssh-node1-<suffix>` and `...node2...` on it, and writes each `ansible_host` as that container name ([acceptance_ssh_e2e_test.go:94-98, 120-128](../../internal/provider/acceptance_ssh_e2e_test.go)); the worker, a separate container on the same network, connected by those names, the playbook changed both hosts (asserted: `changed_hosts` contains `node1`, `stats.node1.changed = 1`) and the marker files exist inside the containers. The job's `podman info` shows `networkBackend: netavark` with `aardvark-dns` and `pasta` installed (Podman 4.9.3, both legs). The cleanup proof passed (no container, worker, network or image left). Not measured: which component resolved the names (aardvark-dns is the likely one, not isolated here), and anything on Podman 5.x.

### Comparison with the predictions

| Step | Rootful predicted | Rootful actual | Rootless predicted | Rootless actual |
|---|---|---|---|---|
| EEBuild | pass (medium) | pass | pass (medium) | pass |
| Drift | pass (medium) | pass | **fail** (medium-high) | pass, after the ownership-trap fix |
| E2E | uncertain, leaning fail | pass | uncertain, leaning fail | pass |
| SSH | uncertain | pass | uncertain | pass |
| Registry | uncertain, leaning fail | fail, one sub-test, a different cause than predicted (unsupported `/distribution`, not the insecure default or wording) | uncertain, leaning fail | same |

What the inventory got wrong this time: item 12 (the route is registered and unsupported at 4.9.3); item 11's wording worry is settled for the cases the test reached: Podman's body for a pull without credentials and for a wrong password is `{"message":"unauthorized: authentication required"}` (registry_test.go lines 273 and 297 in both legs), which contains `registryAnswerText`'s "unauthorized"; for a refused connection it is `{"message":"connection refused"}` (run 1). Item 13 is settled: the `registries.conf.d` drop-in is honoured by the compat push and pull.

### Classification

| Failure | Class | Inventory item |
|---|---|---|
| Registry sub-test: unreachable port reported reachable | provider assumes Docker, plus Podman behaviour that needs deciding | 12 (corrected), 28 (new) |

New inventory item:

| # | Where | Assumes | Podman rootful / rootless | How known |
|---|---|---|---|---|
| 28 | [loopback.go](../../internal/exec/container/loopback.go) `registryAnswered`, `inspectImage` | A 404 from `DistributionInspect` is the registry's own answer ("manifest unknown") | Podman 4.9.3 answers 404 `Path ... is not supported` for every call, so `registry_reachable` is `true` whatever the registry | Source read (v4.9.3), consistent with the failing sub-test in both legs; raw answer not yet printed (the test now prints it) |

### What was fixed in this lane

Nothing in the workflow or in a test's assumptions: every workflow and test-assumes-Docker failure from addendum 1 is gone in run 2. The only change is the diagnostic above (the failing sub-test prints Podman's raw answer); it adds no skip and changes no assertion.

### Provider-assumes-Docker: proposed changes, not made in this lane

| Change | Files | Gate step that proves it |
|---|---|---|
| When the engine's distribution call is not implemented (404 whose message says `is not supported`), do not count it as the registry answering: `registryAnswered` returns false for it, `ImageStatus` gains a state for "could not be determined", and `ansible_controller_runtime` shows `registry_reachable` as null with a `reason` saying the engine cannot check. Needs a decision, see the work list | `internal/exec/container/loopback.go`, `internal/provider/controller_runtime_data_source.go` (attribute and description), `loopback_test.go`, `registry_test.go` (the two reachability sub-tests assert the undetermined state when the engine says so; Docker unchanged) | Registry step, both podman legs, and the acceptance job (Docker must stay green) |
| The engine-aware hint (Lane B of this change) | made, see the CHANGELOG | unit tests in `loopback_test.go`; the Registry step's pull path |

### Work list, re-ranked on failures that are the gates' own

Seven of eight gates pass in both modes, so the earlier items that waited for a gate to reach its code are settled. Ranked by what a measured failure or a measured gap still depends on.

| # | Change | Gate step that proves it | Mode | Why here |
|---|---|---|---|---|
| 1 | Registry: decide and implement what `registry_reachable` means when the engine does not support distribution inspect (item 28; proposal above) | Registry | both | The only failing gate step, in both modes; it is the gate's own failure and a user-visible false positive (`true` for an unreachable registry) |
| 2 | Read the next run's raw distribution answer (printed by the changed test) before item 1 is written, to turn the source reading into a measurement | Registry | both | Cheap, and keeps item 1 from resting on source alone |
| 3 | Tests pick the container CLI (`ANSIBLE_TEST_CONTAINER_CLI`) so a host with only `podman` can run the gates | Runner, E2E, EEBuild, SSH, Drift | both | No gate fails for want of it in CI, where a docker CLI exists; needed only for local Podman |
| 4 | `localhost/` image-miss handling (item 27): the Podman hint now says what was measured; a dedicated message when the image is simply not on the engine is not needed to make any gate pass | SSH negative case | both | Lower than it was: the load fix removed the trigger in CI |
| 5 | Sweep against any Docker-compatible socket, check the inspect JSON on Podman | `Invoke-Build ScriptTest` plus a sweep after a gate run | both | Untested only |
| 6 | Document Podman socket paths and the `DOCKER_HOST`/`engine_host` setup; document that a plain-HTTP registry must be listed in `registries.conf` (measured: Podman 4.9.3 does not treat `127.0.0.1` as insecure) | docs drift check | both | Both facts are measured now |
| 7 | Decide whether the inventory `docker` connection type needs a Podman sibling | none yet | both | Product decision |
| 8 | Gates on `podman machine`; Podman 5.x; RHEL and SELinux (items R1-R5) | all eight | VM, both | Not measured at all; CI on Linux is the test bed |

First work item: **1, with 2 as its first half.** It is the only gate step still failing and the failure is the gate's own; every other step passed on both Podman modes and on Docker.

### Not tested, additions

- The raw answer of Podman's distribution call (item 28 rests on source until the next run prints it).
- A `localhost/...` image found by bare name; `short-name-mode = "enforcing"`.
- Which component resolves container names on a Podman user-created network.
- Podman other than 4.9.3.

## Addendum 3: `registry_reachable` on Podman (item 28, from run 47880188263)

Written 2026-12-07 after reading Podman's source and changing the provider. Nothing here was run on Podman; the Podman statements below are source readings until the next CI run prints the raw answer. Docker Desktop 4.78.0 (Docker Engine 29.5.3) was run locally.

### Facts from Podman's source

Every URL below was fetched at the tag named; "unsupported" means the route is `compat.UnsupportedHandler`.

| Claim | Tag(s) checked | File |
|---|---|---|
| `GET /distribution/{name}/json` is registered as `compat.UnsupportedHandler` | v4.0.0, v4.9.3, v4.9.5, v5.0.0, v5.3.0, v5.6.0, v5.7.0, v5.8.0, v5.8.11, v6.0.0, v6.1.0, v6.1.4 | `pkg/api/server/register_distribution.go` ([v4.9.3](https://raw.githubusercontent.com/containers/podman/v4.9.3/pkg/api/server/register_distribution.go)) |
| The handler answers HTTP 404 with the JSON body `{"message":"Path <request path> is not supported"}` | v4.9.3 (read; the same handler is registered in every tag above) | `pkg/api/handlers/compat/unsupported.go` ([v4.9.3](https://raw.githubusercontent.com/containers/podman/v4.9.3/pkg/api/handlers/compat/unsupported.go)) |
| The route is implemented (`s.APIHandler(compat.DistributionInspect)`, `{name:.*}`) | v6.2.0-rc1, v6.2.0, v6.2.1 (not in v6.1.4 or v5.8.11) | `pkg/api/server/register_distribution.go`, `pkg/api/handlers/compat/distribution.go` ([v6.2.1](https://raw.githubusercontent.com/containers/podman/v6.2.1/pkg/api/handlers/compat/distribution.go)) |
| The implementing commit is "api: implement compat distribution inspect endpoint" (Fixes #17726), 2026-03-25 | commit 3611b67505 | `gh api repos/containers/podman/commits/3611b67505` |

So no release before v6.2.0 implements it. The first tag that contains the implementation among those fetched is v6.2.0-rc1 (v6.1.4, the release before it, does not). The implementation resolves short names, opens the registry's image source and reads the manifest, and answers with `utils.HTTPStatusFromRegistryError` of the registry's error. What status a refused connection gets in v6.2 was not read or measured; that is inferred below.

The CI runner's Podman is 4.9.3 (rootful and rootless; `podman --version` in the job, recorded in addendum 2), so the route is unsupported there.

### Another way to ask a Podman engine, from source

At v4.9.3 the compat and libpod routes that contact a registry are (`pkg/api/server/register_images.go`):

- pull: `POST /images/create?fromImage=` and `POST /libpod/images/pull`. Pulling is what must not happen.
- push: `POST /images/{name}/push` and `POST /libpod/images/{name}/push`. Needs a local image and writes.
- search: `GET /images/search` and `GET /libpod/images/search` (`pkg/api/handlers/compat/images_search.go`): takes a search term, calls `ImageEngine.Search`, and answers 404 (compat) or an empty list for no results. It searches a registry for names; it does not say whether a given reference's manifest exists, and registries differ in whether they offer search at all. Its answer for a registry that has no search and for a refused connection was not read to the end and was not measured.
- `GET /libpod/images/{name}/exists`: local storage only.

None of these answers "does this registry answer for this image without pulling it", and the pull API has no dry-run option (`libpod/images_pull.go` options: `quiet`, `compatMode`, `allTags`, `arch`, `os`, `variant`, `tlsVerify`, `pullPolicy`). **No supported way exists on Podman before v6.2.0.** From v6.2.0 the same compat route the provider already calls is implemented, so the provider needs no Podman-specific call.

### What changed in the provider

- The engine's "not supported" answer is told apart by what it returns: HTTP 404 and a message of the form `Path <something>/distribution/<something> is not supported` (`isUnsupportedAnswer`). A registry's own 404 uses the registry's wording ("manifest unknown"), which does not match.
- The text alone is not trusted: the engine identification from the version call (`classifyEngine`, the `Podman Engine` component) is then asked. Podman gives *unknown*. An engine that identifies as something other than Podman keeps the old reading (404 means a registry answered). If the version call fails, the answer is also *unknown*, because it is not known to be a registry's.
- *Unknown* is `ImageStatus.RegistryUnsupported`; `ansible_controller_runtime` leaves `registry_reachable` null and `reason` says "Podman does not support the registry check for <image>, so whether the registry is reachable is unknown", with the engine's message appended. `image_present` is not affected.
- The loopback hint on a refused pull does not depend on the check: the pull path never calls it (`container.go` `engineHint` after a failed pull), and a unit test asserts the Podman hint on a refused pull with the distribution call unsupported.

### What each engine returns for `registry_reachable`

| Engine | Distribution call | `registry_reachable` | How known |
|---|---|---|---|
| Docker Desktop 29.5.3 | answers | true / false as before | measured here (Registry gate, raw answers logged: HTTP 500 `no basic auth credentials` for the password-protected registry, HTTP 500 `connection refused` for the closed port) |
| Podman 4.9.3, rootful and rootless | 404 `Path ... is not supported` | null, `reason` says the engine does not support the check | source; unit tests with a fake engine; **not yet measured on Podman** |
| Podman 6.2.0 and later | implemented | as for Docker, if the status codes behave like Docker's | source of the route only; the statuses it returns for a refused connection or for a password were not read and not measured |
| Podman at any version, version call fails | 404 `not supported` | null | unit test |
| Any other engine | whatever it answers | as before | unchanged |

### Measured and still inferred

Measured: on Docker Desktop, both Registry subtests and the Exec gate pass with the new code (`temp\registry.log`, `temp\exec.log`, not committed); the raw distribution request is logged by the gate (status and body) for both references.

Inferred until the next run: that Podman 4.9.3 answers 404 with that body to the raw request (the Registry gate now logs `raw distribution request for <ref>: HTTP status N, body "..."` on every engine, so the run settles it); that the two subtests take the *unknown* branch on Podman (they choose the branch from that raw answer plus the engine identification, and assert the other branch's behaviour on Docker, so a Podman answer that differs from the source reading fails the step with the answer in the log, instead of passing); the Podman 6.2 behaviour above.

### Work list, updated

| # | Change | Status |
|---|---|---|
| 1 | `registry_reachable` on an engine that cannot check | **done, pending the next Podman run to confirm the raw answer** |
| 2 | Read the raw distribution answer on Podman | the Registry gate now logs it; read it in the next run (`registry.log`, lines `raw distribution request`) |
| 3 | Tests pick the container CLI (`ANSIBLE_TEST_CONTAINER_CLI`) | unchanged |
| 4 | `localhost/` image-miss handling (item 27) | unchanged, low |
| 5 | Sweep against a Docker-compatible socket, check inspect JSON on Podman | unchanged |
| 6 | Document Podman socket paths, `DOCKER_HOST`/`engine_host`, plain-HTTP registries in `registries.conf` | unchanged; add that `registry_reachable` is null on Podman before 6.2.0 |
| 7 | Inventory `docker` connection type, Podman sibling | unchanged, product decision |
| 8 | `podman machine`, Podman 5.x/6.x, RHEL and SELinux | unchanged; add a run on Podman 6.2 to measure what the implemented route returns |
