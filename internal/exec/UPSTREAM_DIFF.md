# ansible_playbook_run: our schema vs upstream v1.5.0

Upstream: `ansible/terraform-provider-ansible` tag `v1.5.0` (commit
`01138ae3671eaa3dfaf9547e33b860ccbfb60724`), `framework/action_playbook_run.go`.
Upstream shells out to a host `ansible-playbook`; ours streams to
`ansible-runner worker` on a target. Rule applied: same name wherever the
semantics are the same.

## Same name, same meaning

| attribute | upstream type | ours | note |
|---|---|---|---|
| `limit` | string | string | runner kwarg `limit` |
| `tags` | list(string) | list(string) | joined with `,` into runner kwarg `tags` |
| `skip_tags` | list(string) | list(string) | runner kwarg `skip_tags` |
| `start_at_task` | string | string | `--start-at-task` |
| `check_mode` | bool | bool | `--check` (synthesis table said `check`) |
| `diff_mode` | bool | bool | `--diff` (synthesis table said `diff`) |
| `force_handlers` | bool | bool | `--force-handlers` (added; not in the synthesis table) |
| `flush_cache` | bool | bool | `--flush-cache` (added) |
| `forks` | int64 | int64 | runner kwarg `forks` |
| `verbosity` | int32 | int32 | runner kwarg `verbosity`, 0-6 |
| `extra_vars` | map(string) | dynamic (object/map) | superset: an upstream map(string) config is valid here |

## Upstream only (dropped)

| attribute | why |
|---|---|
| `playbooks` (list of paths) | ours runs one `playbook` relative to `content` (runner runs one playbook per job) |
| `inventories` (list of JSON) / `inventory_files` | ours: one `inventory` content string (from `ansible_inventory.rendered`) |
| `become_password_file`, `connection_password_file`, `vault_password_file`, `private_key_file` | file paths on the controller; ours takes write-only values (`become_password`, `connection_password`, `vault_password`, `ssh_private_key`) |
| `vault_ids` (list) | ours: one `vault_id` for `vault_password` |
| `extra_vars_files`, `module_paths` | put files in `content` |
| `scp_extra_args`, `sftp_extra_args`, `ssh_common_args`, `ssh_extra_args`, `timeout`, `connection_type`, `user`, `become`, `become_user`, `become_method` | connection settings belong to the inventory (`ansible_host.connection`) |
| `quiet`, `ansible_playbook_binary` | no host CLI |

## Ours only

`content`, `playbook`, `inventory`, `target {container {image, engine_host, network} | local {runner_path} | receptor {endpoint, node, work_type, tls {...}, sign, signing_key}}`,
`host_key_checking`, `timeouts {idle, job}`, `run_id`, `artifacts_dir`, `vault_id`,
write-only `vault_password`, `become_password`, `connection_password`, `ssh_private_key`, `secret_extra_vars`.
