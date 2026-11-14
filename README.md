# terraform-provider-ansible

A Terraform provider that runs Ansible the way AWX does: through [`ansible-runner`](https://ansible.readthedocs.io/projects/runner/) inside an **execution environment** (EE) container. Playbook runs are Terraform **actions**. Inventory, content and EE definitions are resources and data sources. Secrets come in through ephemeral resources.

Registry address: `JerryBalmer1/ansible`. Status: **pre-release (0.1.0, build pass 1)**. The provider skeleton, tooling and design experiments are in place; the types below are being built.

## What it does

- **Runs playbooks as actions.** `ansible_playbook_run` builds runner's private data dir in memory, streams it to `ansible-runner worker` on an execution target, and streams job events back as Terraform progress messages. A failed run becomes a diagnostic. Trigger it from `lifecycle { action_trigger { ... } }` (including `before_destroy`/`after_destroy`) or with `terraform apply -invoke=action.ansible_playbook_run.<name>`.
- **Reads results on the next plan.** Actions cannot write state, so `data "ansible_run"` reads the run's artifacts and lineage: status, rc, per-host stats, changed and failed hosts.
- **Models inventory** as `ansible_host`, `ansible_group`, `ansible_group_membership` and `ansible_inventory`. The type names stay compatible with the `cloud.terraform` inventory plugin.
- **Pins content and environments.** `ansible_content` covers local, git, Galaxy and tarball sources. `data "ansible_requirements"` covers collections, roles, Python, system and PowerShell requirements. `ansible_execution_environment` renders an ansible-builder v3 build context that the Docker provider builds.
- **Keeps secrets out of state.** `ansible_vault`, `ansible_vault_string` and `ansible_ssh_identity` are ephemeral resources. Inside the run, secrets go to `env/passwords`, a vault password file or `env/ssh_key`, never to `env/envvars`.

The design and its sources are in [docs/research/00-synthesis.md](docs/research/00-synthesis.md).

## Requirements

| | Version |
|---|---|
| Terraform | **>= 1.16.0** (1.16 adds destroy-time action triggers, `on_failure`, and actions ordered by resource dependencies). CI tests 1.16.x and the latest release. |
| Container engine | Docker Engine API (Docker Desktop, Docker in WSL2, or a remote `DOCKER_HOST`) for the default `container` execution target |
| EE image | an image with `ansible-runner` 2.4.x (UBI/RHEL-family base when built with ansible-builder) |
| Go (to build) | 1.25.x |

No Ansible or Python is needed on the machine that runs Terraform.

```terraform
terraform {
  required_version = ">= 1.16.0"
  required_providers {
    ansible = {
      source = "JerryBalmer1/ansible"
    }
  }
}

provider "ansible" {}
```

## Windows controllers

ansible-runner and ansible-core do not run on Windows: they need `fcntl`, `termios`, `pwd` and fork. This provider never imports them. It speaks runner's `transmit` → `worker` → `process` stream protocol in Go and always runs `ansible-runner worker` inside the EE. So on Windows:

- The provider binary runs natively. Everything that does not execute Ansible also runs in-process on Windows: inventory rendering, requirements normalisation, EE build-context rendering, hashing and fetching content.
- The default execution target is **`container`**, a one-shot worker container started through the Docker Engine API (Docker Desktop or the WSL2 engine).
- **`receptor`** works unchanged, because the work runs on remote POSIX nodes.
- **`local`** (runner as a host subprocess) is **rejected at plan time on Windows** with a clear diagnostic. It is never silently remapped. On Linux and macOS, `local` runs `ansible-runner worker` from the host's Python environment.
- Managed **targets** can be Windows hosts: `psrp` (recommended), `ssh` or `winrm` connections from the EE.

## OpenTofu

The provider binary loads in OpenTofu, but only part of it works there. Measured with OpenTofu 1.12.11 and 1.13.8 in [experiment 03](docs/experiments/03-opentofu-schema.md):

| Feature | OpenTofu |
|---|---|
| Resources, data sources, ephemeral resources, write-only arguments, import by identity | Work on OpenTofu >= 1.12 |
| Actions (`action` blocks, `action_trigger`, `-invoke`), which is every playbook run | **Not supported on any OpenTofu release.** Any `action` block or `action_trigger` makes the whole configuration fail at `tofu init` with `Blocks of type "action" are not expected here.` (opentofu/opentofu#3309, pending decision) |
| List resources (`terraform query`) | **Not supported on any OpenTofu release.** `tofu query` does not exist, and `.tfquery.hcl` files are ignored (opentofu/opentofu#3787) |

If a module must work with both tools, keep it free of `action` blocks. Put the actions in a Terraform-only root module.

## Migrating from `ansible/ansible` v1.5.0

This provider replaces the official `ansible/ansible` provider; you do not run both side by side. Both use the type names `ansible_host`, `ansible_group`, `ansible_inventory`, `ansible_playbook_run` and `ansible_vault`, and both want the local name `ansible`. To swap:

1. Change the source in `required_providers`:

   ```terraform
   ansible = {
     source = "JerryBalmer1/ansible" # was "ansible/ansible"
   }
   ```

2. Point existing state at the new provider, then reinstall:

   ```shell
   terraform state replace-provider registry.terraform.io/ansible/ansible registry.terraform.io/jerrybalmer1/ansible
   terraform init -upgrade
   terraform plan
   ```

3. Review the plan before applying it:
   - `ansible_host` and `ansible_group` keep their names and top-level shape (`name`, `groups`, `variables`, `children`). Hosts carry no secrets. Move any connection or become password you set in a host's `variables` to `host_secrets` on the `ansible_playbook_run` action, which is write-only: `host_secrets = { web01 = { ansible_password = ephemeral.ansible_vault_string.pw.plaintext } }`. For one key or password shared by every host, use the action's `ssh_private_key`, `connection_password` or `become_password`. Check whether the plan wants to replace these resources. If it does, `terraform state rm` them and import them by identity instead of letting the plan replace them.
   - The legacy `ansible_playbook` **resource** has no counterpart. Replace it with an `ansible_playbook_run` action triggered from a `terraform_data` whose `input` hashes the playbook, roles and variables. Read results with `data "ansible_run"`. Remove the old resource from state with `terraform state rm`.
   - The legacy `ansible_vault` **resource** has no counterpart. Use the `ansible_vault` ephemeral resource, which never writes the plaintext to state.
   - The upstream `ansible_playbook_run` action shells out to a host `ansible-playbook`. This one runs in an EE, so give it an execution target (by default a container image pinned by digest).

The exact attribute mapping is in the generated docs under [docs/](docs/index.md) as each type lands.

## Development

```shell
make build      # go build
make lint       # go vet, golangci-lint v2 (pinned), gofmt check
make test       # unit tests (needs terraform >= 1.16 on PATH)
make docs       # tfplugindocs generate + validate, then the agent skill from docs/
make testacc    # acceptance tests (TF_ACC=1; Docker and an EE image)
```

On Windows without make, `Invoke-Build` runs the same tasks (`Build`, `Lint`, `Test`, `Docs`, `TestAcc`; see [.build.ps1](.build.ps1)). Contributor and agent rules are in [CLAUDE.md](CLAUDE.md). Measured facts about Terraform and OpenTofu behaviour are in [docs/experiments](docs/experiments/README.md).

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
