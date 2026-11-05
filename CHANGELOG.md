# Changelog

Maintained by hand. GoReleaser does not generate release notes (`changelog.disable: true`).

## Unreleased

First build pass.

- Provider skeleton on terraform-plugin-framework v1.19.0, protocol 6, no mux. Requires Terraform 1.16.0 or later.
- Tooling: GNUmakefile and `.build.ps1` (build, lint, test, testacc, docs), golangci-lint v2, CI on Terraform 1.16.x and latest, GoReleaser release workflow, tfplugindocs templates.
- `tools/genskill` renders the agent skill `.claude/skills/ansible-provider/SKILL.md` from the generated docs; `make docs` runs it.
- Experiments 01 (provider response size), 02 (WriteOnly on action attributes) and 03 (OpenTofu and a schema with actions) under `docs/experiments/`.
