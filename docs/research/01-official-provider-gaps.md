# 01: Official provider gap audit (`ansible/terraform-provider-ansible` + `cloud.terraform`)

Lane 1 of 5. Research date: 2026-11-04.

**Sources pinned for this audit**

| Repo | Commit read | Notes |
|---|---|---|
| `ansible/terraform-provider-ansible` | [`66d5ca6`](https://github.com/ansible/terraform-provider-ansible/commit/66d5ca6172873fd6b53a7413da6d6e01fb6bd069) (2026-07-22, `main`) | Two commits newer than the latest tag. Latest tag and release is [v1.5.0](https://github.com/ansible/terraform-provider-ansible/releases/tag/v1.5.0) (2026-06-17). |
| `ansible-collections/cloud.terraform` | [`e3bc5e9`](https://github.com/ansible-collections/cloud.terraform/commit/e3bc5e9be700a763b123c8cf256ae97e789a61a6) (2025-07-22, `main`) | Latest release is [4.0.0](https://github.com/ansible-collections/cloud.terraform/releases/tag/4.0.0) (2025-07-11). `galaxy.yml` on main says `5.0.0-dev0`. |

The permalinks below use these prefixes:
- `P` = `https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069`
- `C` = `https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6`

The registry versions API ([registry.terraform.io/v1/providers/ansible/ansible/versions](https://registry.terraform.io/v1/providers/ansible/ansible/versions)) lists 1.0.0, 1.1.0, 1.2.0, 1.3.0, 1.4.0 and 1.5.0. v1.5.0 reached the registry late; see [#165](https://github.com/ansible/terraform-provider-ansible/issues/165).

---

## 0. Headline: the official provider has changed since most write-ups

Earlier critiques describe the provider as "SDKv2, `ansible_playbook` resource, replay on every apply". That still describes the legacy half, but it is no longer the whole provider. In v1.4.0 (2026-03-03) and v1.5.0 (2026-06-17) the official provider gained:

- **Terraform Plugin Framework, muxed with SDKv2** over protocol 5 using `tf5muxserver` ([`P/main.go#L19-L39`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/main.go#L19-L39)). `go.mod` pins `terraform-plugin-framework v1.19.0`, `terraform-plugin-sdk/v2 v2.40.1`, `terraform-plugin-go v0.31.0` and `terraform-plugin-mux v0.23.1` ([`P/go.mod`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/go.mod)). The registry manifest declares protocol `5.0` only ([`P/terraform-registry-manifest.json`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/terraform-registry-manifest.json)).
- **An action, `ansible_playbook_run`** (PR [#146](https://github.com/ansible/terraform-provider-ansible/pull/146), v1.4.0).
- **A data source, `ansible_inventory`.**
- **`ansible_host` and `ansible_group` ported to the framework**, with `variables` as a `Dynamic` attribute (v1.4.0).
- **Vault data sources and ephemeral resources: `ansible_vault`, `ansible_vault_string`** (PR [#156](https://github.com/ansible/terraform-provider-ansible/pull/156), v1.5.0).

Changelog: [`P/CHANGELOG.rst`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/CHANGELOG.rst).

The legacy `ansible_playbook` and `ansible_vault` **resources** remain in SDKv2. Nothing marks them deprecated: a search for "deprecat" in `*.go` and `*.md` returns nothing. A maintainer has said they want the inventory data source plus action model to be "the" path ([#141 comment by PabloHiro](https://github.com/ansible/terraform-provider-ansible/issues/141)).

**Implication.** Our "actions, not resources" thesis is now also upstream's direction. What still differentiates us is everything the new action does not do:

- run through ansible-runner (job events, artifacts)
- separate content source from execution target
- use containers or execution environments
- keep a lineage record
- support Windows controllers
- run at destroy time
- fold drift or check-mode results back into plan
- pass secrets ephemerally instead of as files

The upstream action is still a thin wrapper around `exec.Command("ansible-playbook", ...)` that streams stdout.

---

## 1. Inventory of every resource, data source, ephemeral resource and action

The provider type name is `ansible`. The legacy SDKv2 provider has **no provider-level schema** ([`P/provider/provider.go#L8-L14`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/provider.go#L8-L14)). The framework provider has an empty schema ([`P/framework/provider.go#L36-L41`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/provider.go#L36-L41)). Framework `Configure` injects `DefaultVaultRunner` into data sources and ephemeral resources, and passes the SDKv2 `Meta()` (nil) to resources and actions ([`P/framework/provider.go#L43-L54`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/provider.go#L43-L54)).

| Type name | Kind | SDK | Registered at |
|---|---|---|---|
| `ansible_playbook` | resource | SDKv2 | [`provider/provider.go#L11`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/provider.go#L11) |
| `ansible_vault` | resource | SDKv2 | [`provider/provider.go#L12`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/provider.go#L12) |
| `ansible_host` | resource | Framework (schema v1, upgrader from v0) | [`framework/provider.go#L71-L76`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/provider.go#L71-L76) |
| `ansible_group` | resource | Framework (schema v1, upgrader from v0) | same |
| `ansible_inventory` | data source | Framework | [`framework/provider.go#L56-L62`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/provider.go#L56-L62) |
| `ansible_vault` | data source | Framework | same |
| `ansible_vault_string` | data source | Framework | same |
| `ansible_vault` | ephemeral | Framework | [`framework/provider.go#L64-L69`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/provider.go#L64-L69) |
| `ansible_vault_string` | ephemeral | Framework | same |
| `ansible_playbook_run` | action | Framework | [`framework/provider.go#L78-L82`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/provider.go#L78-L82) |

Note that `ansible_vault` is the type name of a resource, a data source and an ephemeral resource at the same time. Terraform keeps those namespaces separate, so it is legal, but it is confusing.

### 1.1 `ansible_playbook` (resource, SDKv2), the legacy runner

File: [`P/provider/resource_playbook.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go). Schema at lines 30-209.

| Attribute | Type | Req/Opt/Comp | Default | Sensitive | Lines |
|---|---|---|---|---|---|
| `playbook` | string | required | – | no | [L32-L37](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L32-L37) |
| `ansible_playbook_binary` | string | optional | `"ansible-playbook"` | no | L40-L46 |
| `name` | string | **required** (single host name) | – | no | L48-L53 |
| `groups` | list(string) | optional | – | no | L55-L61 |
| `replayable` | bool | optional | `true` | no | L63-L74 |
| `ignore_playbook_failure` | bool | optional | `false` | no | L76-L84 |
| `verbosity` | int | optional | `0` | no | L87-L95 |
| `tags` | list(string) | optional | – | no | L97-L103 |
| `limit` | list(string) | optional | – | no | L105-L111 |
| `check_mode` | bool | optional | `false` | no | L113-L120 |
| `diff_mode` | bool | optional | `false` | no | L122-L130 |
| `force_handlers` | bool | optional | `false` | no | L133-L139 |
| `extra_vars` | map(string) | optional | – | **no** | L142-L148 |
| `var_files` | list(string) | optional | – | no | L150-L156 |
| `vault_files` | list(string) | optional | – | no | L159-L165 |
| `vault_password_file` | string | optional | `""` | no | L167-L173 |
| `vault_id` | string | optional | `""` | no | L175-L181 |
| `args` | list(string) | computed | – | no | L185-L190 |
| `temp_inventory_file` | string | computed | – | no | L192-L196 |
| `ansible_playbook_stdout` | string | computed | – | **no** | [L198-L202](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L198-L202) |
| `ansible_playbook_stderr` | string | computed | – | no | L204-L208 |
| `timeouts.create` | – | – | 60 minutes (`resourceTimeout = 60`, L19) | – | [L210-L212](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L210-L212) |

No attribute has `ForceNew`, and there is no `Importer` and no `CustomizeDiff`.

**How Ansible is invoked**

1. **Create** ([L217-L498](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L217-L498)):
   - Sets the ID to `time.Now().String()` (L339).
   - Builds `args` once:
     - `-v…` (`CreateVerboseSwitch`, [`providerutils/utils.go#L43-L54`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/providerutils/utils.go#L43-L54))
     - `--force-handlers`
     - **`-e hostname=<name>`** (L355)
     - `--tags a,b`, `--limit a,b`, `--check`, `--diff`
     - `-e @<var_file>` for each var file
     - for each vault file, `-e @<vault_file>`, then `--vault-id <vault_id>@<vault_password_file>` (L420-L453)
     - for each extra var, `-e key='value'` (L466, single quotes added in PR [#57](https://github.com/ansible/terraform-provider-ansible/pull/57))
     - finally the playbook path.
   - Stores `args` in state, then calls Update (L494).
2. **Update** ([L522-L725](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L522-L725)) is where the run happens:
   - If `temp_inventory_file` is empty, it calls `BuildPlaybookInventory(".inventory-*.ini", name, -1, groups)` (L594-L603). That function calls `os.CreateTemp("", …)`, so the file lands in **`os.TempDir()`** (`$TMPDIR` or `/tmp`; `%TMP%` on Windows) ([`providerutils/utils.go#L59-L134`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/providerutils/utils.go#L59-L134)).
   - **The INI file contains only `[group]\n<name>`.** The group is `default` if `groups` is empty (L19, L90-L92). No host vars or connection vars are written, and `ansible_host`/`ansible_group` resources are not consulted.
   - `exec.LookPath(binary)` (L620).
   - `exec.CommandContext(ctx, binary, "-i", tmp, args...)` with **`CombinedOutput()`** (L650-L652).
   - **No environment is set**, so it inherits the provider process environment. There is no `ANSIBLE_CONFIG`, no `cmd.Dir`, and the working directory is whatever Terraform's is.
   - The temp INI is removed afterwards (L703).
3. **Read** ([L500-L520](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L500-L520)): if `replayable` is true, it calls Delete, which calls **`data.SetId("")`**. That drops the resource from state during refresh, so every plan shows "create". This is how replay works.
4. **Delete** ([L728-L732](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L728-L732)) only calls `SetId("")`. **Nothing runs at destroy time.**

**How the vault password is passed.** Only as a file path, in `--vault-id id@file`. If `vault_files` is set without `vault_password_file`, it reports an error.

**What is stored in state**

- every input
- `args`: the full command line, including every extra var in clear text
- `temp_inventory_file` (set to `""` after the run)
- **the entire combined stdout and stderr in `ansible_playbook_stdout`** (L676)
- in `ansible_playbook_stderr`, **only `err.Error()`** (for example `"exit status 2"`, L672 and L686). Because `CombinedOutput` merges the streams, the attribute name is misleading.

### 1.2 `ansible_vault` (resource, SDKv2)

File: [`P/provider/resource_vault.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_vault.go).

| Attribute | Type | R/O/C | Sensitive |
|---|---|---|---|
| `vault_file` | string | required | no |
| `vault_password_file` | string | required | no |
| `vault_id` | string | optional, default `""` | no |
| `yaml` | string | computed | **yes**, but still persisted to state ([L44-L48](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_vault.go#L44-L48)) |
| `args` | list(string) | computed | no |

**Invocation and state**

- The ID is the vault file path (L88).
- `args` is `view --vault-id id@pwfile file` or `view --vault-password-file pwfile file` (L93-L107).
- Read runs `exec.CommandContext(ctx, "ansible-vault", args...)` with **`CombinedOutput()`** (L161-L163). Stderr from a password-script, for example gpg output, therefore ends up in `yaml` ([#136](https://github.com/ansible/terraform-provider-ansible/issues/136)).
- The binary name is hard-coded; there is no `ansible_vault_binary`.
- Update just calls Read again (L184-L186).
- **The decrypted plaintext lives in state.** The absolute paths also live in state, which breaks portability across machines ([#107](https://github.com/ansible/terraform-provider-ansible/issues/107), [#134](https://github.com/ansible/terraform-provider-ansible/issues/134)).

### 1.3 `ansible_host` / `ansible_group` (resources, Framework)

Files:
- [`P/framework/resource_host.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/resource_host.go)
- [`P/framework/resource_group.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/resource_group.go), which is identical except `groups` becomes `children`.

| Attribute | Type | R/O/C | Notes |
|---|---|---|---|
| `id` | string | computed, `UseStateForUnknown` | same value as `name` |
| `name` | string | required | **no `RequiresReplace`**; renaming changes `id` in place |
| `groups` (host) / `children` (group) | list(string) | optional | |
| `variables` | **dynamic** | optional | validator: must be an object or map ([`dynamic_utils.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/dynamic_utils.go)); **not sensitive** |

Schema: host [L36-L67](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/resource_host.go#L36-L67).

**Behaviour**

- Create and Update copy plan to state and set `id = name` (L69-L96).
- **Read and Delete are empty** (L82-L83, L98-L99).
- Schema version 1 has a v0 to v1 upgrader that converts `map(string)` to dynamic (L101-L133).
- These resources **never invoke Ansible**. They exist only so the `cloud.terraform.terraform_provider` inventory plugin can read them out of state (MarkdownDescription L38-L39).
- An empty `name` caused "Root resource was present, but now absent" in the SDKv2 era ([#53](https://github.com/ansible/terraform-provider-ansible/issues/53), [#66](https://github.com/ansible/terraform-provider-ansible/issues/66)). The framework port has no validator against empty strings either.

### 1.4 `ansible_inventory` (data source, Framework)

File: [`P/framework/data_inventory.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/data_inventory.go).

**Schema** ([L313-L499](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/data_inventory.go#L313-L499))

- **Nested blocks `group`, at most three levels deep** (`groupNestingLevel = 2`, L54).
  - Each group has `name` (required) and `vars` (map(string)).
  - Each group has repeated `host` blocks.
- Each `host` has:
  - `name` (required)
  - optional typed connection vars: `ansible_connection`, `ansible_host`, `ansible_port` (int64), `ansible_user`, `ansible_password` (sensitive), `ansible_private_key_file`, `ansible_ssh_common_args`, `ansible_sftp_extra_args`, `ansible_scp_extra_args`, `ansible_ssh_extra_args`, `ansible_ssh_pipelining` (bool), `ansible_ssh_executable`, `ansible_become` (bool), `ansible_become_method`, `ansible_become_user`, `ansible_become_password` (sensitive), `ansible_become_exe`, `ansible_become_flags`, `ansible_shell_type`, `ansible_python_interpreter`, `ansible_shell_executable`
  - `vars` (map(string), added in [#166](https://github.com/ansible/terraform-provider-ansible/pull/166) for [#160](https://github.com/ansible/terraform-provider-ansible/issues/160)). A custom var whose key collides with a typed var is dropped with a warning (L238-L247).
- Output `json`: string, computed, **sensitive** (L487-L493).

**Behaviour**

- Read (L502-L521) renders the YAML-inventory structure as JSON: `{group: {hosts: {...}, vars: {...}, children: {...}}}`.
- There are no WinRM-specific typed attributes (`ansible_winrm_*`) and no `ansible_psrp_*`. Windows targets must use `vars`, which is `map(string)`, so no structured values are possible.
- **Because this is a data source, the result, including `ansible_password` and `ansible_become_password`, is persisted in state.** It is marked sensitive, but it is not ephemeral.
- Group `vars` and host `vars` are `map(string)`. Unlike `ansible_host.variables` they are not dynamic.

### 1.5 `ansible_playbook_run` (action, Framework)

File: [`P/framework/action_playbook_run.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/action_playbook_run.go). Schema at [L43-L259](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/action_playbook_run.go#L43-L259). Every attribute is optional except `playbooks`, and none is sensitive.

| Attribute | Type | Maps to |
|---|---|---|
| `playbooks` | list(string), **required** | positional |
| `become_password_file`, `connection_password_file` | string | `--become-password-file`, `--connection-password-file` |
| `force_handlers`, `flush_cache` | bool | flags |
| `skip_tags`, `tags` | list(string) | repeated `--skip-tags` / `--tags` |
| `start_at_task` | string | `--start-at-task` |
| `vault_ids` | list(string) | repeated `--vault-id` |
| `vault_password_file` | string | `--vault-password-file` |
| `check_mode`, `diff_mode` | bool | `--check`, `--diff` |
| `module_paths` | list(string) | `--module-path` |
| `extra_vars` | map(string) | `-e k=v`, **unquoted** (L565-L567) |
| `extra_vars_files` | list(string) | `-e @file` |
| `forks` | int64 | `--forks` |
| `inventories` | list(string) of **JSON** | each written to `os.CreateTemp("", "action_ansible_playbook_run_inventory_*.json")` and passed as `--inventory` (L597-L635) |
| `inventory_files` | list(string) | `--inventory` |
| `limit` | string | `--limit` |
| `verbosity` | int32 | `-v…` |
| `private_key_file`, `scp_extra_args`, `sftp_extra_args`, `ssh_common_args`, `ssh_extra_args` | string | matching flags |
| `timeout` | int32 | `--timeout`. This is the **connection** timeout. There is **no overall run timeout**. |
| `connection_type`, `user`, `become_user`, `become_method` | string | flags |
| `become` | bool | `--become` |
| `quiet` | bool | suppresses progress events |
| `ansible_playbook_binary` | string | default `ansible-playbook` |

**Behaviour**

- `ValidateConfig` (L297-L435) `os.Stat`s the playbooks, password files, key file and var files at plan time, skipping unknown values. That skip is the fix for [#154](https://github.com/ansible/terraform-provider-ansible/issues/154) via [#155](https://github.com/ansible/terraform-provider-ansible/pull/155). It also checks that the `inventories` entries are valid JSON.
- `Invoke` (L437-L765):
  - `exec.CommandContext(ctx, binary, flags..., playbooks...)`, with no env and no working directory set.
  - Stdout is streamed through `TerraformUiWriter`, which flushes at most once per second as `resp.SendProgress("ansible-playbook: …")` events (L713-L734, L767-L802).
  - On a non-zero exit, the whole stdout and stderr go into one error diagnostic (L741-L764). That is the [#161](https://github.com/ansible/terraform-provider-ansible/issues/161) fix in [#167](https://github.com/ansible/terraform-provider-ansible/pull/167).
- **Nothing is persisted**, because actions have no state. There are no structured results: no per-host stats, no changed or failed counts, no job events.
- **Vault passwords must be files.** No `vault_password` string attribute exists, so an ephemeral password cannot be piped in without writing it to disk yourself.

### 1.6 `ansible_vault` / `ansible_vault_string` (data source + ephemeral, Framework)

Files: [`P/framework/vault_utils.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/vault_utils.go), [`ephemeral_vault.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/ephemeral_vault.go), [`ephemeral_vault_string.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/ephemeral_vault_string.go), [`data_vault.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/data_vault.go), [`data_vault_string.go`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/data_vault_string.go).

| Attribute | `ansible_vault` | `ansible_vault_string` | Sensitive |
|---|---|---|---|
| `vault_file` / `content` | required path / required ciphertext | | no |
| `vault_password` | optional, conflicts with `vault_password_file`, at least one of the two required | same | yes |
| `vault_password_file` | optional | same | yes |
| `vault_id` | optional | same | no |
| `yaml` / `plaintext` | computed | computed | yes |

Ephemeral schema: [`ephemeral_vault.go#L63-L105`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/ephemeral_vault.go#L63-L105).

**Invocation** ([`vault_utils.go#L23-L99`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/vault_utils.go#L23-L99))

- `ansible-vault view --vault-id id@pw file` or `--vault-password-file pw file`.
- `ansible-vault decrypt … --output=- -` with the ciphertext on **stdin**.
- Stdout and stderr are now separated (`cmd.Output()`).
- **An inline `vault_password` is written to `os.CreateTemp("", "ansible-vault-pass-*")` and removed by a deferred cleanup** (L77-L99). So even the "ephemeral" path puts the password on disk briefly.
- The binary name `ansible-vault` is hard-coded.

The data-source variants persist the plaintext to state. The ephemeral variants do not.

---

## 2. `cloud.terraform` inventory plugins: how they read state

### 2.1 `cloud.terraform.terraform_provider`, the consumer of `ansible_host` and `ansible_group`

File: [`C/plugins/inventory/terraform_provider.py`](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/inventory/terraform_provider.py).

**Options** ([L18-L52](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/inventory/terraform_provider.py#L18-L52))

- `project_path` (str or list)
- `state_file`
- `search_child_modules` (documented default `false`, but the code reads `cfg.get("search_child_modules", True)` at L189)
- `binary_path`

**How it reads state.** It runs **`terraform show -json [state_file]`** with `cwd=project_path`, via `subprocess.run` ([L196-L205](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/inventory/terraform_provider.py#L196-L205); [`C/plugins/module_utils/terraform_commands.py#L202-L225`](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/module_utils/terraform_commands.py#L202-L225); [`C/plugins/plugin_utils/common.py#L11-L17`](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/plugin_utils/common.py#L11-L17)). That requires:

- a `terraform` binary on the Ansible controller
- an **initialized** working directory
- backend credentials

Terraform's docs warn that `show -json` prints sensitive state values **in plain text** ([terraform show docs](https://developer.hashicorp.com/terraform/cli/commands/show)).

**What it reads.** It walks `values.root_module.resources`, or flattens child modules. It matches **only on `resource.type == "ansible_group"` / `"ansible_host"`**, with no check of the provider address ([L165-L180](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/inventory/terraform_provider.py#L165-L180)). From each it reads `name`, `groups`, `children` and `variables` ([`C/plugins/module_utils/models.py#L66-L80`](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/module_utils/models.py#L66-L80)). A duplicate host across projects raises `TerraformWarning` (L151-L155). Caching is not supported.

**Known breakage.** `process.get_bin_path("terraform", required=True)` (L194) fails on ansible-core 2.21.0 ([cloud.terraform#214](https://github.com/ansible-collections/cloud.terraform/issues/214); the reporter says [PR #109](https://github.com/ansible-collections/cloud.terraform/pull/109) fixes it). Other open issues:

- no workspace support ([#160](https://github.com/ansible-collections/cloud.terraform/issues/160))
- `project_path` is resolved relative to the working directory, not the inventory file ([#164](https://github.com/ansible-collections/cloud.terraform/issues/164))
- a relative `binary_path` breaks ([#212](https://github.com/ansible-collections/cloud.terraform/issues/212))

OpenTofu users set `binary_path: tofu` ([tpa#97 comment](https://github.com/ansible/terraform-provider-ansible/issues/97)).

### 2.2 `cloud.terraform.terraform_state`, cloud VM resources (not `ansible_*`)

File: [`C/plugins/inventory/terraform_state.py`](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/inventory/terraform_state.py).

**How it reads state** ([L666-L697](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/inventory/terraform_state.py#L666-L697))

1. Writes a throwaway `main.tf` that contains only a `backend "<type>" {}` (or `cloud {}`) block in a `TemporaryDirectory`.
2. Runs `terraform init -backend-config=…`.
3. Runs **`terraform state pull`**, so it reads the raw state JSON (v4) rather than `show -json`. It warns if the state version is not 4 (L529, L689-L694).

**What it reads**

- It keeps only resources whose `(provider address, type)` pairs are in `PROVIDERS_CONFIG`: `aws_instance`, the `azurerm_*_virtual_machine` types, and `google_compute_instance` ([L518-L528](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/inventory/terraform_state.py#L518-L528)).
- Users can add their own pairs through `provider_mapping` ([L545-L558](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/inventory/terraform_state.py#L545-L558)).
- It supports `constructed` (`compose`, `keyed_groups`) and `hostnames`.

This plugin **could consume our Docker provider's container resources directly** through `provider_mapping`, with no `ansible_host` involved.

### 2.3 What the bidirectional dependency implies for us

The loop is: provider writes state, then the collection shells out to `terraform` and reads it back.

1. **It inverts control and is not hermetic.** The Ansible process must be able to run Terraform against the same state, which means a `terraform` binary, an initialized directory and backend credentials. That is impossible from inside a sealed execution-environment container unless we put Terraform and credentials into the EE. It also races the apply: a playbook launched during an apply sees the *previous* state snapshot ([#75](https://github.com/ansible/terraform-provider-ansible/issues/75): "the playbook is not executed … when I rerun terraform apply, the ansible playbook is executed successfully").
   **Decision for us:** runs never depend on cloud.terraform. The provider renders inventory into the ansible-runner `private_data_dir/inventory/` itself (Lane 2 to confirm the layout).
2. **Type-name coupling is a free compatibility lever, and a collision.** Matching is by type string only (`ansible_host` / `ansible_group`) and does not check the provider source. If our provider's type name is `ansible`, our `ansible_host` and `ansible_group` would be picked up by `cloud.terraform.terraform_provider` **for free**, as long as we keep top-level `name`, `groups`, `children` and `variables` attributes. The flip side: a root module that uses both `ansible/ansible` and ours must alias one of them with a different local name and set `provider =` on each resource, because both claim the `ansible_` prefix. I did not test this.
3. **Secrets.** Anything the plugin can see is in state and, because of `show -json`, readable as plaintext. If our host or inventory connection secrets are **write-only attributes** (Terraform 1.11+, always `null` in state and plan, see [write-only docs](https://developer.hashicorp.com/terraform/plugin/framework/resources/write-only-arguments)), then the cloud.terraform view of the same hosts **will lack those secrets**. That is good. It means out-of-band runs must get credentials from vault or the EE instead. We should document this asymmetry.
4. **Schema drift.** `models.py` types `variables: Dict[str, str]`. Upstream's move to a `Dynamic` attribute works only because Python does not enforce the annotation. Any richer nested shape we invent (for example typed `connection {}` blocks) is invisible to the plugin unless we also mirror it into `variables`.
5. **`terraform_state` + `provider_mapping`** is the less invasive bridge for out-of-band users of our Docker containers. A Lane 3 or docs task could ship a sample `terraform_state.yml` mapping for the Docker provider's container type.

---

## 3. State bloat: `ansible_playbook_stdout` and the gRPC 4 MB limit

**The exact code path**

1. [`resource_playbook.go#L650-L652`](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L650-L652): `runAnsiblePlay.CombinedOutput()` buffers **all** stdout and stderr in memory, with no cap.
2. [L676](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L676): `data.Set("ansible_playbook_stdout", string(runAnsiblePlayOut))` copies it into a **non-sensitive computed attribute**.
3. The SDKv2 shim serialises the whole resource object into the `ApplyResourceChange` response, so the output goes into state.
4. On every later plan, Terraform sends that prior state to the provider in `UpgradeResourceState` and `ReadResource`. Once the raw state of one resource passes the gRPC receive limit, the call fails.

The report in [#54](https://github.com/ansible/terraform-provider-ansible/issues/54) shows exactly this: `plugin.(*GRPCProvider).UpgradeResourceState: rpc error: code = ResourceExhausted desc = grpc: received message larger than max (8028326 vs. 4194304)`. The only workaround offered there is deleting state.

**Amplifiers**

- `verbosity` up to 6 multiplies the output size (L87-L95).
- `replayable=true` (the default) re-runs on every apply and rewrites the blob each time.
- The output is not sensitive, so `-vvv` output that echoes connection variables (`ansible_ssh_pass`) is shown in plan and stored ([#137](https://github.com/ansible/terraform-provider-ansible/issues/137), [#132](https://github.com/ansible/terraform-provider-ansible/issues/132)).
- `args` repeats every extra var in clear text.

**Was the limit raised?**

- terraform-plugin-go v0.6.0 raised the provider-side gRPC send and receive limit to 256 MB ([plugin-go CHANGELOG 0.6.0](https://github.com/hashicorp/terraform-plugin-go/blob/main/CHANGELOG.md), [PR #139](https://github.com/hashicorp/terraform-plugin-go/pull/139)).
- At #54's time the provider was on **SDK v1** (`terraform-plugin-sdk v1.17.2` in [v1.1.0 go.mod](https://github.com/ansible/terraform-provider-ansible/blob/v1.1.0/go.mod)), which would not have that change.
- From v1.2.0 the provider uses SDKv2 with plugin-go v0.21.0 ([v1.2.0 go.mod](https://github.com/ansible/terraform-provider-ansible/blob/v1.2.0/go.mod)), and today plugin-go v0.31.0.
- **I don't know** whether Terraform core's gRPC *client* still caps what it receives from the provider at 4 MB. I could not find a primary source. The [HashiCorp support article](https://support.hashicorp.com/hc/en-us/articles/4803097239955-gRPC-message-larger-than-max-error) is undated in content and says the change "has not been adopted by the provider plugins yet".
- Either way, #54 is still **open**, the blob is still written to state on `main`, and two open PRs that try to address it ([#58](https://github.com/ansible/terraform-provider-ansible/pull/58), [#131](https://github.com/ansible/terraform-provider-ansible/pull/131)) have not been merged since 2023 and 2024.

**For us**

- **Nothing unbounded goes into state, ever.**
- The action returns progress events only.
- The run lineage lives on disk or in the EE lineage. It is read back by a data source that returns *bounded* summaries: stats per host, counts, a digest of the artifacts, and a path or URI to the full `job_events`.
- No stdout attribute exists anywhere.

The upstream action already follows this rule, because actions have no state.

---

## 4. Gap table: issues mapped to our primitives

Primitive names refer to section "Proposed provider primitives". Counts are from the GitHub REST API on 2026-11-04: comments and total reactions.

| # | Title (abridged) | State | Comments / reactions | Root cause as I read the code | Closed by (our primitive) |
|---|---|---|---|---|---|
| [77](https://github.com/ansible/terraform-provider-ansible/issues/77) | ansible_playbook always runs, or runs only once regardless of drift | open | 2 / 12 | `Read` calls `SetId("")` when `replayable` (`resource_playbook.go#L514-L517`), so it recreates on every plan. With `replayable=false`, nothing re-runs. There is no check-mode diff. | **action** `ansible_playbook_run` (explicit triggers) plus optional **data** `ansible_drift_check` (check-mode at plan feeding `terraform_data.triggers_replace`), see Lane 4 Q3 |
| [81](https://github.com/ansible/terraform-provider-ansible/issues/81) | recreated every time with replayable=true | closed (dup of 77) | 2 / 0 | same | same |
| [31](https://github.com/ansible/terraform-provider-ansible/issues/31) | Playbook args don't change when updating | open | 4 / 4 | `args` is computed only in Create (L344-L470). Update reuses the stored `args` (L573), so new extra vars are ignored unless the resource is recreated. | **action** (config evaluated fresh at each invoke) |
| [98](https://github.com/ansible/terraform-provider-ansible/issues/98) | can't handle extra_vars changing ("inconsistent final plan") | open | 4 / 1 | SDKv2 legacy type system plus unknown values at plan. Later reports also hit `ansible_host.variables`. | **resource** `ansible_host`/`ansible_inventory` on the framework, with correct unknown handling; **action** for runs |
| [130](https://github.com/ansible/terraform-provider-ansible/issues/130) | Changing ssh key path should not invalidate the playbook | open | 0 / 0 | Every attribute change triggers Update, which re-runs. Connection details are mixed with desired state. | **action** (no state) plus **write-only** connection attributes on `ansible_inventory` |
| [54](https://github.com/ansible/terraform-provider-ansible/issues/54) | gRPC "message larger than max" | open | 3 / 0 | §3: `CombinedOutput` goes into `ansible_playbook_stdout` in state. | **action** plus **data** `ansible_run` (bounded summary from the lineage) |
| [137](https://github.com/ansible/terraform-provider-ansible/issues/137) | Provider prints sensitive data like ansible_ssh_pass | open | 0 / 0 | Stdout and `args` are not sensitive. Verbose output echoes vars. | **ephemeral** `ansible_vault`, **write-only** connection secrets, no stdout in state |
| [132](https://github.com/ansible/terraform-provider-ansible/issues/132) | Support secret variables | open | 0 / 2 | `extra_vars` is `map(string)` and not sensitive (L142-L148). The action's `extra_vars` is not sensitive either (L125-L130). | **action** `extra_vars` (dynamic) plus separate `secret_vars` (sensitive, accepts ephemeral values) passed through a runner `env/extravars` file (Lane 2) |
| [34](https://github.com/ansible/terraform-provider-ansible/issues/34) | ansible_host without private key files | open | 8 / 3 | Every credential is a file path: `private_key_file`, `*_password_file`. Nothing is in-memory. | **ephemeral** `ansible_ssh_key` / **write-only** `connection.private_key` piped into ansible-runner `env/ssh_key` (Lane 2 to confirm) |
| [107](https://github.com/ansible/terraform-provider-ansible/issues/107) / [134](https://github.com/ansible/terraform-provider-ansible/issues/134) | Vault paths stored in state / path handling | open / open | 1 / 2, 3 / 0 | The legacy `ansible_vault` resource puts the ID, paths and plaintext in state (`resource_vault.go#L88`, L172). | **ephemeral** `ansible_vault` (upstream did this in v1.5.0 too) |
| [136](https://github.com/ansible/terraform-provider-ansible/issues/136) | vault `.yaml` includes stderr | open | 0 / 1 | `CombinedOutput` (`resource_vault.go#L163`). Fixed in the framework variants (`Output()`), but not in the legacy resource. | **ephemeral** `ansible_vault` (in-process decrypt or a runner call, never merged streams) |
| [88](https://github.com/ansible/terraform-provider-ansible/issues/88) | Encrypt only strings | open | 0 / 0 | No encrypt primitive exists. Upstream added decrypt-only `vault_string`. | **ephemeral** `ansible_vault_string` (decrypt); maybe a function `vault_encrypt_string` (Lane 4) |
| [20](https://github.com/ansible/terraform-provider-ansible/issues/20) | Specific error if the vault file isn't found | open | 0 / 1 | No pre-validation in the legacy resource. | **ephemeral** with `ValidateConfig` |
| [37](https://github.com/ansible/terraform-provider-ansible/issues/37), [94](https://github.com/ansible/terraform-provider-ansible/issues/94), [147](https://github.com/ansible/terraform-provider-ansible/issues/147) | Playbook ignores `ansible_host`/`ansible_group` vars; temp inventory empty | open, open, closed (as "expected") | 8 / 0, 11 / 0, 2 / 0 | `BuildPlaybookInventory` writes only `[group]\nname` (`utils.go#L59-L134`). Host and group resources are never read by the provider; they are for cloud.terraform only. A maintainer's workaround suggests `extra_vars { inventory_file = … }` ([#37](https://github.com/ansible/terraform-provider-ansible/issues/37)), but the legacy code only ever passes `-i <tempfile>` (L634), so I see no code path by which that adds an inventory source. | **resource** `ansible_inventory` (first-class, wired into **action** `inventory = ansible_inventory.x.id`); `ansible_host`/`ansible_group` feed it |
| [19](https://github.com/ansible/terraform-provider-ansible/issues/19), [56](https://github.com/ansible/terraform-provider-ansible/issues/56) | Multiple hosts per playbook | open, open | 7 / 3, 6 / 5 | `name` is a single required string, so "hostname" is a single host. PRs #58 and #131 split it on commas and are unmerged. | **action** takes an inventory, not a host |
| [141](https://github.com/ansible/terraform-provider-ansible/issues/141) | Allow hosts in ansible_group | open | 14 / 0 | Membership exists only on the host side (`groups`), so there is two-sided truth. A maintainer wants to deprecate `ansible_host.groups`. | **resource** `ansible_group_membership` (or `hosts` on the group); single source of truth in `ansible_inventory` |
| [138](https://github.com/ansible/terraform-provider-ansible/issues/138) | Specify an inventory file | open | 0 / 5 | No `-i` passthrough in the legacy resource. The action now has `inventory_files`. | **action** `inventory_sources` (file, plugin YAML or rendered inventory) |
| [30](https://github.com/ansible/terraform-provider-ansible/issues/30) | localhost tricky | open | 3 / 1 | The temp INI lists `localhost` explicitly, so implicit-localhost `ansible_connection=local` is lost. | **resource** `ansible_inventory` with explicit `connection = "local"`; execution target `local` |
| [33](https://github.com/ansible/terraform-provider-ansible/issues/33), [145](https://github.com/ansible/terraform-provider-ansible/issues/145), [64](https://github.com/ansible/terraform-provider-ansible/issues/64) | Unclear execution model / "what's the point" / docs | open | 11 / 7, 2 / 8, 5 / 9 | `name` is overloaded. Host and group resources don't feed the runner. | Docs plus composition: **resource** inventory, then **action** run, then **data** run result |
| [69](https://github.com/ansible/terraform-provider-ansible/issues/69), [133](https://github.com/ansible/terraform-provider-ansible/issues/133) | ansible.cfg info / ANSIBLE_CONFIG via extra_vars doesn't work | open, open | 1 / 3, 1 / 0 | No env or config passthrough at all. `exec.Command` inherits the environment, and setting `ANSIBLE_CONFIG` as an extra var is meaningless. | **action** `env` map plus `ansible_cfg` content; runner `env/envvars`, `env/settings` (Lane 2); content-source primitive carries `ansible.cfg` |
| [70](https://github.com/ansible/terraform-provider-ansible/issues/70) | Show the final command | open | 1 / 1 | `args` has no binary. | **data** `ansible_run` exposes `command` / runner `args` (bounded) |
| [39](https://github.com/ansible/terraform-provider-ansible/issues/39), [48](https://github.com/ansible/terraform-provider-ansible/issues/48), [101](https://github.com/ansible/terraform-provider-ansible/issues/101), [43](https://github.com/ansible/terraform-provider-ansible/issues/43), [32](https://github.com/ansible/terraform-provider-ansible/issues/32), [161](https://github.com/ansible/terraform-provider-ansible/issues/161), [55](https://github.com/ansible/terraform-provider-ansible/issues/55) | Errors not surfaced, "Empty Summary", log output | mixed | 9 / 6 … | Legacy code puts the whole output in the diagnostic `Summary` and puts `"ansible-playbook"` in `Detail` (L657-L670), which produces the "Empty Summary" bug when output is empty. The action streams text and puts stdout and stderr into one error. | **action** builds diagnostics from **job_events** (failed task, host, msg) per host; artifacts directory path in the diagnostic |
| [76](https://github.com/ansible/terraform-provider-ansible/issues/76) | Set the playbook timeout | closed | 2 / 0 | `timeouts.create` exists (60 minutes). Update, where a real re-run happens, gets the SDK default of 20 minutes ([SDKv2 timeouts](https://developer.hashicorp.com/terraform/plugin/sdkv2/resources/retries-and-customizable-timeouts)). The action has **no** run timeout, only `--timeout` for connections. | **action** `timeout` (overall, enforced via runner `--timeout` / context) plus `idle_timeout`; Lane 4 on whether core imposes an action deadline |
| [123](https://github.com/ansible/terraform-provider-ansible/issues/123), [21](https://github.com/ansible/terraform-provider-ansible/issues/21), [75](https://github.com/ansible/terraform-provider-ansible/issues/75) | SSH not ready / race with hypervisor / first apply empty inventory | closed, open, open | 2 / 0, 2 / 0, 1 / 0 | No wait-for-connection. Inventory read from stale state by cloud.terraform. | **action** `wait_for_connection` pre-step (runner ad-hoc `ansible.builtin.wait_for_connection`); inventory rendered in-provider, not from state |
| [41](https://github.com/ansible/terraform-provider-ansible/issues/41), [135](https://github.com/ansible/terraform-provider-ansible/issues/135), [61](https://github.com/ansible/terraform-provider-ansible/issues/61), [59](https://github.com/ansible/terraform-provider-ansible/issues/59) | Collections / roles / galaxy | closed, open, open (9 reactions), open | … | No content management. Everything must be pre-installed on the controller. | **resource/data** `ansible_content` (local, git, galaxy, tarball); **resource** `ansible_execution_environment` (emits ansible-builder v3 context; Docker builds) |
| [96](https://github.com/ansible/terraform-provider-ansible/issues/96), [49](https://github.com/ansible/terraform-provider-ansible/issues/49), [128](https://github.com/ansible/terraform-provider-ansible/issues/128), [62](https://github.com/ansible/terraform-provider-ansible/issues/62) | Complex extra_vars / variables | open, closed, closed, closed | 0 / 7, 2 / 12, … | `extra_vars` is `map(string)`. Host and group variables became dynamic in v1.4.0, but action and inventory `vars` are still `map(string)`. | **action** `extra_vars` dynamic, serialized to runner `env/extravars` (JSON/YAML), never `-e k=v` |
| [124](https://github.com/ansible/terraform-provider-ansible/issues/124) | Playbook fails since 1.3.0 | open | 1 / 1 | PR #57 wraps values as `k='v'` (L466). Values containing quotes or spaces (for example `ssh_common_args`) get re-tokenised by Ansible's k=v parser. Not reproduced by me. The action uses unquoted `k=v` (L566), which splits on spaces. | **action** via an extravars file (no argv quoting) |
| [97](https://github.com/ansible/terraform-provider-ansible/issues/97), [112](https://github.com/ansible/terraform-provider-ansible/issues/112) | OpenTofu support / GPG key | open | 3 / 12, 0 / 6 | A packaging and registry concern. cloud.terraform hard-codes the `terraform` binary unless `binary_path` is set. | Release engineering: publish to the OpenTofu registry; no runtime dependence on the TF binary |
| [53](https://github.com/ansible/terraform-provider-ansible/issues/53), [66](https://github.com/ansible/terraform-provider-ansible/issues/66) | Root resource present, then absent | open, closed | 3 / 4, 4 / 0 | SDKv2 `SetId(name)` with an empty name. | **resource** with `stringvalidator.LengthAtLeast(1)` |
| [52](https://github.com/ansible/terraform-provider-ansible/issues/52) | Empty inventory with modules | closed | 6 / 6 | cloud.terraform did not flatten child modules (fixed in 2.0.0). | N/A for us (no state round-trip); keep `search_child_modules` working if compatible |
| [73](https://github.com/ansible/terraform-provider-ansible/issues/73), [38](https://github.com/ansible/terraform-provider-ansible/issues/38), [17](https://github.com/ansible/terraform-provider-ansible/issues/17), [44](https://github.com/ansible/terraform-provider-ansible/issues/44) | Temp inventory leaks, race, not written, invalid | closed | 7 / 11 … | Shared `os.TempDir()` with `.inventory-*` names and glob cleanup (`GetAllInventories`, still present at `utils.go#L150-L175` but unused). | **action** per-run `private_data_dir` (unique, kept or removed according to a retention policy) |
| [104](https://github.com/ansible/terraform-provider-ansible/issues/104) | Windows WinRM support?? | closed | 1 / 0 | The user ran from WSL. The provider has no Windows awareness. Releases include `windows/*` builds (`.goreleaser.yml`), but Ansible itself is not supported natively on a Windows control node ([Ansible install guide](https://docs.ansible.com/ansible/latest/installation_guide/intro_installation.html): "Windows without WSL is not natively supported as a control node"). CI is ubuntu-only ([workflows](https://github.com/ansible/terraform-provider-ansible/tree/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/.github/workflows)). | **execution target `container`** (Docker Desktop or WSL engine) is the Windows-controller story; `ansible_inventory` typed `winrm`/`psrp` connection blocks (Lane 3) |
| [121](https://github.com/ansible/terraform-provider-ansible/issues/121) | StrictHostKeyChecking docs | open | 1 / 1 | No known_hosts management. | **action** `known_hosts` (write-only content) or inventory `host_key` |
| [42](https://github.com/ansible/terraform-provider-ansible/issues/42) | Become password | open | 2 / 0 | Legacy: none. Action: a file only. | write-only `become_password` passed through runner `env/passwords` (Lane 2) |
| [160](https://github.com/ansible/terraform-provider-ansible/issues/160) | Custom per-host vars in `ansible_inventory` | closed | 7 / 0 | Fixed by #166 (`vars` map(string)). | **resource** `ansible_inventory` host `variables` dynamic |
| [154](https://github.com/ansible/terraform-provider-ansible/issues/154) | Action rejects variable in playbooks | closed | 1 / 2 | `ValidateConfig` stat'd unknown values (fixed by #155). | Our `ValidateConfig` must skip unknowns (lesson) |
| (none filed) | **Destroy-time playbooks** | – | – | Legacy `Delete` is a no-op (L728-L732). The action has no destroy trigger. | **action** with destroy-time trigger, *if Terraform 1.14 supports it* (Lane 4 Q2); otherwise a resource `ansible_lifecycle_hook` with `on_destroy` running via the same runner core |
| (none filed) | **Run results consumable by downstream resources** | – | – | The action returns nothing; the legacy resource returns only stdout. | **data** `ansible_run` / **list** `ansible_runs` reading the lineage |

Issues I skimmed and judged to be support questions, packaging, or duplicates: #28, #29, #47, #65, #80, #90, #93, #95, #99, #103, #108, #118, #122, #125, #126, #127, #139, #143, #144, #148, #165.

---

## What I found

- The official provider is now **SDKv2 + Framework muxed on protocol 5**, with plugin-framework v1.19.0, SDKv2 v2.40.1 and plugin-go v0.31.0 ([main.go](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/main.go#L19-L39), [go.mod](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/go.mod), [manifest](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/terraform-registry-manifest.json)).
- It already ships an **action `ansible_playbook_run`** (v1.4.0, 2026-03-03), an **`ansible_inventory` data source**, and **ephemeral `ansible_vault`/`ansible_vault_string`** (v1.5.0, 2026-06-17) ([CHANGELOG](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/CHANGELOG.rst), [releases](https://github.com/ansible/terraform-provider-ansible/releases)). Our action-plus-ephemeral thesis is not unique any more. Our differentiation is runner, EE, containers, lineage, Windows, destroy-time and structured results.
- The upstream action is `exec.CommandContext("ansible-playbook", …)`:
  - stdout is streamed as progress events at most once per second
  - no env or working directory is set
  - there are no structured results and no run timeout
  - vault, become and connection passwords are file-path only ([action_playbook_run.go#L437-L765](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/action_playbook_run.go#L437-L765)).
- Action `extra_vars` are `map(string)` passed as unquoted `-e k=v` ([L559-L567](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/action_playbook_run.go#L559-L567)). Legacy ones are `-e k='v'` ([resource_playbook.go#L466](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L466)).
- The action writes each JSON inventory to `os.TempDir()/action_ansible_playbook_run_inventory_*.json` and defers removal ([L597-L635](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/action_playbook_run.go#L597-L635)).
- Legacy `ansible_playbook`:
  - replays by calling `SetId("")` in Read ([L500-L520](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L500-L520))
  - computes `args` only at Create, which explains #31 ([L344-L470](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L344-L470))
  - writes an INI with only `[group]\nname` into `os.TempDir()` ([utils.go#L59-L134](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/providerutils/utils.go#L59-L134))
  - stores the full combined output in a non-sensitive `ansible_playbook_stdout` ([L650-L676](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L650-L676))
  - does nothing on destroy ([L728-L732](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L728-L732))
  - has a create timeout of 60 minutes ([L19, L210-L212](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L210-L212)); the SDK default of 20 minutes applies elsewhere ([SDKv2 docs](https://developer.hashicorp.com/terraform/plugin/sdkv2/resources/retries-and-customizable-timeouts)).
- `ansible_playbook_stderr` holds only `err.Error()`, not stderr ([L672, L686](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_playbook.go#L686)).
- The state-bloat failure appears in [#54](https://github.com/ansible/terraform-provider-ansible/issues/54) as `UpgradeResourceState … received message larger than max (8028326 vs. 4194304)`. plugin-go raised its server limit to 256 MB in v0.6.0 ([CHANGELOG](https://github.com/hashicorp/terraform-plugin-go/blob/main/CHANGELOG.md)). The provider used SDK v1 (`terraform-plugin-sdk v1.17.2`) until v1.2.0 ([v1.1.0 go.mod](https://github.com/ansible/terraform-provider-ansible/blob/v1.1.0/go.mod)).
- `ansible_host`/`ansible_group` are framework no-ops (empty Read and Delete) that exist only to be read by cloud.terraform ([resource_host.go](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/resource_host.go#L36-L99)).
- The legacy `ansible_vault` resource stores decrypted `yaml` in state and merges stderr into it ([resource_vault.go#L161-L172](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/provider/resource_vault.go#L161-L172)). The ephemeral variant still writes an inline password to a temp file ([vault_utils.go#L77-L99](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/vault_utils.go#L77-L99)).
- The `ansible_inventory` data source persists `ansible_password` and `ansible_become_password` in state (sensitive, not ephemeral) and supports only three group levels ([data_inventory.go#L54, L313-L499](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/framework/data_inventory.go#L313-L499)).
- `cloud.terraform.terraform_provider` runs `terraform show -json` in `project_path` and matches only on the type strings `ansible_host` and `ansible_group`, with no provider-address check ([terraform_provider.py#L165-L205](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/inventory/terraform_provider.py#L165-L205)). `show -json` prints sensitive values in plain text ([docs](https://developer.hashicorp.com/terraform/cli/commands/show)).
- `cloud.terraform.terraform_state` writes a temporary backend-only `main.tf`, runs `init` and `state pull`, and filters on an allow-list of (provider, type) pairs that `provider_mapping` can extend ([terraform_state.py#L518-L558, L666-L697](https://github.com/ansible-collections/cloud.terraform/blob/e3bc5e9be700a763b123c8cf256ae97e789a61a6/plugins/inventory/terraform_state.py#L666-L697)).
- `terraform_provider` breaks on ansible-core 2.21.0 because of `get_bin_path(required=True)` ([cloud.terraform#214](https://github.com/ansible-collections/cloud.terraform/issues/214)).
- Write-only attributes (Terraform 1.11+) are always `null` in plan and state ([framework docs](https://developer.hashicorp.com/terraform/plugin/framework/resources/write-only-arguments)), so cloud.terraform would never see them.
- Ansible does not natively support a Windows control node without WSL ([install guide](https://docs.ansible.com/ansible/latest/installation_guide/intro_installation.html)). Upstream builds Windows binaries ([.goreleaser.yml](https://github.com/ansible/terraform-provider-ansible/blob/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/.goreleaser.yml)), but CI runs only on `ubuntu-latest` ([workflows](https://github.com/ansible/terraform-provider-ansible/tree/66d5ca6172873fd6b53a7413da6d6e01fb6bd069/.github/workflows)).
- The top-reacted issues are [#97](https://github.com/ansible/terraform-provider-ansible/issues/97) (OpenTofu, 12), [#49](https://github.com/ansible/terraform-provider-ansible/issues/49) (complex vars, 12), [#77](https://github.com/ansible/terraform-provider-ansible/issues/77) (replay/drift, 12), [#73](https://github.com/ansible/terraform-provider-ansible/issues/73) (temp inventory leak, 11), [#64](https://github.com/ansible/terraform-provider-ansible/issues/64) (docs, 9) and [#61](https://github.com/ansible/terraform-provider-ansible/issues/61) (galaxy, 9). The most-commented is [#141](https://github.com/ansible/terraform-provider-ansible/issues/141) (14).
- Open PRs: [#58](https://github.com/ansible/terraform-provider-ansible/pull/58) and [#131](https://github.com/ansible/terraform-provider-ansible/pull/131) (multi-host / logs / SDK, stale since 2023/2024), [#129](https://github.com/ansible/terraform-provider-ansible/pull/129) (docs), [#46](https://github.com/ansible/terraform-provider-ansible/pull/46) (example).

## How far I got / what I could not verify

- **Read in full:** every Go source file of the official provider at `66d5ca6`, both cloud.terraform inventory plugins, and the relevant `module_utils`.
- **Issues:** listed all 166 issues and PRs. Read the body and recent comments of about 60 of them, prioritised by reactions, comments and the requested topics.
- **Not done:**
  - I did **not** build or run either provider, and did not reproduce any issue. Root causes are from code reading.
  - #124's quoting root cause is my inference; I did not reproduce it.
  - I don't know whether Terraform core's gRPC client still enforces 4 MB on provider responses today. I found no primary source. The provider-side 256 MB limit is documented.
  - I did not read issue comments beyond the first and last few for long threads (#141, #94, #33). Nuance may be missing.
  - I did not verify the registry-rendered docs page by page. I used the repo `docs/` (generated by tfplugindocs) as the source of truth for registry content.
  - I did not open closed PRs other than via the changelog (#57, #146, #155, #156, #166, #167).
  - I did not check whether `cloud.terraform` PR #109 is merged or released. The issue reporter claims it fixes #214.
  - I did not determine the effective value of `search_child_modules` when it is unset. The documented default is false; the code fallback is True.
  - The "type-name collision / free compatibility" claim (§2.3.2) is from reading the plugin code, not from a test.
  - Windows: I found exactly one Windows issue (#104), and it was user error under WSL. There is no evidence upstream has ever tested a Windows controller.

## Needs from other lanes

1. **Lane 4:** In Terraform 1.14, which `action_trigger` events exist? Specifically, is there a destroy-time event (`before_destroy`/`after_destroy`)? If not, destroy-time playbooks need a resource whose `Delete` runs the shared runner core. *Assumption:* no destroy event in 1.14, so we keep a fallback resource `ansible_lifecycle_hook`.
2. **Lane 4:** Does Terraform core impose a deadline on action `Invoke`, and can the provider declare a timeout? Can progress events carry structured data, or only `Message`? *Assumption:* no core deadline; text-only progress; we enforce our own `timeout`.
3. **Lane 4:** Can a data source safely run during plan (check-mode drift probe) and feed `terraform_data.triggers_replace` → `action_trigger`? Are there constraints on data sources with side effects or long run times during plan? *Assumption:* allowed, but opt-in only.
4. **Lane 4:** Can action config attributes accept ephemeral values (for example `ephemeral.ansible_vault.x.yaml`) without a write-only declaration? Upstream's action has no password-string attribute, so this is untested there. *Assumption:* yes, action config is never persisted.
5. **Lane 4:** For list resources, what is the minimum Terraform and framework version, and can a list resource be backed by a local lineage directory rather than a remote API? *Assumption:* Terraform 1.14 / framework ≥1.17 `list` blocks work for a local backing store.
6. **Lane 2:** Confirm the ansible-runner `private_data_dir` layout for secrets (`env/passwords`, `env/ssh_key`, `env/extravars`, `env/envvars`, `env/settings`) and whether `env/ssh_key` supports multiple keys. That decides whether write-only secrets need any temp files.
7. **Lane 2:** Does ansible-runner `--timeout` / `idle_timeout` apply in container (`process_isolation`) mode and in receptor mode? *Assumption:* yes for local and container; unknown for receptor.
8. **Lane 2:** What is the cheapest bounded summary from `job_events` (the `playbook_on_stats` event) to expose in a data source without reading all events?
9. **Lane 3:** Which typed connection blocks should `ansible_inventory` have for Windows targets (winrm vs psrp: transport, cert validation, Kerberos)? Upstream has none.
10. **Lane 3:** Confirm that the Windows-controller path is "container target only" (Docker Desktop or WSL engine). Is there any supported native ansible-core-on-Windows story as of 2026? *Assumption:* none; `local` execution target is disabled on Windows hosts.
11. **Lane 5:** Does marshallford's provider keep `ansible_host`/`ansible_group` type-name compatibility with cloud.terraform, and how does it surface run results (state vs lineage)? I want to avoid re-deriving their bounded-output design.
12. **Lane 5:** How did marshallford solve #34 (in-memory SSH keys)? A comment in [#34](https://github.com/ansible/terraform-provider-ansible/issues/34) by marshallford says it relies on `exec.Command`.

## Proposed provider primitives from this lane

| Primitive | Kind | Purpose | Key attributes |
|---|---|---|---|
| `ansible_host` | resource | Host record. Keep upstream-compatible top-level shape so cloud.terraform keeps working. | `name` (non-empty), `groups`, `variables` (dynamic), `connection {}` typed block (ssh/winrm/psrp/local/docker), write-only `password`, `private_key`, `become_password` |
| `ansible_group` | resource | Group record, compatible shape. | `name`, `children`, `variables` (dynamic) |
| `ansible_group_membership` | resource | Single-sided membership (#141). | `group`, `hosts` (set) |
| `ansible_inventory` | resource | Materialized inventory: rendered from hosts and groups or inline, emitted as a runner `inventory/` dir. Unknown-safe. | `hosts`/`groups` refs or inline nested, `sources` (extra files or plugin YAML), computed `id`, `digest`; write-only secrets kept out of `rendered` |
| `ansible_vault` | ephemeral | Decrypt a vault file in memory. | `vault_file`, `password` (ephemeral input), `vault_id`, out `yaml`, `data` (dynamic) |
| `ansible_vault_string` | ephemeral | Decrypt an inline `$ANSIBLE_VAULT` string. | `content`, `password`, `vault_id`, out `plaintext` |
| `ansible_content` | resource (or data) | Content source (local/git/galaxy/tarball), pinned and digested. | `source {type, uri, ref}`, `requirements`, computed `digest`, `path` |
| `ansible_execution_environment` | resource | Emits an ansible-builder v3 `execution-environment.yml` plus Containerfile plus build context for the Docker provider to build. | `base_image`, `collections`, `python`, `system`, `powershell_modules` (extension), out `context_dir`, `containerfile`, `digest` |
| `ansible_playbook_run` | action | Run a playbook via ansible-runner against an execution target. | `content`, `playbook`, `inventory`, `target {local|container|receptor}`, `image` (from Docker provider), `extra_vars` (dynamic), `secret_vars` (ephemeral-accepting), `env`, `ansible_cfg`, `limit`, `tags`, `check`, `diff`, `timeout`, `wait_for_connection`, `lineage_dir`, `run_id` |
| `ansible_drift_check` | data | Opt-in check-mode probe at plan; output feeds triggers (#77). | same targeting as the action, out `changed_hosts`, `changed_count`, `digest` |
| `ansible_run` | data | Bounded summary of a past run read back from the lineage/artifacts (#54, #70). | `run_id` or `lineage_dir`, out `status`, `rc`, `stats` per host, `failed_tasks` (bounded), `artifacts_path`, `command` |
| `ansible_runs` | list | Enumerate lineage entries (genealogy) for query and import. | filters: `playbook`, `inventory`, `since`, `status` |
| `ansible_lifecycle_hook` | resource | Fallback only if Terraform 1.14 lacks destroy-time action triggers: runs a playbook in `Delete`. | `on_destroy {playbook, …}`, shared runner config |

## Dependency order

1. **Shared runner core** (Go package, not a primitive): renders `private_data_dir`, invokes ansible-runner, parses `job_events`, writes and reads the lineage. Everything below depends on it.
2. `ansible_vault`, `ansible_vault_string` (ephemeral): no dependencies. They are inputs to everything secret.
3. `ansible_host`, `ansible_group`, then `ansible_group_membership`, then `ansible_inventory`: inventory consumes the others.
4. `ansible_content` is independent of inventory. It is needed by the EE and by runs.
5. `ansible_execution_environment` depends on `ansible_content` (collections and requirements). **Docker provider dependency:** its output `context_dir`/`containerfile` is consumed by the Docker provider's image build and push resource. The resulting image reference flows back into the action's `target.image`.
6. `ansible_playbook_run` (action) depends on inventory, content, optionally ephemeral vault, and, for `target = container`, **an image built by the Docker provider** and a container runtime. The Docker provider also supplies target containers and hosts whose addresses feed `ansible_host.connection`.
7. `ansible_run` (data) and `ansible_runs` (list) depend on the lineage written by step 6 and by the base-EE lineage plugin. The EE image itself is built by the **Docker provider**.
8. `ansible_drift_check` (data) depends on the same core as step 6, plus Lane 4's confirmation that plan-time execution is acceptable.
9. `ansible_lifecycle_hook` (resource), only if Lane 4 says destroy-time action triggers are missing. It reuses step 1.
