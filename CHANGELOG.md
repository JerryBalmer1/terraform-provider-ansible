# Changelog

Maintained by hand. GoReleaser does not generate release notes (`changelog.disable: true`).

## Unreleased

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
