[Up: README](../README.md)

# examples

One line per folder. Start with `quickstart`; the others are the snippets tfplugindocs embeds in the generated pages under `docs/`.

- [`quickstart/`](quickstart/README.md): a complete configuration. Builds an EE image, starts an SSH target container and runs one playbook against it.
- [`provider/`](provider/provider.tf): the provider block and the `required_providers` entry.
- [`resources/`](resources/): one folder per resource (`ansible_host`, `ansible_group`, `ansible_group_membership`, `ansible_inventory`, `ansible_content`, `ansible_execution_environment`), with import examples where the resource imports.
- [`data-sources/`](data-sources/): one folder per data source (`ansible_inventory`, `ansible_requirements`, `ansible_run`, `ansible_controller_runtime`).
- [`ephemeral-resources/`](ephemeral-resources/): one folder per ephemeral resource (`ansible_vault`, `ansible_vault_string`, `ansible_ssh_identity`).
- [`actions/`](actions/ansible_playbook_run/action.tf): the `ansible_playbook_run` action.

## Not supported yet

Ad-hoc commands, the `receptor` execution target (a validation error), AWX or Automation Controller, and Docker Compose and Swarm targets. Playbook runs use the `container` or `local` target.
