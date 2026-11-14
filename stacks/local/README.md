[Up: README](../../README.md)

# stacks/local

An end-to-end stack on one Docker host. Everything goes through the Docker Engine API; no docker CLI is involved.

- `data "ansible_requirements"` pins the Galaxy content: `ansible.windows ==3.2.0`, `community.general ==10.7.0` and the role `geerlingguy.java 2.4.0`. A `check` block fails on anything unpinned.
- `ansible_execution_environment` renders the EE build context, and `docker_image.ee` builds it.
- `docker_image.target` builds an SSH target image from [target/Dockerfile](target/Dockerfile). It is Ubuntu with `sshd` and `python3`, and a login user whose `authorized_keys` comes from `ssh_public_key`.
- `docker_network.lab` connects one `docker_container.node` per entry in `var.nodes` (three by default).
- `ansible_host`, `ansible_group` and `ansible_inventory` describe those containers.
- `action "ansible_playbook_run" "site"` runs [playbooks/site.yml](playbooks/site.yml) in a one-shot EE container on the same network. `terraform_data.targets` triggers it after the targets are created or change.

Both providers come from local builds through `dev.tfrc` (`dev_overrides`). That file is gitignored: it is rendered from [dev.tfrc.tmpl](dev.tfrc.tmpl), with `@GOBIN@` replaced by `go env GOBIN`, or `go env GOPATH` plus `\bin` when GOBIN is unset. Skip `terraform init`.

## Plan it (PowerShell)

The quick path, from the repo root:

```powershell
Invoke-Build Validate
```

`Validate` runs `Install` first: `go install .` in this repo and in `..\terraform-provider-docker` (pass `-DockerProviderDir <path>` for another checkout). It then renders `dev.tfrc` and runs `terraform validate` and `terraform plan` in every directory under `stacks/`. It never applies, and it is not part of the default `Invoke-Build` task.

By hand, from this directory:

```powershell
# 1. Build both providers into GOBIN.
Push-Location ..\..                               ; go install . ; Pop-Location   # JerryBalmer1/ansible
Push-Location ..\..\..\terraform-provider-docker  ; go install . ; Pop-Location   # JerryBalmer1/docker

# 2. Render dev.tfrc from the template and use it.
$bin = go env GOBIN
if (-not $bin) { $bin = Join-Path ((go env GOPATH) -split [IO.Path]::PathSeparator)[0] 'bin' }
(Get-Content .\dev.tfrc.tmpl -Raw).Replace('@GOBIN@', ($bin -replace '\\', '/')) |
    Set-Content .\dev.tfrc -Encoding ascii -NoNewline
$env:TF_CLI_CONFIG_FILE = (Resolve-Path .\dev.tfrc).Path

# 3. SSH key pair for the run. The public key goes into the targets; the private
#    key is ephemeral and only reaches the action's write-only ssh_private_key.
ssh-keygen -t ed25519 -N '' -f "$env:TEMP\tfansible-local"   # PowerShell 7.3+ passes '' as an empty passphrase
$env:TF_VAR_ssh_public_key  = Get-Content "$env:TEMP\tfansible-local.pub" -Raw
$env:TF_VAR_ssh_private_key = Get-Content "$env:TEMP\tfansible-local" -Raw

# 4. Optional: a non-default Docker endpoint for both providers.
# $env:TF_VAR_docker_host = 'npipe:////./pipe/docker_engine'

terraform validate
terraform plan
```

Without the key variables the plan still succeeds. The `ssh_key_set` check then warns that the run would not be able to log in.

## Variables

| Name | Default | Purpose |
|---|---|---|
| `docker_host` | `null` (`DOCKER_HOST`, then the platform default) | Engine endpoint for the docker provider and the run's worker container |
| `name_prefix` | `tfansible-local` | Prefix for container names |
| `image_repository` | `localhost/tfansible` | Repository for the built `ee` and `target` images (not pushed) |
| `network_name` | `tfansible-local` | Shared network |
| `ee_base_image`, `ansible_core`, `ansible_runner` | UBI 9.6, `ansible-core==2.18.6`, `ansible-runner==2.4.1` | EE build inputs |
| `target_base_image` | `ubuntu:24.04` | Base of the target image |
| `nodes` | `node1`, `node2` (`web`), `node3` (`db`) | Target containers, keyed by inventory host name |
| `ssh_user` | `ansible` | Login user on the targets |
| `ssh_public_key` | `""` | `authorized_keys` line for the targets |
| `ssh_private_key` | `null` (sensitive, ephemeral) | Key the run logs in with |

## Notes

- Terraform ignores version constraints for providers under `dev_overrides`, so `versions.tf` pins only the source addresses.
- Run artifacts land in `.terraform/ansible/runs/<run_id>`, which is gitignored.
- Swarm (the docker provider's swarm and service resources) is a later step. The receptor mesh is build pass 2.
