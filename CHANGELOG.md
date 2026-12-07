# Changelog

Maintained by hand. GoReleaser does not generate release notes (`changelog.disable: true`).

## Unreleased

- Build: `Invoke-Build Mutation` takes `-Changed` and `-Base <ref>`. With `-Changed`, gremlins mutates only the non-test Go files of each `-Package` that changed since `-Base` (added, modified or renamed; committed, uncommitted or untracked; default base `HEAD~1` on `main`, else the merge base with `origin/main`), by passing every other file of the package as `--exclude-files`; gremlins v0.7.0's `--diff` works on changed lines and treats an empty diff as everything, so it was not used. A package with no changed file is reported and passes without running the baseline or gremlins; the efficacy gate applies to the restricted run unchanged. Without the switch nothing changes. This makes `./internal/provider`, which cannot finish a whole-package run inside gremlins' 20-minute limit, measurable file by file. The file selection is `tools/mutation/Mutation.ps1` with Pester tests (`Invoke-Build ScriptTest`).
- `ansible_controller_runtime`: `registry_reachable` is now null (unknown) when the engine does not support the check, and `reason` says so. Podman's Docker-compatible API answers HTTP 404 `Path ... is not supported` to the distribution inspect call in every release before v6.2.0 (from Podman's source; experiment 06 addendum 3), and the provider counted any 404 as the registry answering, so on Podman `registry_reachable` was `true` for any registry, reachable or not. The not-supported answer is recognised by its status and message and confirmed against the engine identification (the `Podman Engine` version component); a registry's own 404 on Docker, or on a Podman that implements the call, still counts as reachable. `image_present` and the loopback pull hint are unaffected. Not a breaking change: `registry_reachable` and `image` are new in this unreleased version (0.1.1 has neither), so no released version returned the wrong value; within it, the attribute was already documented as null in some cases, and it now has one more. Anything that branched on `registry_reachable == true` meaning the registry is up should treat null as unknown. The Registry gate asserts each engine's own answer, logs the raw status and body of the distribution request, and asserts the Podman hint on a refused pull.
- Container target: the pull hint now depends on what the engine reports about itself (its version call), not on the error text alone. Docker Desktop (platform name starting with "Docker Desktop") gets the hint as before. Podman (a version component named "Podman Engine") gets a hint with no Docker Desktop wording that says only what experiment 06 measured on Podman 4.9.3: it connected from the machine it runs on, and an image name like `localhost/x:1` that is not on the engine was looked up as a registry named `localhost` on port 443. Any other engine gets one neutral paragraph. If the engine cannot be asked, the pull error is returned as it was, with no hint and no second error. The engine is asked only after a refused or timed-out pull of a loopback registry. The `ansible_controller_runtime` `image` description says the same.
- Build: the Podman CI jobs' first run (47877620239) found three setup or test-flag problems and they are fixed: `podman load` keeps the name `docker.io/library/tfansible-test-ee:dev`, so the job tags it `localhost/...`; the EEBuild and E2E tests pass `--progress=plain` to `docker build` only when `DOCKER_BUILDKIT` is not `0`; the drift test's ownership trap runs `chown` only when `/work` appears owned by the invoking uid (rootless Podman broke it). `TestDockerRegistryAuth` reads an optional `ANSIBLE_EXEC_REGISTRY_TEST_PORT`; the Podman jobs set it and declare that port insecure in a `registries.conf.d` drop-in, because Podman does not treat `127.0.0.1` as insecure. Results and classification: `docs/experiments/06-podman-compatibility.md` addendum.
- Build: the two `podman` CI jobs (rootful and rootless) now run all eight opt-in gates (Exec, Runner, EEBuild, E2E, Content, Drift, SSH, Registry) against Podman's socket, each as its own step with its own log and a `tools/ci/no-skips.sh` check, still `continue-on-error`. They wait for the `ee` job, load its image with `podman load` and set `DOCKER_BUILDKIT=0` for the docker CLI's builds. Measurement only; predictions and the Docker-assumption inventory are in `docs/experiments/06-podman-compatibility.md`.
- Build: CI's acceptance job now fails when the `TestAcc` step (end-to-end and SSH) skips a test, as the opt-in gates step already did; before, a skipped E2E or SSH test passed CI. Both steps call `tools/ci/no-skips.sh`, which matches only real `--- SKIP:` result lines (optional whitespace, then `--- SKIP:` at the start of the line) and fails on a log it cannot read.
- Build: `Invoke-Build Gated` takes an optional `-LogPath <file>`. The go test output of every selected gate is also written there (the file is replaced at the start of the task; each gate follows a `== gate <Name> (...)` header line), so the `--- PASS`, `--- FAIL` and `--- SKIP` lines survive the run. Without it nothing is written, and the verdict is unchanged. The per-gate logic moved to `tools/gated/Gated.ps1` with Pester tests (`Invoke-Build ScriptTest` now runs them next to the sweep tests); stderr lines now print as plain text on the console instead of PowerShell error records.
- Build: `Invoke-Build Gated` no longer reports success when a gate fails or skips. It collected failed gates in an array inside `Use-Terraform`'s child scope, so the outer value stayed empty and the final check never fired; it uses a list now, as `Mutation` does. No other task has the pattern.
- Container target: when pulling the execution environment image fails with a refused or timed-out connection and the image's registry host is `localhost`, in `127.0.0.0/8` or `::1`, the error now ends with a hint that explains that the engine connects from its own network (a VM on Docker Desktop), names the known cause (an engine-chosen published port differs between Windows and the VM; experiment 05) and prints the fix as a command to run yourself (publish the registry on a fixed host port; the `host.docker.internal` plus `insecure-registries` alternative was measured and cannot work for an engine-chosen port, experiment 05). Every other pull error is unchanged. `ansible_controller_runtime` gains an optional `image` argument with computed `image_present` and `registry_reachable` (asked through the engine's own distribution inspect call; 401, 403 and 404 count as reachable); for a loopback registry the engine cannot reach, `reason` carries the same hint. The action's diagnostic keeps the hint's paragraphs apart and shows it once.
- Tests: new gated `TestDockerRegistryAuth` (`ANSIBLE_EXEC_REGISTRY_TEST=1`, `Invoke-Build Gated -Gate Registry`) pulls from a throwaway password-protected `registry:2.8.3` through the container target's `registry_auth` (right, missing and wrong credentials; image-present run). It publishes the registry on a fixed host port, because on Docker Desktop an engine-chosen port differs between Windows and the engine's VM (`docs/experiments/05-docker-desktop-published-ports.md`). It is in the default `-Gate` list and runs in the `acceptance` job; it passed three times on Docker Desktop 4.78.0 (WSL2).
- Docs: experiment 04 (`docs/experiments/04-podman-socket.md`) records the container target's real-engine Exec gate tests and the Runner gate tests passing against Podman 4.9.3's Docker-compatible socket, rootful and rootless, on a GitHub-hosted ubuntu-24.04 runner (CI run 47585833391). The Registry overview and the `engine_host` description now say so with that scope. Not tested: other Podman versions, SELinux enforcing, `registry_auth`, the acceptance and end-to-end tests, and Podman on Windows or macOS.
- `ansible_playbook_run`: new optional `target.container.registry_auth` (`server_address`, `username`, write-only `password`) lets the container target pull an execution environment image from a registry that needs credentials. It is sent only as the registry auth of the image pull, and only when set; without it the pull stays anonymous. Reading `~/.docker/config.json` or credential helpers is not supported.

## 0.1.1 - 2026-12-04

- Docs: the provider description is two sentences and says the provider is independent of `ansible/ansible`. The compatibility notes and the not-supported-yet list moved from that description into their own sections of the Registry overview (`templates/index.md.tmpl`).

## 0.1.0 - 2026-12-04

First build pass.

- Provider skeleton on terraform-plugin-framework v1.19.0, protocol 6, no mux. Requires Terraform 1.16.0 or later.
- Tooling: GNUmakefile and `.build.ps1` (build, lint, test, testacc, docs), golangci-lint v2, CI on Terraform 1.16.x and latest, GoReleaser release workflow, tfplugindocs templates.
- `tools/genskill` renders the agent skill `.claude/skills/ansible-provider/SKILL.md` from the generated docs; `make docs` runs it.
- Experiments 01 (provider response size), 02 (WriteOnly on action attributes) and 03 (OpenTofu and a schema with actions) under `docs/experiments/`.
- Resources `ansible_host`, `ansible_group`, `ansible_group_membership`, `ansible_inventory`, `ansible_content`, `ansible_execution_environment`; data sources `ansible_inventory`, `ansible_requirements`, `ansible_run`, `ansible_controller_runtime`; ephemeral resources `ansible_vault`, `ansible_vault_string`, `ansible_ssh_identity`; action `ansible_playbook_run`. Report: `docs/research/06-build-pass-1-report.md`.
- The provider is served through a wrapper that drops the framework's `WriteOnly Attribute Not Allowed` diagnostic for actions (hashicorp/terraform-plugin-framework#1334). `TestFrameworkStillRejectsWriteOnlyActionAttributes` fails once the framework is fixed, which is the signal to remove it.
- `ansible_host` has no secret attributes. To migrate from a host's `password_wo` (or a password in its `variables`), move it to `host_secrets` on `ansible_playbook_run`: `host_secrets = { web01 = { ansible_password = ... } }`.
- `ansible_playbook_run.run_id` is required, so every run is addressable by `data "ansible_run"`. Use a value kept in state (for example `random_id`), not `timestamp()`.
- No private key is checked in. The runner golden for env/ssh_key was replaced by `TestDockerWorkerSSHKey`, which generates its key at test time.

Breaking:

- `ansible_host` has no secret attributes (`password_wo`, `private_key_wo`, `become_password_wo` and their `_version` arguments are gone); a password in `variables` is no longer a supported place for a secret. A config that sets them fails at plan. See "Migration notes".
- `ansible_playbook_run.run_id` is required. A config without it fails at plan. See "Migration notes".

Second build pass.

- Renamed the run "ledger" to "lineage" throughout: `internal/lineage`, `lineage.json`, the `ansible_runner_lineage` plugin, `include_lineage_plugin`, and `data "ansible_run"` outputs `lineage`, `lineage_source` (and `ansible_controller_runtime.lineage_plugin`).
- `exec.Target` gained `Cancel(ctx, rootRunID)`, `RunOpts.Labels` and the lineage vocabulary (`exec.Lineage`, `tfansible.*` labels, `tfansible_*` extra variables). Placeholder registrations for ad-hoc and receptor, a `tfansible.harness` collection skeleton embedded by `collections/`, and a receptor contract.
- `.build.ps1`: gofmt checks only tracked and untracked-but-not-ignored `.go` files, so `.claude/worktrees/` is skipped; Lint runs `terraform fmt -check` over `examples/` and `stacks/`; new `Validate` task.
- Fixed the alignment in the `ansible_execution_environment` example.

Breaking:

- The runner plugin is now `ansible_runner_lineage` (package `ansible-runner-lineage`, entry point `terraform_lineage`). EEs built with the old `ansible_runner_ledger` plugin no longer write a record the provider reads; rebuild them.
- `ansible_execution_environment.include_ledger_plugin` is now `include_lineage_plugin`; `data "ansible_run"` outputs `ledger`, `ledger_source` are now `lineage`, `lineage_source`; `ansible_controller_runtime.ledger_plugin` is now `lineage_plugin`. Run records are `lineage.json`, not `ledger.json`.

Stacks and SDK.

- `stacks/local`: an end-to-end stack on one Docker host. Pinned Galaxy content through `data "ansible_requirements"`, an EE built from `ansible_execution_environment` with `docker_image`, `for_each` SSH target containers, inventory, and `action "ansible_playbook_run"`. Uses the JerryBalmer1/docker provider through dev overrides.
- `Cancel` for the container target (stop and force-remove every worker container labelled `tfansible.root_run_id`) and the local target (SIGTERM, then SIGKILL, to the worker process groups this provider process started). Both are idempotent.
- `lineage.Tree` walks a run and its children from their `lineage.json` records. A missing child is kept as a placeholder; cycles, duplicates and run ids that escape the artifacts root fail the walk.
- `ansible_playbook_run` labels every worker with its lineage as a root run, and cancels the target by root run id when the run times out or Terraform cancels it. A failed cancel is a warning.
- Public `sdk/` module (its own `go.mod`; imports nothing from `internal/`): `sdk/event` (versioned event envelope with per-kind payloads: plan, stage, run, play, task, spawn), `sdk/lineage` (composite run tree), `sdk/plan` (plan types and validation). JSON Schemas under `schema/` are generated from the types (`go -C sdk generate ./`); `TestSchemaDrift` fails when they disagree.
- `.build.ps1`: `Install` task (`go install` for this provider and the sibling `terraform-provider-docker`); `Validate` runs `Install` first and renders each stack's `dev.tfrc` from `dev.tfrc.tmpl`; `TestAcc -E2EImage <image>` sets `ANSIBLE_E2E_IMAGE`.

Breaking:

- `stacks/*/dev.tfrc` is gitignored and rendered from the committed `dev.tfrc.tmpl`; a hand-made `dev.tfrc` is overwritten.
- `TestPlaybookRunE2EContainer` is now `TestAccPlaybookRunE2EContainer`, so `-run TestAcc` (`make testacc`, `Invoke-Build TestAcc`) picks it up.

SDK wiring and run events.

- `go.work` (`use . ./sdk`); the root module requires `github.com/JerryBalmer1/terraform-provider-ansible/sdk` with `replace => ./sdk`.
- `internal/lineage/plugin/testee/Containerfile`: recipe for the E2E test EE image `tfansible-test-ee:dev` (ansible-core and ansible-runner pins are build ARGs). `Invoke-Build EEImage` builds it; `TestAcc` does not depend on it.
- `Invoke-Build Sdk`: `go vet`, golangci-lint, unit tests and `TestSchemaDrift` for the `sdk/` module. `Lint` and `Test` depend on it.
- `ansible_playbook_run` writes the run as `sdk/event` envelopes, one per line, to `<artifacts_dir>/<run_id>/events.jsonl`: run, play and task envelopes with per-host results (`runner_on_*`), the play recap in the run payload, and `run_id`, `parent_run_id`, `root_run_id` from the run's `tfansible.*` labels. Failure messages are bounded and secrets masked. A write error is a warning, never a failed run. Progress lines and diagnostics are unchanged.
- `data "ansible_run"` has a new `event_stream` attribute: the path of that file, or null when the run has none.
- `sdk`: a root run with no plan above it (no `parent_run_id`) may have an empty `parent_id`, and `sdk/lineage.Build` roots such a stream at that run. A stream still has exactly one root.
- `exec.Lineage` maps 1:1 onto the sdk: `LineageFromLabels`, `Lineage.Stamp` (envelope run lineage) and `Lineage.RunPayload` (depth, max_depth, budget). The label constants stay internal.
- `lineage.RunStatus` maps runner statuses onto `event.Status` (`successful` to `ok`, `canceled` to `cancelled`, `error` to `failed`, `starting` to `running`, unknown to `pending`); `lineage.RunPayload` maps a `lineage.Record` onto `event.RunPayload`. `lineage.ReadTree` and `RunTree.Node` convert the on-disk run tree to `sdk/lineage.Node` (run > spawn > run; a missing child is a pending run).
- Lineage plugin 0.2.0: records spawns from `tfansible_spawn` task results in `lineage.json` (`spawns` with the spawning task, depth, max_depth and budget; `children`), and writes the run's own `parent_run_id`, `root_run_id`, `depth`, `max_depth` and `budget` from the `tfansible_*` extra variables. Additive, so `lineage_version` stays 1.
- The plugin embed no longer ships `testee/`.

Breaking:

- The lineage plugin (`ansible-runner-lineage`) is licensed Apache-2.0, was MPL-2.0.
- With `go.work` at the root, the experiment modules under `docs/experiments/*/provider` build only with `GOWORK=off`.

Harness and live spawns.

- `make sdk`: the same `go vet`, golangci-lint, unit tests and `TestSchemaDrift` for the `sdk/` module as `Invoke-Build Sdk`; `make lint` and `make test` depend on it. CI runs the sdk `go vet`, tests and schema drift check on both Terraform legs and the sdk golangci-lint on the latest leg.
- `make eeimage` (`EE_IMAGE_TAG`, default `tfansible-test-ee:dev`) builds the test EE like `Invoke-Build EEImage`. Both pass the `tfansible.harness` collection as the BuildKit named context `harness` (`--build-context harness=collections/ansible_collections/tfansible/harness`), so they need BuildKit.
- `Invoke-Build TestAcc -Run <pattern>` and `make testacc RUN=<pattern>` pick the `go test -run` pattern (default `TestAcc`).
- The experiment `run.ps1` scripts set `GOWORK=off` for their `go build` and restore the previous value.
- `tfansible.harness.spawn` (action plugin plus its doc module): reads the run's lineage from the `tfansible_*` extra variables and refuses a spawn past `max_depth` (0 means no limit), with a budget below 1 or above the parent's, or with an unsafe `child_run_id` or one equal to the run's own. On success it returns the `tfansible_spawn` record the lineage plugin reads. Starting the child run is not defined anywhere yet, so after the checks pass the task fails as not implemented and returns no record. `cancel_tree` and `lineage_info` are not implemented. Unit tests, a smoke playbook and a sanity ignore file ship under `tests/`.
- The test EE (`internal/lineage/plugin/testee/Containerfile`) installs the `tfansible.harness` collection into `/usr/share/ansible/collections`.
- `events.jsonl` carries a live spawn envelope (kind `spawn`, under the spawning task, payload `event.SpawnPayload`) for each `tfansible_spawn` in a `runner_on_ok` result, once per child run. Its node id is `lineage.SpawnNodeID`, the same one `RunTree.Node` gives the spawn after the fact. A spawn that would not validate (budget 0, depth past `max_depth`, its own run id) is left out of the stream.

Spawned child runs.

- `tfansible.harness.spawn` (`child_run_id` and `playbook` required; `limit` and `extra_vars` optional, no `tfansible_` keys in `extra_vars`) checks the lineage rules and returns a request in `tfansible_spawn` instead of starting anything: the EE has no Docker socket. A rejection fails the task with `rejected: <reason>` and still returns a record with status `failed`. Contract: `collections/ansible_collections/tfansible/harness/README.md`, "Contract: the `tfansible_spawn` result".
- Spawn executor: after the root run finishes, the provider starts accepted requests breadth-first, one at a time, on the same target, under `<artifacts_dir>/<root_run_id>/<child_run_id>/`. A child inherits its parent's plan: the request's playbook replaces the playbook, a non-empty limit replaces the limit, `extra_vars` are merged shallowly, and the lineage variables are set last. No child starts unless its parent succeeded. A failed child is an error diagnostic naming its `run_id` and `root_run_id`; an executor rejection is a warning.
- `ansible_playbook_run` has new `max_depth` and `budget` arguments (null means 3 and 10) and passes the run lineage to every run as `tfansible_*` extra variables.
- The budget is a running total per root run tree, shared by all descendants: each started child uses one unit. The executor re-checks depth, budget and duplicate child ids within a tree.
- Rejected spawns appear in both trees. The lineage plugin records them (`status`, `message`); the live event stream emits a failed spawn envelope; `lineage.RunTree.Node` shows a failed spawn node. A rejection by the executor after the fact amends the parent's `lineage.json` and appends a failed envelope with the same `node_id` to its `events.jsonl`. `sdk`: `SpawnPayload.Message`; failed spawns validate.
- `lineage.Tree` looks for a descendant under `<root_run_id>/<run_id>` first, then at `<run_id>`.
- `data "ansible_run"` has an optional `root_run_id`, so any node in a run tree is readable: it reads `<artifacts_dir>/<root_run_id>/<run_id>` with the same nested-then-flat lookup as `lineage.Tree`.
- Event envelope `schema_version` is 1.1.0: the spawn payload gained an optional `message`, and `budget` minimum 0, a public schema change. `Envelope.Validate` accepts 1.0.0 and 1.1.0. The plan schema stays 1.0.0.
- Tooling: `Invoke-Build Harness` and `make harness` run the collection's unit tests and smoke playbook in the test EE. `Invoke-Build Test -Run <pattern>` and `make test RUN=<pattern>` pick the `go test -run` pattern (default: all tests; root module only, not sdk).

Breaking:

- `tfansible.harness.spawn` no longer accepts `budget`; passing it fails with "Invalid options". The collection is unreleased.
- `extra_vars` or `secret_extra_vars` keys starting with `tfansible_` are rejected at validation.
- A run whose playbook calls `spawn` now starts child runs after it finishes; before, the spawn failed as not implemented.
- `Envelope.Validate` rejects a `schema_version` other than 1.0.0 and 1.1.0; before, any 1.x was accepted.

Gated tests and SSH targets.

- `Invoke-Build Gated` runs the opt-in test sets for real, each switchable with `-Gate` (`Exec`, `Runner`, `EEBuild`, `E2E`, `Content`, `Drift`, `SSH`; default: all but `SSH`): `ANSIBLE_EXEC_DOCKER_TEST` (container cancel, idle and job timeout), `ANSIBLE_RUNNER_DOCKER_TEST` (real-runner stream), `ANSIBLE_EE_BUILD` (rendered EE build with the Galaxy install check), `ANSIBLE_ACC_E2E` (`TestAccEndToEndBuildRunReadBack`), `CONTENT_NETWORK` (Galaxy fetch), `ANSIBLE_BUILDER_DRIFT` (ansible-builder drift) and `ANSIBLE_ACC_SSH`. A gate that skips fails the task.
- CI: the `acceptance` job sets the same gates. It builds the runner capture image first and fails on any skipped gated test.
- New opt-in acceptance test `TestAccSSHTargetsE2E` (`ANSIBLE_ACC_SSH=1`, needs `ANSIBLE_E2E_IMAGE`): builds an sshd target image, starts two targets on a shared network, runs a playbook over SSH from the container target, then checks per-host results, `events.jsonl` against `schema/` and that no key material reached the artifacts. It removes every container, network and image it creates and fails if any is left.
- The provider description no longer claims list resources (none are registered) and names what is not supported yet: ad-hoc commands, the `receptor` target, AWX or Automation Controller, and Docker Compose and Swarm targets. New `examples/README.md`: one line per example folder, quickstart first.

Test gaps from the grading run.

- Tests only; no provider behavior changed. `internal/exec/watchdog.go` takes an injectable clock (`newWatchdog`, `clock`, `tickInterval`), so the idle and job timeouts, the tick calculation and the stderr tail buffer are tested at their exact boundaries without sleeping.
- The container target is tested without Docker against a fake Docker Engine API served over HTTP (pull, create, start, wait, force-remove, worker labels, timeouts, context cancel, and `Cancel`). A `Cancel` that does nothing now fails an ungated test.
- The event mapper's `TaskPayload.Hosts` is asserted for every fixture (host names, per-host status and message, failed and unreachable hosts), against literal expectations and the raw `runner_on_*` events; spawn parents and bounds, task and play status, and the run recap are pinned too.
- `TestAccSSHTargetsE2E` first removes what a killed earlier run left behind, found by label: the sshd containers, the network, the target image and its worker containers.
- `.build.ps1`: new `Mutation` task (`-Package`, `-MinEfficacy`, default 70) runs gremlins v0.7.0 with 2 workers per package and the Docker test gates set, lists survivors, and fails under the efficacy floor.
- `go.work.sum` holds the checksums a build adds, so a build leaves the working tree clean.
- `.build.ps1`: the `Mutation` task's container sweep (`tools/sweep/Sweep.ps1`) removes test worker containers older than `-StaleMinutes` (default 30) before it starts, so a leak from a run that died no longer protects itself through the start snapshot. It fails the task with the reason when `docker` or its output fails, instead of reporting "no leftover test containers". New tasks `Containers` (list test worker containers with age and whether `Sweep` would remove them), `Sweep` (remove them; `-StaleMinutes 0` removes all) and `ScriptTest` (Pester tests of the sweep, no Docker; part of the default task).

## Migration notes (0.1.0)

One note per breaking entry that needs a config or workflow change. Each shows before and after.

### `ansible_host` secrets and `run_id`

Before:

```hcl
resource "ansible_host" "web01" {
  name        = "web01"
  password_wo = var.web_password
}

action "ansible_playbook_run" "site" {
  config {
    content   = ansible_content.site.path
    playbook  = "site.yml"
    inventory = ansible_inventory.lab.rendered
  }
}
```

After:

```hcl
resource "ansible_host" "web01" {
  name = "web01"
}

resource "random_id" "site_run" {
  byte_length = 4
}

action "ansible_playbook_run" "site" {
  config {
    content   = ansible_content.site.path
    playbook  = "site.yml"
    inventory = ansible_inventory.lab.rendered
    run_id    = "site-${random_id.site_run.hex}"
    host_secrets = {
      web01 = { ansible_password = ephemeral.ansible_vault_string.pw.plaintext }
    }
  }
}
```

`run_id` must be a value kept in state (`random_id`, not `timestamp()`) so `data "ansible_run"` can read the run on the next plan. `host_secrets` is a write-only argument, so the password never reaches state or the saved plan.

### Ledger to lineage renames

Step by step:

1. In every `ansible_execution_environment`, rename `include_ledger_plugin` to `include_lineage_plugin`.
2. Rebuild each EE image. An image built with the old `ansible_runner_ledger` plugin (package `ansible-runner-ledger`) writes `ledger.json`, which the provider no longer reads; the new plugin is `ansible_runner_lineage` (package `ansible-runner-lineage`, entry point `terraform_lineage`).
3. Rename reads of `data "ansible_run"` outputs: `ledger` to `lineage`, `ledger_source` to `lineage_source`.
4. Rename `ansible_controller_runtime.ledger_plugin` to `lineage_plugin`.
5. Runs recorded before the upgrade have `ledger.json` and are not readable; run again.

Before:

```hcl
resource "ansible_execution_environment" "ee" {
  include_ledger_plugin = true
}

output "where" { value = data.ansible_run.site.ledger_source }
```

After:

```hcl
resource "ansible_execution_environment" "ee" {
  include_lineage_plugin = true
}

output "where" { value = data.ansible_run.site.lineage_source }
```

### `tfansible_` keys in `extra_vars`

Keys starting with `tfansible_` are reserved for the run lineage and are rejected at validation in `extra_vars`, `secret_extra_vars` and the `spawn` action's `extra_vars`.

Before:

```hcl
extra_vars = {
  tfansible_region = "eu"
}
```

After:

```hcl
extra_vars = {
  region = "eu" # any name without the tfansible_ prefix; update the playbook to match
}
```

### Playbooks that call `spawn` now start child runs

Before this change a `tfansible.harness.spawn` task failed as not implemented. Now the provider starts each accepted request after the spawning run finishes, within `max_depth` (default 3) and `budget` (default 10) of the root run.

Before (the task failed, so nothing ran):

```yaml
- tfansible.harness.spawn:
    child_run_id: canary
    playbook: canary.yml
```

After (the child runs; bound it or remove the task if you do not want that):

```hcl
action "ansible_playbook_run" "site" {
  config {
    # ...
    max_depth = 1 # children may not spawn further
    budget    = 2 # at most 2 child runs in this tree
  }
}
```

A failed child is an error diagnostic naming its `run_id` and `root_run_id`. `spawn` itself no longer takes `budget`.

### `Envelope.Validate` accepts only 1.0.0 and 1.1.0

For consumers of the `sdk` module and `events.jsonl`. Before, any `1.x` `schema_version` validated; now only `1.0.0` and `1.1.0` do.

Before:

```go
env.SchemaVersion = "1.2.0"
err := env.Validate() // nil
```

After:

```go
env.SchemaVersion = "1.2.0"
err := env.Validate() // error: schema_version "1.2.0" is not supported (want one of 1.0.0, 1.1.0)
// Fix: emit "1.1.0" (current), or upgrade the sdk to a release that lists the new version.
```
