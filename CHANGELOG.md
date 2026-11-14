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
