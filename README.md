<p align="center">
  <img src="https://capsule-render.vercel.app/api?type=waving&color=0:EE0000,100:1A1A1A&height=220&section=header&text=terraform-provider-ansible&fontSize=48&fontColor=FFFFFF&fontAlignY=38&desc=Execution%20environments%20%C2%B7%20Galaxy%20%C2%B7%20Inventory%20%C2%B7%20Playbook%20runs%2C%20over%20the%20Docker%20Engine%20API&descSize=18&descAlignY=58&animation=fadeIn" alt="terraform-provider-ansible" width="100%" />
</p>

# terraform-provider-ansible

A Terraform provider that runs Ansible the way AWX does: through [`ansible-runner`](https://ansible.readthedocs.io/projects/runner/) inside an **execution environment** (EE) container. Playbook runs are Terraform **actions**. Inventory, content and EE definitions are resources and data sources. Secrets come in through ephemeral resources and write-only arguments, so they never reach state or the plan.

Registry address: `JerryBalmer1/ansible`. Status: **0.1.0, not yet released**. Everything listed under [What it does](#what-it-does) is implemented and documented under [docs/](docs/index.md); [CHANGELOG.md](CHANGELOG.md) lists what changed.

## What it does

- **Runs playbooks as actions.** `ansible_playbook_run` builds runner's private data dir in memory, streams it to `ansible-runner worker` on an execution target, and streams job events back as Terraform progress messages. A failed run becomes a diagnostic naming the failed hosts and tasks. Trigger it from `lifecycle { action_trigger { ... } }` (including `before_destroy` and `after_destroy`) or with `terraform apply -invoke=action.ansible_playbook_run.<name>`.
- **Runs on two execution targets.** `container` (the default) starts a one-shot worker container from your EE image through the Docker Engine API. `local` runs `ansible-runner worker` as a subprocess on a Linux or macOS controller. A `receptor` target is not supported yet; configuring it is a validation error.
- **Reads results on the next plan.** Actions cannot write state, so `data "ansible_run"` reads the run's artifacts and lineage: status, rc, per-host stats, changed, failed and unreachable hosts, and the path of the run's event stream.
- **Writes a versioned event stream.** Every run writes `events.jsonl`, one JSON event per line, which other tools can read with the Go [`sdk/`](#events-and-the-go-sdk) module.
- **Models inventory** as `ansible_host`, `ansible_group`, `ansible_group_membership` and `ansible_inventory`. The type names stay compatible with the `cloud.terraform` inventory plugin.
- **Pins content and environments.** `ansible_content` covers local, git, Galaxy and tarball sources. `data "ansible_requirements"` covers collections, roles, Python, system and PowerShell requirements. `ansible_execution_environment` renders an ansible-builder v3 build context, which the Docker provider builds into an image.
- **Keeps secrets out of state.** `ansible_vault`, `ansible_vault_string` and `ansible_ssh_identity` are ephemeral resources. The action's secret arguments are write-only. Inside the run, secrets go to `env/passwords`, a vault password file or `env/ssh_key`, never to `env/envvars`.

The design and its sources are in [docs/research/00-synthesis.md](docs/research/00-synthesis.md).

## Requirements

| | Version |
|---|---|
| Terraform | **>= 1.16.0** (1.16 adds destroy-time action triggers, `on_failure`, and actions ordered by resource dependencies). CI tests 1.16.x and the latest release. |
| Container engine | Docker Engine API (Docker Desktop, Docker in WSL2, a Linux host, or a remote `DOCKER_HOST`) for the default `container` target |
| EE image | an image with `ansible-runner` 2.4.x on `PATH`. Build one with `ansible_execution_environment` (UBI/RHEL-family base) or bring your own. |
| Go (to build from source) | 1.25.x |

No Ansible or Python is needed on the machine that runs Terraform, unless you use the `local` target.

```terraform
terraform {
  required_version = ">= 1.16.0"
  required_providers {
    ansible = {
      source = "JerryBalmer1/ansible"
    }
  }
}

# Execution targets are chosen per run on the action; the provider has no arguments.
provider "ansible" {}
```

## Quickstart

[examples/quickstart](examples/quickstart/README.md) is the smallest end-to-end configuration. It builds an EE image, starts one SSH target container and runs one playbook against it, using this provider and [`kreuzwerker/docker`](https://registry.terraform.io/providers/kreuzwerker/docker/latest/docs). You need Terraform, a running Docker Engine and `ssh-keygen`:

```shell
cd examples/quickstart
ssh-keygen -t ed25519 -N '' -f /tmp/tfansible-quickstart
export TF_VAR_ssh_public_key="$(cat /tmp/tfansible-quickstart.pub)"
export TF_VAR_ssh_private_key="$(cat /tmp/tfansible-quickstart)"
terraform init
terraform apply
```

The folder README has the PowerShell version, how to read the result back and how to clean up.

## Documentation

The Registry docs are generated from the provider schema into [docs/](docs/index.md):

- Action: [ansible_playbook_run](docs/actions/playbook_run.md).
- Resources: [ansible_host](docs/resources/host.md), [ansible_group](docs/resources/group.md), [ansible_group_membership](docs/resources/group_membership.md), [ansible_inventory](docs/resources/inventory.md), [ansible_content](docs/resources/content.md), [ansible_execution_environment](docs/resources/execution_environment.md).
- Data sources: [ansible_run](docs/data-sources/run.md), [ansible_inventory](docs/data-sources/inventory.md), [ansible_requirements](docs/data-sources/requirements.md), [ansible_controller_runtime](docs/data-sources/controller_runtime.md).
- Ephemeral resources: [ansible_vault](docs/ephemeral-resources/vault.md), [ansible_vault_string](docs/ephemeral-resources/vault_string.md), [ansible_ssh_identity](docs/ephemeral-resources/ssh_identity.md).

Each page has an example from [examples/](examples/). Measured facts about Terraform, OpenTofu and runner behaviour are in [docs/experiments](docs/experiments/README.md).

## Events and the Go SDK

Every `ansible_playbook_run` writes `<artifacts_dir>/<run_id>/events.jsonl` (default `artifacts_dir`: `.terraform/ansible/runs`). Each line is one event envelope: a `schema_version` (currently 1.1.0), a `kind` (`run`, `play`, `task`, and `spawn` for child runs), a `node_id` and `parent_id` that place it in the run tree, a `status` (`running`, `ok`, `failed`, ...) and a kind-specific `payload`. Run events carry the play recap; task events carry the per-host results. Failure messages are bounded and secrets are masked. `data "ansible_run"` returns the file's path as `event_stream`.

The envelope and payload types are a separate, public Go module that imports nothing from the provider and needs no Docker or network:

```shell
go get github.com/JerryBalmer1/terraform-provider-ansible/sdk
```

- `sdk/event`: the envelope, the payload per kind, and `Envelope.Validate` (accepts schema versions 1.0.0 and 1.1.0).
- `sdk/lineage`: folds a stream of envelopes into a run tree (`lineage.Build`) that you can walk, search and count.
- `sdk/plan`: types and validation for a structured plan (stages of runs) handed over for execution.

Tools in other languages can use the JSON Schemas (draft 2020-12) in [schema/](schema/README.md), which are generated from the Go types. Package overview: [sdk/doc.go](sdk/doc.go).

## Windows controllers

ansible-runner and ansible-core do not run on Windows: they need `fcntl`, `termios`, `pwd` and fork. This provider never imports them. It speaks runner's `transmit` → `worker` → `process` stream protocol in Go and always runs `ansible-runner worker` inside the EE. So on Windows:

- The provider binary runs natively. Everything that does not execute Ansible also runs in-process on Windows: inventory rendering, requirements normalisation, EE build-context rendering, hashing and fetching content.
- The default execution target is **`container`**, a one-shot worker container started through the Docker Engine API (Docker Desktop or the WSL2 engine).
- **`local`** (runner as a host subprocess) is **rejected on Windows** with a clear diagnostic. It is never silently remapped to another target. On Linux and macOS, `local` runs `ansible-runner worker` from the host's Python environment.
- Managed **hosts** can be Windows machines: `psrp` (recommended), `ssh` or `winrm` connections from the EE.

## OpenTofu

The provider binary loads in OpenTofu, but only part of it works there. Measured with OpenTofu 1.12.11 and 1.13.8 in [experiment 03](docs/experiments/03-opentofu-schema.md):

| Feature | OpenTofu |
|---|---|
| Resources, data sources, ephemeral resources, write-only arguments, import by identity | Work on OpenTofu >= 1.12 |
| Actions (`action` blocks, `action_trigger`, `-invoke`), which is every playbook run | **Not supported on any OpenTofu release.** Any `action` block or `action_trigger` makes the whole configuration fail at `tofu init` with `Blocks of type "action" are not expected here.` (opentofu/opentofu#3309, pending decision) |
| List resources (`terraform query`) | **Not supported on any OpenTofu release.** `tofu query` does not exist, and `.tfquery.hcl` files are ignored (opentofu/opentofu#3787). This provider ships no list resources yet. |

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
   - The upstream `ansible_playbook_run` action shells out to a host `ansible-playbook`. This one runs in an EE, so give it an execution target (by default a container image pinned by digest) and a `run_id`.

The full attribute reference for each type is in the generated docs under [docs/](docs/index.md).

## Development

```shell
make build      # go build
make lint       # go vet, golangci-lint v2 (pinned), gofmt check
make test       # unit tests for the provider and sdk/ (needs terraform >= 1.16 on PATH)
make docs       # tfplugindocs generate + validate, then the agent skill from docs/
make testacc    # acceptance tests (TF_ACC=1; Docker and an EE image)
```

On Windows without make, `Invoke-Build` runs the same tasks (`Build`, `Lint`, `Test`, `Docs`, `TestAcc`; see [.build.ps1](.build.ps1)); its `Lint` also runs `terraform fmt -check` over `examples/` and `stacks/`. The repo is a Go workspace (`go.work`) with the provider at the root and the SDK in `sdk/`. [stacks/local](stacks/local/README.md) is a larger end-to-end stack built against local provider builds. Contributor and agent rules are in [CLAUDE.md](CLAUDE.md).

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
