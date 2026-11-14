# Lane 5: Teardown of `marshallford/terraform-provider-ansible`

Research date: 2026-11-04. Read-only clone of `main` at commit
[`a80c3be`](https://github.com/marshallford/terraform-provider-ansible/commit/a80c3be00d49bcd5b7ae569584da552b901a1712)
(2026-08-06). The latest **release** is
[`v0.38.0`](https://github.com/marshallford/terraform-provider-ansible/releases/tag/v0.38.0)
(2026-07-12). Five refactor PRs (#111 to #115) landed on `main` after v0.38.0 and are not
released yet. Where the two differ, and the difference matters (the Windows path bug), both
are cited.

Permalink prefixes used below:

- `M/` = `https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/`
- `R/` = `https://github.com/marshallford/terraform-provider-ansible/blob/v0.38.0/`

Every `M/...` or `R/...` reference is a clickable URL once you substitute the prefix. Each
section also gives full URLs for the key claims.

---

## 1. Inventory of primitives (as of `main` a80c3be / v0.38.0)

Registration is in [`M/internal/provider/provider.go#L115-L144`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/provider.go#L115-L144).

| Kind | Name | Notes |
|---|---|---|
| resource | `ansible_navigator_run` | Runs on Create/Update, and on Delete if `run_on_destroy` is set. `Read` is a no-op. |
| data source | `ansible_navigator_run` | Runs during the read (plan time, unless inputs are unknown). |
| ephemeral resource | `ansible_navigator_run` | Runs on `Open`. There is no `Renew` or `Close`. |
| action | `ansible_navigator_run` | Added in PR #101 (closes [issue #100](https://github.com/marshallford/terraform-provider-ansible/issues/100)). It streams stdout as a progress event. |
| function | `ssh_args(accept_new bool) string` | Returns `-o StrictHostKeyChecking=yes or accept-new -o UserKnownHostsFile={{ ansible_ssh_known_hosts_file }}`. See [`M/pkg/ansible/ssh.go#L46-L54`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/ssh.go#L46-L54). |
| function | `ssh_known_host(public_key string, addresses ...string) string` | Uses `knownhosts.Line`. See [`M/pkg/ansible/ssh.go#L33-L44`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/ssh.go#L33-L44). |
| list resource | none | |

The provider schema has two attributes ([`M/internal/provider/provider.go#L46-L65`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/provider.go#L46-L65)):

- `base_run_directory`: optional string. It defaults to Go's `os.TempDir()`. The description only describes Unix behaviour.
- `persist_run_directory`: optional bool, default `false`. The description is inverted: it reads "Remove run directory..." but the setting means *keep* the directory.

An unknown value for either attribute is a hard error, as is a base directory that does not exist ([`M/internal/provider/provider.go#L77-L113`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/provider.go#L77-L113)).

Build stack, from [`M/go.mod`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/go.mod):

- Go 1.26, terraform-plugin-framework **v1.19.0**, framework-timeouts v0.7.0, jsontypes v0.2.0.
- `itchyny/gojq` v0.12.19 for jq.
- `containers/image/v5` v5.36.2, used only to validate image names.
- `golang.org/x/crypto`.

The README support matrix says Terraform >= 1.13.0 and ansible-navigator >= 26.1.2 ([`M/README.md#L66-L76`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/README.md#L66-L76)). CI tests Terraform 1.13, 1.14 and 1.15 on `ubuntu-latest` only ([`M/.github/workflows/ci.yml`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/.github/workflows/ci.yml)).

---

## 2. Full schema

The schema is built once by `navigatorRunAttributes(target surface)` and then converted for each
surface ([`M/internal/provider/navigator_run_schema.go#L68-L180`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_schema.go#L68-L180)).
The surface switches change only three things ([`M/internal/provider/provider_utils.go#L103-L133`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/provider_utils.go#L103-L133)):

- **Action:** no `Computed`, no `Default`, and no `Sensitive`. That means `private_keys[].data` is *not sensitive* on the action.
- **Resource only:** `run_on_destroy`, `destroy_playbook`, `triggers`, and resource `timeouts` (create/update/delete).
- **Everything except the action:** `artifact_queries`, `id`, `command`.

**No attribute anywhere is `WriteOnly`.** The only `Sensitive` attribute is
`ansible_options.private_keys[].data` (`grep` result; [`M/internal/provider/navigator_run_schema.go#L374-L382`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_schema.go#L374-L382)).

Defaults are defined in [`M/internal/provider/run.go#L20-L37`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/run.go#L20-L37).

### 2.1 Common attributes (resource, data, ephemeral, action)

In the table, Req = required, Opt = optional, Comp = computed. The action has the same
attributes with `Computed` and `Default` stripped. Defaults are then applied in code by
`SetDefaults` ([`M/internal/provider/navigator_run_common.go#L25-L79`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_common.go#L25-L79)).

| Attribute | Type | Req/Opt/Comp | Default | Validation / notes |
|---|---|---|---|---|
| `playbook` | string | Req | none | Length ≥ 1, must be valid YAML. Written to `<run>/playbook.yaml`. |
| `inventory` | string | Req | none | Length ≥ 1. Any inventory format. Written to `<run>/inventories/terraform`. The path is exported as `ANSIBLE_TF_INVENTORY`. |
| `working_directory` | string | Opt+Comp | `"."` | Becomes the cwd of `ansible-navigator`, which is how `ansible.cfg`, `roles/` and so on are found. |
| `ansible_navigator_binary` | string | Opt | `$PATH` lookup | Absolutised. Preflight runs `--version` and checks that the output starts with `ansible-navigator`. |
| `timezone` | string | Opt+Comp | `"UTC"` | IANA name or `local`. Maps to navigator `time-zone`. |
| `execution_environment` | object | Opt+Comp | object default | See 2.2. |
| `ansible_options` | object | Opt+Comp | object default | See 2.3. |
| `artifact_queries` | map(object) | Opt (not on action) | none | `{ jq_filter: string (Req, gojq-parsed), results: list(jsontypes.Normalized) (Comp) }`. `results` is **not sensitive**, see [issue #116](https://github.com/marshallford/terraform-provider-ansible/issues/116). There is a TODO to make it dynamic ([`M/internal/provider/navigator_run_schema.go#L386-L411`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_schema.go#L386-L411)). |
| `id` | string | Comp (not on action) | UUID v4 | `UseStateForUnknown`. |
| `command` | string | Comp (not on action) | none | Generated command line, kept "for troubleshooting". It is stored in state. |
| `timeouts` | block | Opt | 10 min for every operation | Resource: create/update/delete. Data: read. Ephemeral: open. Action: invoke. A 5 s overhead is added to the Go context timeout. The value is also written to ansible-runner `timeout` ([`M/internal/provider/navigator_run_resource.go#L222-L243`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L222-L243), [`M/pkg/ansible/navigator/settings.go#L217-L219`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/settings.go#L217-L219)). |

### 2.2 `execution_environment` (nested object)

Defined in [`M/internal/provider/navigator_run_schema.go#L182-L268`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_schema.go#L182-L268).

| Attribute | Type | Default | Notes |
|---|---|---|---|
| `enabled` | bool | `true` | `false` selects "host mode": `ansible-playbook` must be on `PATH` and pass a `--version` check ([`M/pkg/ansible/navigator/run_preflight.go#L79-L94`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/run_preflight.go#L79-L94)). |
| `container_engine` | string | `auto` | One of `podman`, `docker`, `auto`. `auto` tries podman first, then docker, using `LookPath`. Preflight then runs `<engine> info` ([`M/pkg/ansible/navigator/run_preflight.go#L51-L77`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/run_preflight.go#L51-L77)). |
| `image` | string | `ghcr.io/ansible/community-ansible-dev-tools:v26.7.1` | Validated with `reference.ParseNormalizedNamed` ([`M/pkg/ansible/navigator/validation.go#L28-L38`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/validation.go#L28-L38)). |
| `pull_policy` | string | `tag` | One of `always`, `missing`, `never`, `tag`. |
| `pull_arguments` | list(string) | null | Passed through to navigator. |
| `environment_variables_pass` | list(string) | null | Names only. Env-var name validator. |
| `environment_variables_set` | map(string) | null | Values are **not sensitive** and are stored in state. |
| `container_options` | list(string) | null | Raw engine arguments (for example `--userns=host`). |

### 2.3 `ansible_options` (nested object)

Defined in [`M/internal/provider/navigator_run_schema.go#L270-L384`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_schema.go#L270-L384).

| Attribute | Type | Default | Notes |
|---|---|---|---|
| `extra_vars` | string (YAML) | null | Written to `<run>/extra-vars/terraform.yaml` and passed as `--extra-vars @<path>`. **Not sensitive.** Added in v0.36.0 (PR #104). |
| `force_handlers` | bool | null | Adds `--force-handlers`. |
| `skip_tags`, `tags`, `limit` | list(string) | null | Each is joined with `,` into a single CLI argument ([`M/pkg/ansible/ansible.go#L19-L43`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/ansible.go#L19-L43)). |
| `start_at_task` | string | null | Adds `--start-at-task`. |
| `private_keys` | list(object{name, data}) | null | `name` may contain only `[A-Za-z0-9-]` and cannot start or end with `-` ([`M/pkg/ansible/validation.go#L37-L53`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/validation.go#L37-L53)). `data` is Sensitive (except on the action) but **not write-only, so it is stored in state**. Each key is written to `<run>/private-keys/<name>` (mode 0600) and passed as `--private-key <path>`. |
| `known_hosts` | list(string) | **computed, unknown → filled after run** | See 2.5. |
| `host_key_checking` | bool | null, meaning the ansible-runner default of `false` | Only when it differs from the runner default does the provider set `ANSIBLE_HOST_KEY_CHECKING=<bool>` on the navigator process ([`M/pkg/ansible/navigator/command.go#L33-L35`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/command.go#L33-L35)). |

### 2.4 Resource-only lifecycle attributes

Defined in [`M/internal/provider/navigator_run_schema.go#L413-L475`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_schema.go#L413-L475).

| Attribute | Type | Default | Semantics |
|---|---|---|---|
| `run_on_destroy` | bool | `false` (Opt+Comp) | On Delete, run the playbook from **state** (or `destroy_playbook`) with `ANSIBLE_TF_OPERATION=delete`. ModifyPlan warns that the run must succeed before the resource leaves state ([`M/internal/provider/navigator_run_resource.go#L151-L157`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L151-L157), [`#L317-L362`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L317-L362)). |
| `destroy_playbook` | string (YAML) | null | Replaces `playbook` only on delete ([`M/internal/provider/navigator_run_resource.go#L48-L50`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L48-L50)). |
| `triggers.run` | dynamic | null | A change causes a re-run. |
| `triggers.exclusive_run` | dynamic | null | When non-null, **only** changes to this value cause a re-run. Every other diff is applied to state without running ([`M/internal/provider/navigator_run_resource.go#L83-L100`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L83-L100)). |
| `triggers.replace` | dynamic | null | `RequiresReplace`, which changes `id`. |
| `triggers.known_hosts` | dynamic | null | A change resets the computed `known_hosts` (TOFU reset). |

There is no `replacement_triggers` attribute; `triggers.replace` fills that role. Dynamic types
came from [issue #63](https://github.com/marshallford/terraform-provider-ansible/issues/63).

**Re-run decision (`ShouldRun`).** A run happens if any of these changed: `playbook`,
`inventory`, `execution_environment`, `ansible_options`, `timezone`, `triggers.run`,
`artifact_queries`. These are explicitly ignored: `working_directory`,
`ansible_navigator_binary`, `run_on_destroy`, `destroy_playbook`, `timeouts`
([`M/internal/provider/navigator_run_resource.go#L83-L100`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L83-L100)).

When a run is planned, `command` and every `artifact_queries.*.results` are set to unknown in
ModifyPlan ([`#L183-L202`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L183-L202)).
The answer to issue #13 is "invert the logic and only run when certain attributes changed"
([issue #13](https://github.com/marshallford/terraform-provider-ansible/issues/13)).

**Private state.** A `runs` counter (uint32, JSON) is kept in resource private state and
incremented on each Update or Delete. It is used only in the run-directory name
`tf-ansible-navigator-run-<id>-<runs>` ([`M/internal/provider/run.go#L44-L75`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/run.go#L44-L75), [`#L327-L329`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/run.go#L327-L329)).
The data source, ephemeral resource and action use a fresh UUID with `runs=0`.

`Read` is empty ([`#L255-L256`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L255-L256)), so there is no drift detection at all.

### 2.5 Environment variables injected into the run

All three are set on the navigator process and added to navigator's `environment-variables.pass`
list, so they cross into the EE. Any same-named key in `environment_variables_set` is removed
([`M/internal/provider/run.go#L230-L235`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/run.go#L230-L235), [`M/pkg/ansible/navigator/run.go#L132-L152`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/run.go#L132-L152), [`M/pkg/ansible/navigator/settings.go#L122-L128`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/settings.go#L122-L128)).

| Variable | Value |
|---|---|
| `ANSIBLE_TF_OPERATION` | Resource: `create`, `update` or `delete`. Data: `read`. Ephemeral: `open`. Action: `invoke` ([`M/internal/provider/provider_utils.go#L72-L79`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/provider_utils.go#L72-L79)). The example playbooks branch on it with `lookup('ansible.builtin.env','ANSIBLE_TF_OPERATION') == 'delete'` ([`M/examples/resources/ansible_navigator_run/resource.tf#L72`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/examples/resources/ansible_navigator_run/resource.tf#L72)). |
| `ANSIBLE_TF_INVENTORY` | Path, as seen by the playbook, to the `terraform` inventory file. |
| `ANSIBLE_TF_PREVIOUS_INVENTORY` | Update only. Path to the inventory from state, written as `inventories/previous-terraform` but **not** passed via `--inventory` (`Exclude: true`) ([`M/internal/provider/navigator_run_resource.go#L52-L54`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L52-L54), [`M/pkg/ansible/navigator/command.go#L43-L49`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/command.go#L43-L49)). |

### 2.6 SSH: private keys and known_hosts

- **Private keys** are files under `<run>/private-keys/`, passed with `--private-key` using the
  playbook-side path. They are also auto-mounted by navigator: default keys plus `SSH_AUTH_SOCK`.
  The golden settings file shows `SSH_AUTH_SOCK` in `pass`
  ([`M/pkg/ansible/navigator/testdata/settings/ee.yaml`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/testdata/settings/ee.yaml)).
- **known_hosts uses TOFU through state.**
  - If `known_hosts` is unset, the value is unknown at plan. The provider writes an empty
    `<run>/known-hosts/known_hosts`, passes `-e ansible_ssh_known_hosts_file=<path>`, and after
    the run reads the file back into the computed `known_hosts` list
    ([`M/internal/provider/run.go#L124-L131`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/run.go#L124-L131), [`#L303-L311`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/run.go#L303-L311), [`M/internal/provider/navigator_run_common.go#L242-L252`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_common.go#L242-L252)).
  - On later plans, ModifyPlan copies `known_hosts` from state unless `triggers.known_hosts`
    changed ([`M/internal/provider/navigator_run_resource.go#L169-L181`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L169-L181)).
  - The playbook must actually use that file: the user sets
    `ansible_ssh_common_args = provider::ansible::ssh_args(true)`, which emits
    `UserKnownHostsFile={{ ansible_ssh_known_hosts_file }}`.
  - Background: [issue #32](https://github.com/marshallford/terraform-provider-ansible/issues/32).

### 2.7 Artifact queries / jq

After a successful run, the provider reads `<run>/playbook-artifact.json` (navigator's
playbook artifact) and runs each gojq filter over the whole JSON document. Each emitted value is
JSON-marshalled to a string; on the action surface, `raw` strings are passed through unchanged.
`halt` with a null value stops the iteration cleanly
([`M/pkg/ansible/playbook_artifact.go#L46-L99`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/playbook_artifact.go#L46-L99), [`M/pkg/ansible/navigator/run_results.go#L10-L31`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/run_results.go#L10-L31)).

The documented filter shape is `.plays[] | ... .tasks[] | select(.task=="...") | .res...`
([`M/README.md#L29-L47`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/README.md#L29-L47)).
That couples users to navigator's artifact schema, which this provider does not own.

The action uses a hard-coded query `.stdout[]` and emits the whole stdout as **one**
`SendProgress` event after the run completes, so nothing streams during the run
([`M/internal/provider/navigator_run_action.go#L102-L116`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_action.go#L102-L116)).

---

## 3. Execution pipeline

### 3.1 Run directory (the "private data dir")

The run directory is `<base_run_directory>/tf-ansible-navigator-run-<uuid>-<runs>`, created with
mode 0700. Files are written with mode 0600
([`M/pkg/ansible/navigator/run.go#L12-L29`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/run.go#L12-L29), [`M/pkg/ansible/navigator/run_setup.go#L11-L137`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/run_setup.go#L11-L137)).

```
tf-ansible-navigator-run-<uuid>-<n>/
  playbook.yaml                  # playbook or destroy_playbook
  ansible-navigator.yaml         # generated settings (ANSIBLE_NAVIGATOR_CONFIG)
  inventories/terraform          # inventory
  inventories/previous-terraform # update only, not passed with -i
  extra-vars/terraform.yaml      # if extra_vars
  private-keys/<name>            # per key
  known-hosts/known_hosts        # if known_hosts is in use (TOFU or provided)
  playbook-artifact.json         # written by navigator
  ansible-navigator.log          # written by navigator (debug level)
```

This is **not** an ansible-runner private_data_dir. Navigator builds its own runner
invocation, and the provider never sees `artifacts/<ident>/job_events/*.json`. The directory is
`RemoveAll`'d after the run unless `persist_run_directory = true`; a cleanup failure is only a
warning ([`M/internal/provider/run.go#L223-L228`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/run.go#L223-L228)).

[Issue #21](https://github.com/marshallford/terraform-provider-ansible/issues/21) is still open.
Its proposal is to put the run directory in tmpfs (`/dev/shm`) because secrets touch disk.

### 3.2 Path views: host, navigator and playbook

`main` models three path views ([`M/pkg/ansible/navigator/dirs.go#L1-L45`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/dirs.go#L1-L45)):

- The **host** view uses `filepath`.
- The **navigator** view is the same as the host view.
- The **playbook** view is the host view in host mode. In EE mode it is `/tmp/run` and is joined
  with `path`, not `filepath`.

In EE mode the host directory is bind-mounted at `/tmp/run` with option `Z` (SELinux private
relabel) ([`M/pkg/ansible/navigator/run.go#L143-L149`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/run.go#L143-L149)).

### 3.3 Command line

The command is built in [`M/pkg/ansible/navigator/command.go#L11-L66`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/command.go#L11-L66). The golden file for EE mode is [`M/pkg/ansible/navigator/testdata/command/ee.txt`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/testdata/command/ee.txt):

```
<abs ansible-navigator> run <host>/playbook.yaml
  --playbook-artifact-save-as <host>/playbook-artifact.json
  --log-file <host>/ansible-navigator.log
  --inventory <host>/inventories/terraform
  --extra-vars @<playbook-view>/extra-vars/terraform.yaml
  [--force-handlers] [--skip-tags a,b] [--start-at-task X] [--limit h1,h2] [--tags t1]
  --private-key <playbook-view>/private-keys/<name> ...
  --extra-vars ansible_ssh_known_hosts_file=<playbook-view>/known-hosts/known_hosts
cwd = abs(working_directory)
env = os.Environ() + ANSIBLE_NAVIGATOR_CONFIG=<host>/ansible-navigator.yaml
      + ANSIBLE_TF_* + [ANSIBLE_HOST_KEY_CHECKING]
```

Notes on execution:

- The playbook and inventory are given as **host** paths because navigator itself translates
  them. Extra-vars, private keys and the known_hosts path are given as **playbook-view** paths.
- It runs through `exec.CommandContext` with `CombinedOutput()` and a 10 s `WaitDelay`
  ([`M/pkg/ansible/executor.go#L68-L75`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/executor.go#L68-L75)).
- The entire parent environment is inherited.

### 3.4 Settings file

The settings file is generated in [`M/pkg/ansible/navigator/settings.go#L203-L256`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/settings.go#L203-L256). The golden copy is [`M/pkg/ansible/navigator/testdata/settings/ee.yaml`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/testdata/settings/ee.yaml).

It sets:

- `ansible-runner.timeout` (seconds)
- `color.enable` and `color.osc4`, both `false`
- `execution-environment.{container-engine, enabled, environment-variables.{pass,set}, image, pull.{arguments,policy}, volume-mounts, container-options}`
- `logging.level: debug`
- `mode: stdout`
- `playbook-artifact.enable: true`
- `time-zone`

Navigator checks `ANSIBLE_NAVIGATOR_CONFIG` first when it looks for a settings file
([navigator settings docs](https://docs.ansible.com/projects/navigator/settings/)).

### 3.5 Reading results

On a failed run, the provider tries to parse `playbook-artifact.json` for `status` (one of
`successful`, `failed`, `timeout`, `canceled`) and `stdout`, and puts the stdout into the
diagnostic. If no artifact exists it falls back to the combined process output
([`M/pkg/ansible/navigator/run_execute.go#L11-L32`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/run_execute.go#L11-L32), [`M/pkg/ansible/status.go`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/status.go)).

On success the provider:

- does **not** parse per-host stats, changed counts or task results;
- applies only the jq queries;
- runs no `--check` or diff mode;
- never reads job_events.

### 3.6 State: what is kept and what is left out

**Kept in state:** all inputs, including:

- `inventory`, which often contains host vars and secrets;
- `extra_vars`;
- `environment_variables_set`;
- `private_keys[].data`, marked sensitive but present in state;
- `known_hosts`;
- `command`, which can include secret-free paths only;
- `artifact_queries.*.results`, which are not sensitive ([#116](https://github.com/marshallford/terraform-provider-ansible/issues/116)).

Private state holds only `runs`.

**Deliberately left out of state:** the playbook artifact, stdout (except on error diagnostics),
logs and the run directory. All of these are deleted after the run.

**Not stored at all:** any run lineage or history. `Read` is a no-op.

The maintainer has said the sensitive and write-only gap is being addressed in a "v1 rewrite"
([#116 comment](https://github.com/marshallford/terraform-provider-ansible/issues/116#issuecomment-6128023309)).

---

## 4. Why Windows builds don't work

**There is no Go-level blocker.** No file has a `//go:build` constraint, apart from
`tools/tools.go` (`//go:build tools`). There is no `syscall` usage and no `runtime.GOOS`
branch. `.goreleaser.yml` *does* build `windows/amd64`, `windows/386` and `windows/arm64`,
ignoring only `windows/arm`, with `CGO_ENABLED=0`
([`M/.goreleaser.yml#L5-L30`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/.goreleaser.yml#L5-L30)).

The only statement on the subject has been in the README since the initial commit:
"Windows builds of this provider are unlikely to work. Bug reports and PRs are welcome."
([`M/README.md#L68-L69`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/README.md#L68-L69)).
No GitHub issue mentions Windows; all 20 issues were checked
([issue list](https://github.com/marshallford/terraform-provider-ansible/issues?q=is%3Aissue)).

The binary builds; it fails at **runtime**, for these reasons in order of severity:

1. **Root cause: the architecture shells out to `ansible-navigator` on the Terraform host, and
   that tool is not supported natively on Windows.**
   - Navigator's install docs support Windows only through WSL2 with Ubuntu, and navigator is
     installed *inside* Ubuntu ([navigator installation](https://docs.ansible.com/projects/navigator/installation/)).
   - ansible-core says "Windows without WSL is not natively supported as a control node"
     ([Ansible installation guide](https://docs.ansible.com/ansible/latest/installation_guide/intro_installation.html)).
   - Preflight calls `exec.LookPath("ansible-navigator")` and runs `--version`
     ([`M/pkg/ansible/navigator/run_preflight.go#L96-L133`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/run_preflight.go#L96-L133)).
     On a native Windows host this fails, or finds nothing usable.
   - Host mode (`enabled=false`) also needs `ansible-playbook` on `PATH`, which is likewise
     unsupported on native Windows.
   - The provider has no way to run navigator *inside* a container or WSL. v0.38.0 had a
     `Launcher` interface with only a `nativeLauncher` ([`R/pkg/ansible/navigator/launcher.go`](https://github.com/marshallford/terraform-provider-ansible/blob/v0.38.0/pkg/ansible/navigator/launcher.go)).
     That looks like a stub for one, but it was removed in the `main` refactor; I don't know why.

2. **Concrete code bug in the released v0.38.0: container paths are mangled into Windows
   separators.**
   - Code: `resolvedJoin` does `filepath.Clean(strings.Join(paths, "/"))`, with
     `containerRunDir = "/tmp/run" // TODO assumes container is unix-like`
     ([`R/pkg/ansible/navigator/run.go#L22-L23`](https://github.com/marshallford/terraform-provider-ansible/blob/v0.38.0/pkg/ansible/navigator/run.go#L22-L23), [`#L127-L131`](https://github.com/marshallford/terraform-provider-ansible/blob/v0.38.0/pkg/ansible/navigator/run.go#L127-L131), [`R/pkg/ansible/navigator/run_setup.go#L69-L76`](https://github.com/marshallford/terraform-provider-ansible/blob/v0.38.0/pkg/ansible/navigator/run_setup.go#L69-L76)).
   - Go's `filepath.Clean` replaces every `/` with `\` on Windows
     ([pkg.go.dev filepath.Clean](https://pkg.go.dev/path/filepath#Clean)).
   - Result: on a Windows build, the arguments meant for the Linux EE become strings like
     `@\tmp\run\extra-vars\terraform.yaml`, `--private-key \tmp\run\private-keys\k`, and
     `ansible_ssh_known_hosts_file=\tmp\run\known-hosts\known_hosts`. These are invalid inside
     the container.
   - `main` fixed this by joining container paths with `path.Join`
     ([`M/pkg/ansible/navigator/dirs.go#L13-L21`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/dirs.go#L13-L21)),
     in PR #112 (commit [`6032d2a`](https://github.com/marshallford/terraform-provider-ansible/commit/6032d2a98b51f4bac6f0996274cc021ea3d7dc5e)).
     That change is not released.

3. **Secondary Unix assumptions that would bite even with a working navigator.**
   - The bind mount `src` is a host path such as `C:\Users\...\Temp\tf-ansible-navigator-run-...`,
     with SELinux option `Z`. I don't know how Docker Desktop or podman-machine on Windows
     handle `Z`, or a drive-letter `src` given through navigator's settings.
   - Private keys are protected with `0600` and the run directory with `0700`. On Windows,
     Go's `os.Chmod` honours only the owner-write bit
     ([pkg.go.dev os.Chmod](https://pkg.go.dev/os#Chmod)), so key files fall back to the
     default ACLs of `%TEMP%`.
   - The `base_run_directory` description documents only the Unix `$TMPDIR` behaviour
     ([`M/internal/provider/provider.go#L52-L53`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/provider.go#L52-L53)).
   - The provider is never tested on Windows: CI is `ubuntu-latest` only
     ([`M/.github/workflows/ci.yml`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/.github/workflows/ci.yml)).

**Implication for us.** Treating Windows as a first-class controller host is only possible if
the provider never requires a Python/Ansible toolchain on the Windows host. Every Ansible
process must run inside an EE container, launched through the Docker Engine API or receptor,
and not through a host-installed `ansible-runner` or navigator. "EXECUTION TARGET = local" must
therefore mean "local container engine" on Windows, or be rejected with a clear diagnostic. Every
in-container path must be built with `path` (POSIX). Secrets should go into the container
through stdin, tmpfs or env, not as host files whose ACLs we cannot control.

---

## 5. Take / redo / drop, per attribute

Mapping onto our decisions: runs are actions, vault is ephemeral, host/group/inventory are
resources, execution is through ansible-runner with job_events, and the EE comes from the Docker
provider.

| marshallford attribute / behaviour | Verdict | Our equivalent / reason |
|---|---|---|
| `ansible_navigator_run` **resource** | **Redo** as action plus a lineage record read-back | Runs are actions. Persistent "what ran" comes from the lineage data source, not resource state. |
| `ansible_navigator_run` **data source** (runs at plan) | **Drop** | Running playbooks during plan is a footgun: side effects plus slow plans. Lane 4 should confirm the alternative. |
| `ansible_navigator_run` **ephemeral** | **Redo** as `ansible_playbook_query` ephemeral | Keep the "gather secret facts without state" use case, with all results sensitive. |
| `ansible_navigator_run` **action** | **Redo** | Ours streams job_events as progress, selects a target (local/container/receptor), and writes the lineage. |
| `playbook` (inline YAML) | **Take**, but as one content-source option | Ours also accepts `content = { local / git / galaxy / tarball }` plus `playbook_path`. Inline stays for small cases. |
| `inventory` (string) | **Redo** | Reference `ansible_inventory` resource output (typed), with raw string allowed as an escape hatch. |
| `working_directory` | **Redo** | Becomes the content source `local` root, staged into the private_data_dir `project/`. |
| `ansible_navigator_binary` | **Drop** | We don't use navigator. |
| `execution_environment.enabled=false` (host mode) | **Redo** as `target = "local"` | Unix hosts only. Must be refused on a Windows controller (section 4). |
| `execution_environment.container_engine` | **Redo** | Docker Engine API only, plus receptor for remote. Podman only through its Docker-compatible socket; I have not verified that this is acceptable (Lane 2). |
| `execution_environment.image` | **Take** (concept) | Input should be an image **digest** output by the Docker provider, not a tag string. Drop the default `community-ansible-dev-tools` image: our base EE carries the lineage plugin. |
| `pull_policy`, `pull_arguments` | **Drop** | Image lifecycle belongs to the Docker provider. |
| `container_options` | **Take** (narrowed) | A typed subset (network, extra mounts, user) rather than raw CLI args, because there is no CLI. |
| `environment_variables_pass` | **Take** | Same semantics. |
| `environment_variables_set` | **Redo** as write-only (plus a non-secret map) | Values are currently in state in plaintext. |
| `timezone` | **Take** | Cheap. Maps to the container TZ. |
| `ansible_options.extra_vars` | **Redo** | Split into `extra_vars` (non-secret, typed dynamic) and `extra_vars_wo` (write-only), or a vault ephemeral reference. |
| `force_handlers`, `skip_tags`, `tags`, `limit`, `start_at_task` | **Take** as-is | Map 1:1 to ansible-runner `cmdline` or `--limit`/`--tags`. Lane 2 to confirm runner kwargs. |
| (missing) `check` / `diff` / `verbosity` / `forks` | **Add** | Not present in marshallford. Check mode would enable a "plan-like" action. |
| `private_keys[].data` | **Redo** as **write-only** (or ephemeral input) | Sensitive is not enough: the key is in state today. In runner terms, maps to `env/ssh_key`. |
| `known_hosts` (computed TOFU in state) | **Redo** as `ansible_known_hosts` resource | Actions cannot persist computed values. A resource can hold TOFU entries, with `reset_trigger` replacing `triggers.known_hosts`. |
| `host_key_checking` | **Take** | Default to **true** when `known_hosts` is supplied. marshallford inherits runner's `false` default. |
| `ssh_args()` / `ssh_known_host()` functions | **Take** as-is | Pure functions, no reason to change. Rename the namespace to our provider. |
| `artifact_queries` (jq over navigator artifact) | **Redo** | jq (gojq) over **our** stable lineage/job_events document, not navigator's artifact schema. Results sensitive by default ([#116](https://github.com/marshallford/terraform-provider-ansible/issues/116)), with an explicit `nonsensitive` opt-out. Available only on the ephemeral and lineage data source, since actions have no outputs. |
| `id` (UUID) | **Take** | Becomes the run ident (runner `ident`), written to the lineage. |
| `command` (stored in state) | **Drop** | No CLI. Expose `runner_kwargs` in debug logs only. |
| `run_on_destroy` / `destroy_playbook` | **Redo** as a separate action bound to a destroy trigger | **Flag:** I don't know whether Terraform 1.14 `action_trigger` supports destroy events. If it does not, keep a minimal resource-wrapped teardown hook (Lane 4). |
| `triggers.run` / `exclusive_run` / `replace` | **Drop** | Native `action_trigger` plus `replace_triggered_by` on `terraform_data` cover these. |
| `ANSIBLE_TF_OPERATION` env | **Take** (renamed, e.g. `ANSIBLE_TF_EVENT`) | Value should be the triggering lifecycle event, if the framework exposes it to the action. Unknown, Lane 4. |
| `ANSIBLE_TF_INVENTORY` | **Take** | Path inside the container. |
| `ANSIBLE_TF_PREVIOUS_INVENTORY` (prior state inventory) | **Redo** | Source the previous inventory from the lineage (last successful run's inventory hash and content), not resource state. |
| Run dir `RemoveAll` / `persist_run_directory` | **Take** | Add tmpfs-backed secrets ([#21](https://github.com/marshallford/terraform-provider-ansible/issues/21)) and a guaranteed cleanup path on cancel. |
| `timeouts` (default 10 min, +5 s overhead, also runner timeout) | **Take** pattern | Good design. Also send SIGTERM to the container on context cancel. |
| Preflight checks with attribute-path diagnostics | **Take** pattern | Excellent UX: errors are pinned to `path.Root(...)` ([`M/internal/provider/run.go#L177-L265`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/run.go#L177-L265)). |
| One schema builder for all surfaces | **Take** pattern | `navigatorRunAttributes(surface)` keeps the surfaces consistent. |
| `pkg/` (Terraform-free) vs `internal/provider` split, plus injectable `Executor`/`afero.Fs` | **Take** pattern | Enables golden-file unit tests without Ansible ([`M/AGENTS.md`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/AGENTS.md)). |

## 6. Lessons from the issue tracker

20 issues in total: 7 open and 13 closed
([list](https://github.com/marshallford/terraform-provider-ansible/issues?q=is%3Aissue)).

- [#116](https://github.com/marshallford/terraform-provider-ansible/issues/116) (open,
  2026-10). Query results leak secrets in plan, show and `show -json`. The maintainer plans
  `artifact_queries_sensitive` and a "v1 rewrite" for sensitive and write-only handling.
  **Lesson:** default results to sensitive and design write-only from day 1.
- [#79](https://github.com/marshallford/terraform-provider-ansible/issues/79) (closed). The
  data source deferred to apply had null `results` instead of unknown. **Lesson:** a computed
  nested attribute inside a user-keyed map needs explicit unknown handling. This is another
  reason to avoid a plan-time run data source.
- [#33](https://github.com/marshallford/terraform-provider-ansible/issues/33) (closed). A user
  objected that "reliance on ansible_navigator_run is a huge cost / burden", because CI runs in
  containers. Host mode was added in v0.14.0 in response. **Lesson:** our receptor and remote
  targets, plus a "local" target, address the same need. DinD remains the hard case.
- [#34](https://github.com/marshallford/terraform-provider-ansible/issues/34) (open). Asks for
  inventory-building `ansible_host`, `ansible_group` and `ansible_inventory` helpers, modelled on
  `aws_iam_policy_document`. It is not implemented after two years. **Lesson:** this validates
  our inventory resources.
- [#22](https://github.com/marshallford/terraform-provider-ansible/issues/22) (open). Asks to
  supply `ansible.cfg` as an attribute and make `working_directory` optional. **Lesson:**
  `ansible_cfg` should be a first-class input, written to runner `env/` or `project/`.
- [#21](https://github.com/marshallford/terraform-provider-ansible/issues/21) (open). Store the
  run directory in tmpfs. **Lesson:** secrets on disk are a known concern.
- [#12](https://github.com/marshallford/terraform-provider-ansible/issues/12) (open). Fact
  caching through provider private state. **Lesson:** our lineage could serve as the fact cache.
- [#17](https://github.com/marshallford/terraform-provider-ansible/issues/17) (open). Missing
  error tests for PATH-dependent preflight. **Lesson:** inject an executor and filesystem from
  the start.
- [#13](https://github.com/marshallford/terraform-provider-ansible/issues/13) (closed). Skip
  re-runs for irrelevant attribute changes, which led to `ShouldRun`. **Lesson:** this is moot
  with actions; action_trigger conditions handle it.
- [#100](https://github.com/marshallford/terraform-provider-ansible/issues/100) (closed). The
  action was implemented, but the maintainer notes that testing support for actions is limited
  (link given in the issue). **Lesson:** budget for an action test harness (Lane 4).
- [#32](https://github.com/marshallford/terraform-provider-ansible/issues/32),
  [#63](https://github.com/marshallford/terraform-provider-ansible/issues/63) (closed). Known
  hosts and dynamic trigger types. Both were adopted as described above.

---

## What I found

- marshallford's provider exposes `ansible_navigator_run` as a resource, data source,
  ephemeral resource and action, plus the functions `ssh_args` and `ssh_known_host`. It has no
  list resources. Source: [`provider.go#L115-L144`](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/provider.go#L115-L144).
- The latest release is v0.38.0, published 2026-07-12. `main` has unreleased refactors through
  2026-08-06 ([releases](https://github.com/marshallford/terraform-provider-ansible/releases/tag/v0.38.0), [commit a80c3be](https://github.com/marshallford/terraform-provider-ansible/commit/a80c3be00d49bcd5b7ae569584da552b901a1712)).
- It uses terraform-plugin-framework v1.19.0 and Go 1.26 ([go.mod](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/go.mod)).
  Its stated support is Terraform >= 1.13.0 and navigator >= 26.1.2 ([README#L74-L76](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/README.md#L74-L76)).
- Defaults ([run.go#L20-L37](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/run.go#L20-L37)):
  - timeout 10 min, plus 5 s of overhead;
  - image `ghcr.io/ansible/community-ansible-dev-tools:v26.7.1`;
  - pull policy `tag`, engine `auto` (podman, then docker), timezone `UTC`;
  - `run_on_destroy=false`.
- Only `private_keys[].data` is Sensitive, and not on the action. Nothing is WriteOnly.
  `artifact_queries.results`, `extra_vars`, `environment_variables_set` and `inventory` are
  plaintext in state ([schema.go#L374-L382](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_schema.go#L374-L382), [#116](https://github.com/marshallford/terraform-provider-ansible/issues/116)).
- `ANSIBLE_TF_OPERATION` takes the values create, update, delete, read, open or invoke. It is
  added to navigator's `pass` list. `ANSIBLE_TF_PREVIOUS_INVENTORY` is set only on update
  ([provider_utils.go#L72-L79](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/provider_utils.go#L72-L79), [run.go#L230-L235](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/run.go#L230-L235)).
- Execution is `ansible-navigator run` with a generated `ansible-navigator.yaml`, found
  through `ANSIBLE_NAVIGATOR_CONFIG`, in `mode: stdout` with the playbook artifact enabled.
  Results come only from `playbook-artifact.json`, through gojq. There is no job_events
  parsing ([command.go#L11-L66](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/command.go#L11-L66), [settings.go#L203-L256](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/settings.go#L203-L256), [run_results.go](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/run_results.go)).
- In EE mode the run directory is bind-mounted at `/tmp/run` with `Z`
  ([run.go#L143-L149](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/run.go#L143-L149)).
- known_hosts is captured trust-on-first-use into state and reset through
  `triggers.known_hosts`
  ([resource.go#L169-L181](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L169-L181)).
- The resource `Read` is a no-op, so there is no drift detection. Re-runs are decided by
  `ShouldRun` or `exclusive_run`
  ([resource.go#L83-L100](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L83-L100), [#L255-L256](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_resource.go#L255-L256)).
- The action emits all of stdout as one progress event after completion, not streamed
  ([action.go#L102-L116](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/navigator_run_action.go#L102-L116)).
- **Windows:**
  - goreleaser does build Windows ([.goreleaser.yml](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/.goreleaser.yml)),
    and there are no build constraints or syscalls.
  - Root cause: the provider requires a host `ansible-navigator`, and in host mode a host
    `ansible-playbook`. Neither is supported natively on Windows
    ([navigator install](https://docs.ansible.com/projects/navigator/installation/), [Ansible control node](https://docs.ansible.com/ansible/latest/installation_guide/intro_installation.html)).
  - Released v0.38.0 also mangles container paths through `filepath.Clean`, which turns `/`
    into `\` on Windows
    ([R/run.go#L127-L131](https://github.com/marshallford/terraform-provider-ansible/blob/v0.38.0/pkg/ansible/navigator/run.go#L127-L131), [filepath.Clean](https://pkg.go.dev/path/filepath#Clean)).
    This is fixed on unreleased `main` ([dirs.go#L13-L21](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/pkg/ansible/navigator/dirs.go#L13-L21)).
  - The README admits "Windows builds ... unlikely to work"
    ([README#L68-L69](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/README.md#L68-L69)).
- The maintainer has announced a v1 rewrite targeting sensitive and write-only handling
  ([#116 comment](https://github.com/marshallford/terraform-provider-ansible/issues/116#issuecomment-6128023309)).
  This is a competing project to watch.

## How far I got / what I could not verify

- I read every non-test Go file on `main` and diffed the path handling against v0.38.0. I did
  **not** build, run or test anything. All behaviour claims come from reading code and golden
  files, not from execution.
- I did not read the `_test.go` acceptance tests in detail, nor the complete examples
  (aws, libvirt, proxmox), beyond grep.
- I did not reproduce the Windows failure. The ranking of causes is inference from code plus
  the Ansible and navigator docs. No user has filed a Windows issue, so there is no empirical
  report.
- I could not establish whether ansible-runner itself imports Unix-only modules (`fcntl`,
  `pexpect` pty). A web search gave only indirect evidence, so I am not claiming it.
- I don't know how Docker Desktop or podman-machine on Windows treat the `Z` mount option or a
  drive-letter mount `src` from navigator settings.
- I don't know why the v0.38.0 `Launcher` abstraction was removed, or what the maintainer's
  "v1 rewrite" will look like. No public branch exists: only `main` and `extra-vars`.
- Navigator's playbook-artifact JSON schema (`.plays[].tasks[].res`) comes from README examples.
  I did not verify it against navigator source.

## Needs from other lanes

1. **Lane 4:** Does Terraform 1.14 `action_trigger` support destroy-time events
   (before/after destroy)? If not, `run_on_destroy` cannot be an action, and we need a minimal
   resource hook. *Assumption: not supported; keep a thin `ansible_teardown` resource as a
   fallback.*
2. **Lane 4:** Can an action know which lifecycle event (`after_create`, `after_update`, and
   so on) invoked it, so we can set `ANSIBLE_TF_EVENT`? Can actions stream multiple
   `SendProgress` events during Invoke? Can action schemas mark attributes Sensitive or
   WriteOnly? marshallford disables Sensitive on actions
   ([provider_utils.go#L107-L109](https://github.com/marshallford/terraform-provider-ansible/blob/a80c3be00d49bcd5b7ae569584da552b901a1712/internal/provider/provider_utils.go#L107-L109)),
   which suggests not. *Assumption: progress streaming works, the event name is not available,
   and Sensitive is not allowed. So secrets must reach an action only through ephemeral
   references.*
3. **Lane 4:** Can write-only attributes or ephemeral values be passed into an action `config`?
   *Assumption: ephemeral values are allowed in action config.*
4. **Lane 2:** What are the exact ansible-runner private_data_dir equivalents of
   marshallford's files: `env/ssh_key` (a single key only?), `env/extravars`, `env/envvars`,
   `env/settings` (`job_timeout`), `inventory/`? What are the runner kwargs for `limit`, `tags`,
   `skip_tags`, `start_at_task` and `force_handlers`? *Assumption: these go through `cmdline`
   where no kwarg exists.*
5. **Lane 2:** Does ansible-runner run on a native Windows Python? If it does not, "target =
   local" is Unix-only, and on Windows we must always use the container path through the Docker
   API. *Assumption: it does not run natively on Windows.*
6. **Lane 2:** Is there a stable, documented schema for job_events or the artifacts directory
   that we can expose to jq, instead of navigator's playbook artifact?
7. **Lane 3:** For Windows targets reached from a containerised controller (WinRM or SSH),
   which credentials and files must be injected, and does a TOFU known_hosts design apply to
   Windows OpenSSH targets?
8. **Lane 1:** Does the official `ansible/terraform-provider-ansible` have equivalents of
   `ANSIBLE_TF_OPERATION`, previous-inventory and TOFU known_hosts? Those would be candidates
   for compatibility naming.

## Proposed provider primitives from this lane

| Primitive | Kind | Purpose | Key attributes |
|---|---|---|---|
| `ansible_playbook_run` | action | Run a playbook through ansible-runner in an EE on a target. Stream job_events as progress and write a lineage record entry. | `content` (local/git/galaxy/tarball), `playbook`/`playbook_path`, `inventory` (ref or string), `ee_image_digest`, `target` (local/container/receptor), `limit`, `tags`, `skip_tags`, `start_at_task`, `force_handlers`, `check`, `diff`, `extra_vars`, `env_pass`, `env_set`, `known_hosts`, `host_key_checking`, `timezone`, `timeouts`, `run_id` |
| `ansible_playbook_query` | ephemeral | Read-only "gather" run; returns jq results as sensitive and ephemeral (replaces the navigator_run ephemeral and data source). | the same execution inputs as above, plus `queries = map({jq})`; outputs `results` (sensitive) |
| `ansible_run_lineage` | data | Read lineage entries written by the base-EE runner plugin; expose status, stats and jq over the job_events summary. | `run_id` or `selector`; outputs `status`, `stats`, `changed`, `inventory_hash`, `results` (sensitive by default) |
| `ansible_runs` | list | Enumerate lineage runs for query and import. | `filter` (playbook, status, since) |
| `ansible_known_hosts` | resource | Persist TOFU or supplied SSH host keys, replacing the computed `known_hosts` plus `triggers.known_hosts`. | `entries` (opt), `capture_from` (inventory ref), `reset_trigger`; computed `entries_captured` |
| `ansible_ssh_identity` | ephemeral | Provide a private key to runs without state. Replaces `private_keys[].data`. | `name`, `private_key_wo` / source ref; outputs an opaque handle |
| `ansible_inventory` / `ansible_host` / `ansible_group` | resource | Typed inventory, as asked for in [#34](https://github.com/marshallford/terraform-provider-ansible/issues/34). Already decided; this lane confirms demand. | as other lanes define |
| `ssh_known_host`, `ssh_args` | function (not in the kind list; flagged) | Take as-is from marshallford. | `public_key`, `addresses...` / `accept_new` |
| `ansible_teardown` (fallback only) | resource | Destroy-time playbook hook, only if Lane 4 confirms that actions cannot trigger on destroy. | `on_destroy` action config, `run_id` |

## Dependency order

1. **Docker provider (external):** builds the EE image from ansible-builder v3, with the lineage
   runner plugin in the base image, and outputs `image digest`. Every execution primitive below
   takes that digest as input. No code dependency, only a typed root-module wire.
2. `ssh_known_host` and `ssh_args` functions: no dependencies.
3. `ansible_host`, `ansible_group` → `ansible_inventory`. Independent of Docker.
4. `ansible_ssh_identity` (ephemeral) and the vault ephemeral: independent.
5. `ansible_known_hosts` (resource): depends on 3, for `capture_from`. A capture run needs the
   execution engine, which needs the Docker-built EE.
6. **Shared execution engine (internal package, not a primitive).** It covers the
   private_data_dir builder, runner invocation through the Docker API or receptor, and the
   job_events reader. Depends on the Docker-provided EE for container and receptor targets.
7. `ansible_playbook_run` (action): depends on 3, 4, 5 and 6, plus the Docker EE.
8. `ansible_playbook_query` (ephemeral): depends on 3, 4 and 6, plus the Docker EE.
9. `ansible_run_lineage` (data) and `ansible_runs` (list): depend on the lineage format written by
   the base-EE plugin (Docker-built), and on 7 having run.
10. `ansible_teardown` (fallback): depends on 7 and on Lane 4's answer.
