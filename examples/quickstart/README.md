[Up: README](../../README.md)

# examples/quickstart

The smallest end-to-end configuration: build an execution environment (EE) image, start one SSH target container, and run one playbook against it.

- `main.tf`: `ansible_execution_environment` renders the EE build context and `docker_image.ee` builds it; `docker_image.target` and `docker_container.target` start the target on a private network; `ansible_host` and `ansible_inventory` describe it; `action "ansible_playbook_run" "site"`, triggered by `terraform_data.site`, runs the playbook in a one-shot EE container on that network; `data "ansible_run"` reads the result back.
- `playbooks/site.yml`: pings the target and prints a message.
- `target/`: an Ubuntu image with `sshd`, `python3` and a login user `ansible` whose `authorized_keys` comes from the `AUTHORIZED_KEYS` environment variable.

Providers: `JerryBalmer1/ansible` and [`kreuzwerker/docker`](https://registry.terraform.io/providers/kreuzwerker/docker/latest/docs) 4.7. Both talk to the Docker Engine at `DOCKER_HOST`, or the platform default (`npipe:////./pipe/docker_engine` on Windows, `unix:///var/run/docker.sock` elsewhere).

## Requirements

- Terraform 1.16.0 or later.
- A running Docker Engine (Docker Desktop, Docker in WSL2, or a Linux host). The first apply builds a UBI 9 based EE image, which pulls packages from the network and takes a few minutes.
- `ssh-keygen` to make a key pair.

## Apply

From this directory. The key pair goes to your temp directory, outside the repo. The public key goes into the target; the private key is an ephemeral variable that reaches only the action's write-only `ssh_private_key`, so it is never stored in state or the plan.

Bash:

```shell
key="${TMPDIR:-/tmp}/tfansible-quickstart"
ssh-keygen -t ed25519 -N '' -f "$key"
export TF_VAR_ssh_public_key="$(cat "$key.pub")"
export TF_VAR_ssh_private_key="$(cat "$key")"

terraform init
terraform apply
```

PowerShell:

```powershell
$key = Join-Path $env:TEMP 'tfansible-quickstart'
ssh-keygen -t ed25519 -N '' -f $key   # PowerShell 7.3+ passes '' as an empty passphrase
$env:TF_VAR_ssh_public_key  = Get-Content "$key.pub" -Raw
$env:TF_VAR_ssh_private_key = Get-Content $key -Raw

terraform init
terraform apply
```

The apply prints each play, task and host result as the action runs. A failed run fails the apply with a diagnostic naming the failed hosts and tasks.

## Read the result

Actions write no state, and data sources read at plan time, so `data "ansible_run"` shows the run on the next plan:

```shell
terraform apply -refresh-only
terraform output
```

`run_status` is then `successful`, and `event_stream` is the path of the run's `events.jsonl` under `.terraform/ansible/runs/<run_id>/`. The other runner artifacts sit next to it.

## Run it again

The playbook runs again when the target container, the inventory or `playbooks/` change. To run it on demand:

```shell
terraform apply -invoke=action.ansible_playbook_run.site
```

That reuses the same `run_id`, so it replaces the previous run's artifacts.

## Clean up

```shell
terraform destroy
```

This removes the container, the network, both images and the rendered EE build context. Run artifacts under `.terraform/ansible/runs/` stay; delete them and the `tfansible-quickstart` key pair in your temp directory yourself.
