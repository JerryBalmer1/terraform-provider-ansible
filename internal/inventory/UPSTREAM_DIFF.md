# Inventory and vault types: `ansible/ansible` v1.5.0 vs this provider

Upstream source: `github.com/ansible/terraform-provider-ansible` tag `v1.5.0`
(`framework/resource_host.go`, `resource_group.go`, `data_inventory.go`,
`ephemeral_vault.go`, `ephemeral_vault_string.go`, `dynamic_utils.go`).
Upstream is GPL-3.0, so nothing was copied: names and behaviour were matched,
and the code was written from scratch.

Rule: same type names, same attribute names wherever the meaning is the same,
so migrating is a provider swap. Legend: **same** / **renamed** / **added** /
**dropped** / **changed**.

## resource `ansible_host` (schema version 1 in both)

| Attribute | Upstream | Ours | Status | Notes |
|---|---|---|---|---|
| `id` | computed, = name | computed, = name | same | |
| `name` | required, in-place rename | required, **RequiresReplace**, non-empty | changed | Identity `{inventory, name}` must not change. Replacing a state-only resource is harmless. The non-empty check fixes upstream #53/#66. |
| `groups` | list(string) | list(string), unique, non-empty items | same | Kept as a **list**, not the set the synthesis suggested, so `groups[0]` expressions and upstream state still work. |
| `variables` | dynamic, must be object/map | dynamic, must be object/map | same | |
| `inventory` | — | optional string | added | Namespace for identity only. |
| `connection_options` | — | optional object | added | `type` (psrp/ssh/winrm/docker/local), `windows`, `host`, `port`, `user`, `auth` (psrp), `cert_validation`, `protocol` (psrp/winrm), `transport` (winrm), `common_args`, `shell_type` (ssh), `container` (docker), `become`, `become_method`, `become_user`. Rendered to `ansible_*` vars by `ansible_inventory`. Named `connection_options` because `connection` is a reserved root name in Terraform. Not visible to `cloud.terraform` (it reads `variables` only). |
| secrets | — | none | — | Hosts take no secrets. Write-only `password_wo` / `private_key_wo` / `become_password_wo` were built and then removed: Terraform keeps write-only values only during the host's own apply, so they could never reach a run, and a run would fail to authenticate with no hint why. Run-time secrets go on `ansible_playbook_run`: `host_secrets` (per host), `connection_password`, `become_password`, `ssh_private_key`. |
| identity | — | `{inventory (optional), name (required)}` | added | Import by `name` or `inventory/name`. |
| state upgrade | v0 to v1 (map to dynamic) | v0 to v1 (map to dynamic) | same | Tested with raw upstream v0 and v1 state JSON. |

## resource `ansible_group` (schema version 1 in both)

| Attribute | Upstream | Ours | Status | Notes |
|---|---|---|---|---|
| `id` | computed | computed | same | |
| `name` | required | required, RequiresReplace, non-empty | changed | As for hosts. |
| `children` | list(string) | list(string), unique, not `all` | same | |
| `variables` | dynamic | dynamic | same | |
| `inventory` | — | optional | added | Identity namespace. |
| identity | — | `{inventory, name}` | added | |

## resource `ansible_group_membership`: new (upstream #141)

`group` (required, RequiresReplace) and `hosts` (list(string)); `id` = group.
Additive: final membership is `ansible_host.groups` ∪ memberships ∪ sources.
It never removes anything, so it never conflicts with `ansible_host.groups`.

## resource `ansible_inventory`: new (upstream has only a data source of this name)

Inputs `name` (default `default`), `hosts`, `groups`, `group_memberships`
(dynamic lists that accept whole `ansible_host`/`ansible_group`/
`ansible_group_membership` objects or plain names), `variables` (group `all`),
`sources` (`{path | content, format}`). Outputs `rendered` (YAML) and
`content_sha256`. Identity `{name}`.

## data source `ansible_inventory`

| Attribute | Upstream | Ours | Status | Notes |
|---|---|---|---|---|
| `group` blocks (3 levels), `name`, `vars` map(string) | yes | yes | same | |
| `group.host` blocks with `name` and 21 typed `ansible_*` attributes (`ansible_password` and `ansible_become_password` sensitive) | yes | yes, same names and types | same | |
| `group.host.vars` | — (added upstream after v1.5.0, #166) | map(string) | added | A key that duplicates a set typed attribute is ignored with a warning. |
| `json` | computed, sensitive | computed, sensitive | same / changed | Same top-level-groups shape for block input. Not byte-identical: keys are sorted and empty `children` is emitted only where nesting is allowed. Same inventory semantics. |
| `source`, `content`, `format` | — | optional | added | Parse an existing INI/YAML/JSON static inventory. At most one of `source`, `content`, `group`. |
| `hosts`, `groups` | — | computed dynamic objects keyed by name | added | `hosts[n] = {name, groups, variables}`, `groups[n] = {name, hosts, children, variables}`. |

## ephemeral `ansible_vault`

| Attribute | Upstream | Ours | Status | Notes |
|---|---|---|---|---|
| `vault_file` | required | required | same | |
| `vault_password` | optional, sensitive | optional, sensitive | same | Exactly one of password or password file (upstream: ConflictsWith + AtLeastOneOf, same effect). |
| `vault_password_file` | optional, sensitive | optional, sensitive | same / changed | Upstream ran `ansible-vault`, which **executes** an executable password file. We read the file as data (whitespace stripped). Password scripts are not supported. |
| `vault_id` | optional | optional | same | Informational; the single password is always tried. |
| `yaml` | computed, sensitive: decrypted text | same | same | |
| `data` | — | computed, sensitive, dynamic | added | `yaml` parsed as YAML, or null. |
| engine | `ansible-vault` binary; password briefly written to a temp file | pure Go, nothing written to disk | changed | |

## ephemeral `ansible_vault_string`

`content`, `vault_password`, `vault_password_file`, `vault_id`, `plaintext`:
all **same**. `content` also accepts a pasted `!vault |` block (added). Engine
changed as above.

## ephemeral `ansible_ssh_identity`: new

Inputs `private_key` | `private_key_file`, `passphrase`, `comment`. Outputs
`private_key_openssh` (sensitive), `public_key`, `fingerprint_sha256`, `key_type`.

## Upstream v1.5.0 types not covered by Lane D

| Upstream type | Kind | Status here |
|---|---|---|
| `ansible_vault` | data source (plaintext in state) | **not implemented**. It persists decrypted secrets in state, against the provider's secrets rule. Open question: ship it for drop-in compatibility (deprecated), or require moving to the ephemeral? |
| `ansible_vault_string` | data source | not implemented (same reason) |
| `ansible_vault` | SDKv2 managed resource (`vault_file`, `vault_password_file`, `vault_id`, computed `yaml`, `args`) | not implemented: plaintext in state. A managed resource may share the name with the ephemeral, so it could be added later as a deprecated shim |
| `ansible_playbook` | SDKv2 resource | Lane E / not in scope |
| `ansible_playbook_run` | action | Lane E |
