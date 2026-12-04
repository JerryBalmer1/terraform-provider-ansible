# 00 — Synthesis of research lanes 1–5

Date: 2026-11-04. Inputs: [01](01-official-provider-gaps.md), [02](02-ansible-runtime-surface.md), [03](03-modules-by-type.md), [04](04-terraform-114-primitives.md), [05](05-marshallford-teardown.md). Every factual claim below is sourced in the lane report it cites; this file adds decisions and resolves cross-lane questions, not new facts. Nothing was built or executed in any lane.

---

## 1. Findings that change or constrain the locked decisions

None of the locked decisions is impossible. Five need tightening.

| # | Decision | What the research found | Effect | Source |
|---|---|---|---|---|
| D1 | Terraform 1.14+ | Actions and `terraform query` exist from 1.14.0, but `before_destroy`/`after_destroy` triggers, `on_failure` (halt/taint/continue), and dependency-correct action ordering arrive in **1.16.0**. Current Terraform is 1.17.1. | Keep `>= 1.14` as the hard floor only if we also ship a destroy-time fallback resource. **Recommend a supported floor of 1.16** and drop the fallback. | 04 §5 |
| D2 | Playbook runs are actions | Actions return **only diagnostics and progress text**. They cannot write state or produce values other config can reference. The earlier "linked action" design was removed before 1.14. Action attributes have no `Sensitive`, `Computed`, or `Default`; only `WriteOnly` (framework ≥ 1.17) protects secrets. | Runs stay actions. Results come back through a **data source that reads the lineage/artifacts**. This works one plan late. If any user needs results in the same apply, a companion resource is required (open question Q2). **Every secret attribute on an action must be `WriteOnly`.** | 04 §1, 01 §0 |
| D3 | Execution through ansible-runner | ansible-runner (2.4.3) and ansible-core (2.22.0) are POSIX-only at import time (`fcntl`, `termios`, `pwd`, fork context, `pexpect.spawn`). | Windows controllers cannot run runner on the host. The provider must speak runner's **`transmit`/`process` stream protocol in Go** and always run `ansible-runner worker` inside the EE (one-shot container or receptor). This is AWX's model. | 02 §0.1, 03 §0 |
| D4 | Lineage hooks as a runner plugin in the base EE | Runner plugins load in the process that imports `ansible_runner`. In classic `--process-isolation`, runner runs on the host and the image's plugins never fire. Plugins have only `status_handler` and `event_handler`; there is **no `artifacts_handler` plugin hook**. | D3's worker-in-EE model is **required** for the lineage to work. The plugin writes its lineage file into `artifact_dir` from `status_handler` on the terminal status; that file rides back in the artifacts stream. | 02 §0.2–0.3 |
| D5 | ansible-builder v3 is the EE schema; PowerShell is an extension | The v3 schema sets `additionalProperties: false`, so it rejects unknown keys. ansible-builder supports **RPM/dnf base images only**. ansible-builder itself is a POSIX Python tool (not tested on Windows). | The PowerShell extension must be **compiled away** into `additional_build_files` plus `append_final` steps before the YAML is written. Base EE images must be UBI/RHEL-family. The provider either reimplements the `ansible-builder create` step in Go or runs it in a container (open question Q4). | 02 §0.5, §2; 03 |
| D6 | Vault is an ephemeral | Runner leaks environment variables into the `starting` status event, `artifacts/<ident>/command`, and `env.list`. | Ephemeral secrets must reach runner through `env/passwords`, a vault-password file, or the SSH key file, **never through `envvars`**. Set `suppress_env_files`. | 02 §0.4 |

Also relevant to positioning (not a decision, but it moves the goalposts):

- **Upstream has moved.** The official `ansible/terraform-provider-ansible` v1.5.0 (2026-06-17) now muxes SDKv2 with plugin-framework v1.19. It ships an `ansible_playbook_run` **action**, an `ansible_inventory` data source, and ephemeral `ansible_vault`/`ansible_vault_string`. "Actions plus ephemeral vault" no longer differentiates us. What still does: runner job events and artifacts, EE and container execution, receptor, the lineage, Windows controllers, destroy-time runs, structured results, and write-only secrets. (01 §0)
- **marshallford** already has a resource, data source, ephemeral and action, all named `ansible_navigator_run`. It stores private keys, inventory, extra vars and jq results in state. The maintainer has announced a "v1 rewrite" to fix secrets (#116). (05)

---

## 2. Decisions

### 2.1 Windows controller — DECIDED: supported, with no host Ansible

- The provider binary (Go) runs natively on Windows. All in-process work runs there: parsing requirements, rendering inventory, rendering the EE build context, hashing, fetching from git, HTTP or Galaxy, and encoding and decoding the runner stream.
- **Execution target `local` is rejected on native Windows** with a clear plan-time diagnostic. It is not silently remapped. (03 TL;DR; 02 §0.1)
- On Windows the default target is **`container`**: a one-shot `ansible-runner worker` container from the EE image, through the Docker Engine API (Docker Desktop or the WSL2 engine). **`receptor`** was expected to work unchanged here, but it is not in v1 (see 2.6).
- An opt-in **`wsl`** target is dev-only. Ansible's docs say WSL "is not supported by Ansible and should not be used for production". Defer it to after v1.
- On POSIX, `local` means `ansible-runner worker` as a host subprocess, fed the same stream. The lineage plugin is then only present if the user has installed it in that Python environment. The provider must report "lineage unavailable" rather than fail.
- All three targets share one wire protocol (`transmit` → `worker` → `process`), so the Go code path is the same everywhere.

Root cause of marshallford's Windows failure, for the record: it shells out to a host `ansible-navigator`/`ansible-playbook`, which cannot run on Windows. Released v0.38.0 also has a `filepath.Clean` bug that mangles container paths, fixed on `main` but unreleased. (05 §4)

### 2.2 ansible-navigator — DECIDED: No

Navigator is a host-side user-interface layer over ansible-runner. It adds a TUI, settings-file resolution and its own playbook-artifact JSON. We need none of these: we emit runner's private data dir ourselves, read `job_events` directly, and must not depend on any host Python. Navigator is also the root of marshallford's Windows failure. (02 §4, 05 §4)

### 2.3 Event-Driven Ansible (rulebooks) — DECIDED: not in v1

ansible-rulebook is a long-running daemon that needs Java 17. That does not fit an action, which is invoked and then finishes, and nothing in the family needs it yet. Revisit as a Docker-provider-hosted service with an Ansible-provider config renderer. (02 §5)

### 2.6 Decisions recorded 2026-12-03 (Jerry's)

Recorded from Jerry's instruction on 2026-12-03; they settle the items named below.

- **(a) The receptor target is not in v1.** It stays rejected at plan time (`receptor target is not supported yet`) and ships as a stated limit (README, provider description, `ansible_controller_runtime` reports `valid = false`). The v1 execution targets are `container` and `local`. Receptor-dependent rows (`ansible_receptor_*`, `include_receptor` use) stay v1.x or later. The `ansible_playbook_run` row in section 3 now lists only `container` and `local`.
- **(b) Runs are Terraform-only in v1.** `ansible_playbook_run` is an action, and actions are unsupported on every OpenTofu release; that is a stated limit (README "OpenTofu"). This accepts the proposal in open question Q3; resources, data sources and ephemerals stay portable to OpenTofu >= 1.12.
- **(c) Two release gates.** A release needs both a green CI run on `main` and the mutation efficacy floor of 70% (`Invoke-Build Mutation`, default `-MinEfficacy 70`). Also written into `CLAUDE.md` and the `release-prep` skill.

### 2.4 Pins (recommended)

| Component | Pin | Source |
|---|---|---|
| Terraform `required_version` | `>= 1.16.0` supported and CI-tested; 1.14.0 is the absolute floor | 04 §5 |
| terraform-plugin-framework | v1.19.0 (newest tag) | 04 §5 |
| terraform-plugin-go | v0.31.0 | 04 §5 |
| terraform-plugin-testing | v1.16.0 | 04 §5 |
| terraform-plugin-framework-validators | v0.19.0 (matches gns3) | 04 §5 |
| Go | 1.25.x (gns3 uses 1.25.8) | 04 §5 |
| Protocol | 6; **no terraform-plugin-mux** (single framework server) | 04 §5 |
| OpenTofu | Resources, data sources and ephemerals on ≥ 1.12. **Actions and list resources unsupported on any OpenTofu release** (#3309, #3787 pending-decision) | 04 §5 |
| ansible-runner in EE | 2.4.x | 02 |
| ansible-builder schema | v3 (tool 3.2.0) | 02 |
| receptor | 1.6.x, config format v1 | 02 |

---

## 3. Merged primitive table (duplicates resolved)

Naming rule: keep `ansible_host` / `ansible_group` type names and top-level shape compatible with `cloud.terraform`'s `terraform_provider` inventory plugin, which matches on type strings. (01 §2)

| Primitive | Kind | Purpose | Key attributes | Merged from | Phase |
|---|---|---|---|---|---|
| `ansible_host` | resource + identity | Inventory host | `name`, `groups`, `variables` (dynamic), `connection {type = ssh\|psrp\|winrm\|docker\|local, …}`; write-only `password_wo`, `private_key_wo`, `become_password_wo` (+ `_version`); identity `{inventory, name}` | 01, 04, 05 | v1 |
| `ansible_group` | resource + identity | Inventory group | `name`, `children`, `variables` | 01, 04 | v1 |
| `ansible_group_membership` | resource | Membership managed from one side only (upstream #141) | `group`, `hosts` | 01 | v1 |
| `ansible_inventory` | resource + identity | Materialises hosts and groups (or inline or extra sources) into a runner `inventory/` payload; secrets excluded from `rendered` | `hosts`, `groups`, `sources`; computed `content_sha256` | 01, 04, 05 | v1 |
| `ansible_inventory` | data | Parse an existing static or dynamic inventory | `source`; computed `hosts`, `groups` | 04 | v1 |
| `ansible_content` | resource | Content source axis (local/git/galaxy/tarball), pinned and digested | `source {type, uri, ref, subdir}`, computed `digest`, `resolved_ref` | 01, 05 | v1 |
| `ansible_requirements` | data | Pure, in-process normalisation of collections, roles, Python, system and PowerShell requirements into canonical files and a hash. Works on Windows. | `collection{}`, `role{}`, `python_package{}`, `system_package{}`, `powershell_module{}`, `galaxy_server{}`, `signature_policy{}`; out `requirements_yml`, `requirements_txt`, `bindep_txt`, `unpinned`, `content_hash` | 03 | v1 |
| `ansible_execution_environment` | resource | Validates an EE definition (builder v3 plus a `powershell {}` extension, compiled away) and renders the Containerfile and build context for the **Docker provider** to build | `base_image` (RPM-family), `ansible_core`, `ansible_runner`, `requirements` (from `ansible_requirements`), `additional_build_steps`, `powershell {version, repository, modules}`, `include_lineage_plugin`, `include_receptor`; out `context_path`, `containerfile`, `definition_yaml`, `context_sha256` | 01, 02, 03 (`_definition` data variant folded in as a `render_only` mode) | v1 |
| `ansible_controller_runtime` | data | Detects and validates the runtime for an execution target (rejects `local` on Windows; probes the container engine and receptor) | `execution_target`; out `os`, `valid`, `reason`, `engine_version` | 03 | v1 |
| `ansible_playbook_run` | **action** | Runs a playbook: builds the private data dir in memory, sends the transmit stream to `worker` on the target, consumes the stream, streams job events as `SendProgress`, keeps artifacts and the lineage locally, and turns a failure into a diagnostic | `content`, `playbook`, `inventory`, `target {container {image_digest, engine_host} \| local}` (a `receptor {…}` block is in the schema but rejected at plan time; not in v1, see 2.6), `extra_vars` (dynamic), `limit`, `tags`, `skip_tags`, `start_at_task`, `check`, `diff`, `forks`, `verbosity`, `timeouts {idle, job}`, `run_id`, `artifacts_dir`; **write-only** `vault_password`, `become_password`, `ssh_private_key`, `secret_extra_vars` | 01 `ansible_playbook_run`, 02 `ansible_runner_job`, 04 `ansible_playbook`, 05 | v1 |
| `ansible_adhoc` | action | Single module run (`ansible -m`) through the same engine | `module`, `args`, `pattern`, plus `ansible_playbook_run`'s target and secret attributes | 04 | v1.x |
| `ansible_run` | data | Bounded read-back of a past run from the lineage and artifacts: status, rc, per-host stats, failed tasks, `set_stats`, optional jq/filtered events (sensitive by default) | `run_id` \| `artifacts_dir`; out `status`, `rc`, `stats`, `changed_hosts`, `failed_hosts`, `artifact_data`, `lineage` | 01 `ansible_run`, 02 `ansible_runner_artifacts`, 05 `ansible_run_lineage` | v1 |
| `ansible_runs` | list | Enumerates lineage runs (genealogy) for `terraform query` | `playbook`, `status`, `since` | 01, 05 | v1.x |
| `ansible_host` / `ansible_group` | list | Enumerate from an inventory source for import | `inventory_source`, `pattern` | 04 | v1.x |
| `ansible_vault` | ephemeral | Decrypt a vault file in memory | `file`, `password` (ephemeral input), `vault_id`; out `data`/`yaml` | 01, 04 | v1 |
| `ansible_vault_string` | ephemeral | Decrypt an inline `$ANSIBLE_VAULT` string | `content`, `password`, `vault_id`; out `plaintext` | 01 | v1 |
| `ansible_ssh_identity` | ephemeral | Supply a private key to runs without state | `private_key` source; out handle/PEM | 05 | v1 |
| `ansible_galaxy_server` | ephemeral | Short-lived Galaxy / Automation Hub token | `url`, `auth_url`, `offline_token` (write-only) | 03 | v1.x |
| `ansible_receptor_work_signing_key` | ephemeral | Signing key for receptor work, never persisted | `source` | 02 | v1.x (with receptor) |
| `ansible_known_hosts` | resource | Persist trust-on-first-use or supplied SSH host keys (replaces marshallford's computed `known_hosts`) | `entries`, `capture_from`, `reset_trigger` | 05 | v1.x |
| `ansible_modules` | data | Installed content for one scope: `controller`, `image` (by digest), or one `target` | `scope`, `image_ref`, `host_id`, `types`, `requirements` (for drift); out typed lists, `content_hash`, `drift` | 03 | v1.x |
| `ansible_receptor_node_config` | data | Renders receptor v1 YAML for control and worker nodes; the Docker provider mounts and deploys it | `role`, `node_id`, `listeners`, `peers`, `control_service`, `tls_*`, `work_commands`, `work_signing`, `work_verification`; out `config_yaml` | 02 | v1.x |
| `ansible_receptor_mesh` | data | Probe a live mesh: node IDs, work types, capacity | `endpoint`, `tls` | 02 | v1.x |
| `ansible_receptor_work_units` | list | Enumerate and clean up work units | `endpoint`, `tls`, `node` | 02 | v2 |
| `ansible_playbook_query` | ephemeral | Read-only gather run; results come back as ephemeral jq outputs (replaces marshallford's data source and ephemeral) | the run inputs plus `queries` | 05 | v2 |
| `ansible_content_install` | action | Install collections and roles into a POSIX controller path | `requirements`, `collections_path`, `execution_target` | 03 | v2 (EE path covers v1) |
| `ansible_target_packages` | action | Converge system, pip and PowerShell packages on targets via a provider-owned role | `inventory`, `system_packages`, `python_packages`, `powershell_modules` | 03 | v2 (expressible as a playbook run in v1) |
| `ssh_known_host`, `ssh_args` | function | Taken as-is from marshallford | — | 05 | v1.x |
| `ansible_drift_check` | data | Opt-in check-mode run at plan time | as for the run; out `changed_hosts` | 01 | **deferred**: running Ansible at plan time is risky, see Q7 |
| `ansible_lifecycle_hook` / `ansible_teardown` | resource | Destroy-time run fallback | — | 01, 05 | **dropped** if the 1.16 floor is accepted (Q1) |
| `ansible_playbook_run` companion resource | resource | Run whose results land in state in the same apply | — | 04 | **pending** Q2 |

Shared internal packages (not primitives): `runner/stream` (transmit/process codec), `runner/datadir` (private data dir builder), `runner/events` (job_events model), `exec/container` (Docker Engine API one-shot run), `exec/receptor` (receptor control-service client), `lineage` (reader).

---

## 4. Dependency graph

```mermaid
flowchart TD
  subgraph Docker["terraform-provider-docker (root-module wiring only)"]
    DImg["docker image build + push to local registry"]
    DMesh["receptor control + worker topology"]
    DTargets["target containers / hosts"]
  end

  subgraph Core["internal packages"]
    Stream["runner/stream codec"]
    DataDir["runner/datadir"]
    Events["runner/events"]
    ExecC["exec/container (Engine API)"]
    ExecR["exec/receptor"]
    Lineage["lineage reader"]
  end

  CR["data ansible_controller_runtime"]
  Req["data ansible_requirements"]
  Content["ansible_content"]
  EE["ansible_execution_environment"]
  Host["ansible_host"]
  Group["ansible_group"]
  GM["ansible_group_membership"]
  Inv["ansible_inventory"]
  Vault["ephemeral ansible_vault / _string"]
  SSHId["ephemeral ansible_ssh_identity"]
  KH["ansible_known_hosts"]
  RCfg["data ansible_receptor_node_config"]
  RMesh["data ansible_receptor_mesh"]
  RKey["ephemeral ansible_receptor_work_signing_key"]
  Run["action ansible_playbook_run"]
  Adhoc["action ansible_adhoc"]
  RunD["data ansible_run"]
  Runs["list ansible_runs"]
  Mods["data ansible_modules"]
  HL["list ansible_host / ansible_group"]

  Stream --> DataDir --> Events
  Req --> EE
  Content --> EE
  EE -- "context_path / containerfile" --> DImg
  RCfg -- "config_yaml" --> DMesh
  DImg -- "image digest" --> DMesh
  DTargets -- "addresses" --> Host
  Host --> Inv
  Group --> Inv
  GM --> Inv
  Host --> HL
  Group --> HL
  CR --> Run
  Inv --> Run
  Content --> Run
  Vault --> Run
  SSHId --> Run
  Inv --> KH
  KH --> Run
  DImg -- "image digest" --> Run
  DMesh -- "endpoint / TLS" --> RMesh
  RMesh --> Run
  RKey --> Run
  Events --> Run
  ExecC --> Run
  ExecR --> Run
  Run --> Adhoc
  Run -- "artifacts + lineage file" --> Lineage
  Lineage --> RunD
  Lineage --> Runs
  DImg -- "image digest" --> Mods
  Req --> Mods
```

Build order (internal → user-facing):

1. `runner/stream`, `runner/datadir`, `runner/events`. Gate: a golden capture of real `ansible-runner transmit | worker` bytes (Q5).
2. `ansible_requirements`, `ansible_content`, `ansible_execution_environment` → **Docker provider builds the base EE** (with the lineage plugin and receptor). Nothing that executes can be tested end-to-end before this.
3. `ansible_host`, `ansible_group`, `ansible_group_membership`, `ansible_inventory` (independent of 2). The ephemerals (independent).
4. `exec/container` plus the `ansible_playbook_run` action with the `container` target. Plus `ansible_controller_runtime`.
5. `lineage` reader plus `data ansible_run`.
6. The `local` target (POSIX only); `ansible_adhoc`; `ansible_known_hosts`; list resources; `ansible_modules`.
7. Receptor: `ansible_receptor_node_config` → **Docker provider deploys the mesh** → `exec/receptor`, `ansible_receptor_mesh`, the signing key, the receptor target.

Docker-provider dependencies: steps 2 (EE build), 4 (image digest; optionally target containers), and 7 (mesh deployment). All of them go through typed root-module values only; no imports.

---

## 5. Open questions for Jerry

1. **Terraform floor.** Accept **1.16** as the supported floor? It brings destroy triggers, `on_failure`, and correct action ordering, and lets us drop the destroy-time fallback resource. Or hold at 1.14 and ship `ansible_lifecycle_hook`? (04 §5; 01 Q1; 05 Q1)
2. **Results in the same apply.** Actions cannot output values. Is reading results back through `data ansible_run`, which arrives on the *next* plan, acceptable? Or do you want a companion `ansible_playbook_run` **resource** for "results needed now" cases? It would contradict "runs are actions, not resources" for that narrow case. (04 §1; 04 Q3)
3. **OpenTofu.** *(Accepted 2026-12-03, see 2.6 (b).)* Actions and list resources do not exist in any OpenTofu release, and both issues are pending-decision. Is "Terraform-only for runs; resources, data sources and ephemerals portable to OpenTofu ≥ 1.12" acceptable? (04 §5)
4. **Rendering the EE build context on Windows.** `ansible-builder create` is a POSIX Python tool. Options: (a) reimplement its Containerfile generation in Go (pure, works on Windows, risks drift from upstream); (b) run `ansible-builder create` inside a container (needs a container engine for a step that is otherwise pure); (c) emit only the v3 YAML and let the Docker provider run builder. Lane recommendation is implicitly (a); please decide. (02 §2, D5)
5. **Golden capture before code.** The runner stream framing (base64 zip followed by JSON lines) and receptor's submit reply shape were read from source, not captured. OK to make "capture real bytes from `ansible-runner transmit | worker`" the first implementation task? (02 "How far I got")
6. **Who runs the one-shot worker container?** Actions need synchronous stdin/stdout, so the Ansible provider must call the Docker Engine API itself (run only, never build). Does that respect the family's "decoupled" rule, given it is a client dependency and not a provider import? Or must container execution go only through receptor, which the Docker provider deploys? (02 Q8)
7. **Plan-time execution.** May any data source (`ansible_modules` with scope `image` or `target`, `ansible_drift_check`) start a container or connect to hosts during `plan`? Lane recommendation: allowed only for `ansible_modules`, behind an explicit opt-in; `ansible_drift_check` is deferred. (01 Q3; 03 Q5)
8. **Lineage on the POSIX `local` target.** The lineage plugin only exists inside our EE. Is it acceptable for `local` runs to have no lineage (with a warning)? Or should the provider require the plugin in the host venv, or forbid `local` altogether and make every target an EE? (02 §0.2)
9. **Provider name collision with upstream.** Both providers want type names like `ansible_host`, `ansible_inventory` and `ansible_playbook_run`. Keeping `ansible_host`/`ansible_group` keeps `cloud.terraform` working, but users cannot easily install both providers under the local name `ansible`. Accept the collision (we are a replacement), or choose a distinct prefix and give up cloud.terraform compatibility? (01 §2.3)
10. **Windows-target connection default.** Lane 3 recommends `psrp` first, `ssh` second (Server 2022+, OpenSSH ≥ 7.9), and `winrm` legacy only. This ordering is the lane's judgment; the Ansible docs do not rank the plugins. Confirm? (03 §3)
11. **PowerShell modules on targets.** No Ansible module uses PSResourceGet: `community.windows.win_psmodule` is PowerShellGet v2 only. Ship a provider-owned collection or role that wraps `Install-PSResource` through `ansible.windows.win_powershell`? (03 TL;DR)
12. **Base image family.** ansible-builder supports only RPM/dnf bases. Is a UBI-based base EE acceptable for the family, given the Docker provider may prefer Debian or Alpine elsewhere? (02 §0.5)
13. **`wsl` target.** Drop it from v1 entirely (recommended), or ship it as dev-only behind a flag? (03 TL;DR)
14. **Unverified items to settle by experiment rather than research:**
    - whether Terraform core still caps provider responses at 4 MB (01 §3);
    - whether Terraform 1.14.0 core honours `WriteOnly` on action attributes (04);
    - how OpenTofu reacts to a provider schema that contains actions (04);
    - whether pwsh installs cleanly on the UBI9 EE base (03);
    - whether `env/ssh_key` accepts multiple keys (01 Q6, 05 Q4).
