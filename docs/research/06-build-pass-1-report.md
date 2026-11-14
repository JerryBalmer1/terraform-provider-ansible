# 06 — Build pass 1 report

Date: 2026-11-04. Spec: [00-synthesis.md](00-synthesis.md) and lane reports 01–05. Five lanes (A–E) ran in parallel in separate git worktrees, each starting from a shared skeleton and contract written first. They were then integrated serially into the main tree. Nothing was committed, pushed or tagged. The result is staged with `git add -A`.

Environment: Windows 11 (the controller is the Windows case from synthesis §2.1). It ran Go 1.27.0 (go.mod `go 1.25.8`), Terraform 1.17.1 (1.16.7 for the experiments), Docker Engine 29.5.3 (Docker Desktop, npipe) and Invoke-Build. No host Ansible was installed or used.

## 1. Summary

- **Every lane is done.** Two items are partial within their lanes: Galaxy in `ansible_content`, and the `pwsh_modules` role, which cannot be run without a Windows host.
- **All checks are green after integration:**
  - `go build ./...`, `go vet ./...`, `gofmt -l .` (empty), and golangci-lint v2.15.0 (`0 issues`).
  - `go test ./...`.
  - tfplugindocs generate and validate.
  - Every opt-in Docker suite (§7).
- **End-to-end acceptance passed** in `TestAccEndToEndBuildRunReadBack` on this Windows machine:
  1. `ansible_execution_environment` renders the context (UBI 9, Python 3.12, ansible-runner 2.4.3, lineage plugin).
  2. Plain `docker build` builds the image.
  3. `ansible_playbook_run` runs a localhost playbook through the Go codec in a one-shot worker container.
  4. `data.ansible_run` reads `status = successful`, `rc = 0`, `lineage_source = plugin`, per-host stats and `set_stats` data on the next plan.
- **One locked decision needed a protocol-level workaround** (decision 2, every action secret is WriteOnly). terraform-plugin-framework v1.19.0 rejects any value in a WriteOnly action attribute. The provider is served through a thin wrapper that drops only that diagnostic (§4.1). See open question 1.

## 2. Per-lane status

### Lane A — scaffold, pins, experiments: done

The coordinator wrote the skeleton and the contract before the lanes started. The Lane A agent did the rest.

- **Skeleton and contract:**
  - `go.mod` (module `github.com/JerryBalmer1/terraform-provider-ansible`, pins below), `main.go`, `internal/provider/provider.go`.
  - Per-lane registration files: `requirements_register.go` (C), `host_register.go` (D), `run_register.go` (E).
  - `provider_test.go`, `server.go` (added at integration).
  - The contract files `internal/runner/{stream,datadir,events}/*_contract.go`, `internal/exec/target_contract.go`, `internal/lineage/lineage_contract.go`.
- **Tooling:**
  - `GNUmakefile`, `.build.ps1` (Build/Lint/Test/Docs/TestAcc), `.golangci.yml`, `.gitignore`, `.goreleaser.yml`, `terraform-registry-manifest.json`.
  - `LICENSE`, `NOTICE`, `CHANGELOG.md`, `CLAUDE.md`, `README.md`.
- **CI:** `.github/workflows/{ci,release}.yml` (SHA-pinned; matrix terraform `1.16.x` and `latest`), `.github/dependabot.yml`.
- **Claude:**
  - `.claude/settings.json` and `.claude/hooks/block-git-write.ps1`.
  - `.claude/skills/{build-and-verify,docs,release-prep,report-template}/SKILL.md`.
  - The generated `.claude/skills/ansible-provider/SKILL.md`.
- **Docs generation:** `templates/*.md.tmpl`, `tools/tools.go`, `tools/genskill/{main.go,main_test.go}`, `examples/provider/provider.tf`.
- **Experiments:** `docs/experiments/README.md`, and for each of 01–03 a `.md` report plus a `run.ps1` and throwaway `provider/` module with its own `go.mod`.

**Skill generation:** the gns3 repository has **no** skill generator. Lane A checked `.build.ps1`, `scripts/`, `tools/`, `GNUmakefile` and `.claude/skills`. `tools/genskill` is new: `make docs` / `Invoke-Build Docs` renders `.claude/skills/ansible-provider/SKILL.md` from the front matter of the generated `docs/` pages.

### Lane B — runner codec against golden bytes: done

Files, all under `internal/runner/`:

- `README.md`: the observed framing, with hex excerpts.
- `datadir/datadir.go`, `datadir_test.go`.
- `stream/{stream.go,decode.go,unzip.go,zipwriter.go,pyjson.go}` and `stream/{golden,encode,decode,docker}_test.go`.
- `events/eventdata.go`, `eventdata_test.go`.
- `testdata/`:
  - `.gitattributes` (`* -text`) and `VERSIONS`.
  - `capture/{Containerfile,capture.sh,sorted_walk.py}`.
  - `{basic,secrets}/{input/,transmit.bin,worker.bin,processed/,processed-ls.txt,process.stdout}`.

Goldens were captured on `registry.access.redhat.com/ubi9/python-312@sha256:19e1e927…57067` with Python 3.12.15, ansible-core 2.21.6, ansible-runner 2.4.3 and OpenSSH 9.9p1.

- **Encode is not byte-exact, only because of deflate.** Python's zlib and Go's `compress/flate` produce different, equally valid, deflate bytes.
  - With the golden's deflate payloads substituted, the whole stream is byte-identical for both scenarios (`TestEncodeByteExactWithReplayedDeflate`).
  - Every zip header field except the compressed size matches.
  - Real `ansible-runner worker` accepts Encode's output (Docker test).
- **Decode reproduces `ansible-runner process`'s artifacts dir exactly** (file set and bytes) and emits every job event in order.
  - The worker's artifacts zip carries **no** job_events files. `process` and Decode both write them from the event lines.

### Lane C — content, requirements, EE: done (Galaxy partial; role untested on Windows)

Files:

- `internal/provider/{requirements_render,requirements_data_source,content_resource,execution_environment_compile,execution_environment_resource}.go`, with tests. Also `execution_environment_build_test.go` and `requirements_register.go`.
- `internal/builder/`:
  - `definition.go`, `render.go`, `context.go`, `builder_test.go`.
  - `NOTICE` and `.gitattributes`.
  - `scripts/`: vendored from ansible-builder 3.2.0 unmodified, Apache-2.0.
  - `testdata/{bare,minimal,deps,steps,options}/`.
- `internal/content/{content,git,archive}.go`, `content_test.go`, `network_test.go`.
- `roles/.gitattributes` and `roles/pwsh_modules/{defaults,tasks,meta,tests}/…`, `README.md`.
- Examples for `ansible_content`, `ansible_execution_environment` and `ansible_requirements`.

Results:

- **All 5 ansible-builder 3.2.0 goldens are byte-identical**, for the Containerfile and every context file.
- **The drift test** (`ANSIBLE_BUILDER_DRIFT=1`) runs real ansible-builder 3.2.0 (sdist sha256 `8cd86390…6212`) in `python:3.12-slim` and passes.
- **A real image build passes:** pwsh 7.6.9 with sha256 verified, Pester through Install-PSResource, receptor v1.6.9 and the lineage plugin. This settles synthesis item 14 ("pwsh installs cleanly on UBI9").

### Lane D — inventory and ephemerals: done

Files:

- `internal/provider/`:
  - `{host,group,group_membership,inventory}_resource.go`, `inventory_data_source.go`.
  - `inventory_{build,common,convert,helpers}.go`.
  - `{vault,vault_string,ssh_identity}_ephemeral.go`.
  - Tests for each, plus `host_upgrade_test.go`.
  - `host_register.go`.
- `internal/inventory/{model,render,ini,yaml,pattern,literal,shlex,connection}.go`, with tests, `UPSTREAM_DIFF.md` and `testdata/`.
- `internal/inventory/vault/{vault.go,vault_test.go,testdata/}`.
- Examples and `import.sh` files.

Results:

- Vault test vectors were produced by real ansible-vault (ansible-core 2.21.6): formats 1.1 and 1.2 with a vault_id, and an `encrypt_string` block.
- The INI parser and `rendered` match real `ansible-inventory --list` (golden).
- Upstream v1 and v0 state for `ansible_host` and `ansible_group` upgrades cleanly.
- A test proves `*_wo` values are absent from state.

### Lane E — execution and run readback: done (receptor is a stub by design)

Files:

- `internal/exec/`:
  - `errors.go`, `watchdog.go`, `watchdog_test.go`, `UPSTREAM_DIFF.md`.
  - `container/{container.go,container_test.go}`.
  - `local/{local.go,local_posix.go,local_windows.go,local_test.go}`.
  - `receptor/receptor.go`.
- `internal/lineage/`:
  - `lineage.go`, `lineage_test.go`, `testdata/{ok,failed}/`.
  - `plugin/{pyproject.toml,ansible_runner_lineage/__init__.py}` (embedded).
- `internal/provider/`:
  - `{run_common,playbook_run_action,playbook_run_sink,playbook_run_scrub,playbook_run_overlay,run_data_source,controller_runtime_data_source}.go` and `run_register.go`.
  - Tests: `run_fakes_test.go`, `playbook_run_action_test.go`, `playbook_run_e2e_test.go`, `run_data_source_test.go`.
  - `testdata/worker-{ok,failed}.stream`.
- Examples for the action and both data sources.

Results:

- **Lineage plugin verified in a real runner:** `transmit | worker | process` (runner 2.4.3) puts `lineage.json` into the processed artifacts.
- **Docker integration tests pass:** piping, timeouts, cancellation, and no leftover containers.

### Integration (coordinator)

New files:

- `internal/provider/server.go`: the WriteOnly-action wrapper (§4.1).
- `internal/provider/acceptance_e2e_test.go`.
- `internal/provider/testdata/.gitattributes`.
- This report.

Edits:

- `main.go`: serves through `tf6server.Serve` and the wrapper; `-debug` uses `WithManagedDebug`.
- `provider_test.go`: the test factory uses the wrapper.
- Removed Lane E's temporary wrapper copy `run_writeonly_test.go` and the duplicate `hclPath` helper.
- Merged `go.mod`.
- Fixed the action example to use real attribute names.
- Fixed 53 golangci-lint findings across the lanes (§3).

## 3. Contract changes at integration

The contract was written by the coordinator, acting as Lane A, before the lanes started, and Lane A's interfaces won. Lanes needed no signature changes; all five coded to the contract.

1. **`stream.Decode` gained variadic `...DecodeOption` (`WithArtifactsDir`).** It was added before the lanes started, because the brief's signature had nowhere to say where artifacts go. `Decode(ctx, r, sink)` still compiles.
   - At integration its documentation was corrected: the directory *is* `artifacts/<ident>/`, since Decode does not append the ident.
   - `Result.RC` is `stream.RCUnknown` (-1) when the stream has no rc file.
2. **`datadir.DataDir` gained `Ident`, `Playbook`, `VaultPassword`, `VaultID` and `Kwargs`,** added before the lanes started.
   - The transmit header needs ident, playbook and kwargs.
   - The vault password needs a non-envvars home. It becomes `env/vault_password`, referenced as `--vault-id <id>@../env/vault_password` in `env/cmdline`.
3. **The `suppress_env_files` comment was corrected** (Lane B finding, measured). The contract and synthesis D6 said `suppress_env_files` in `env/settings` suppresses env leakage. In runner 2.4.3 it does nothing from `env/settings`; runner honours it only as the transmit kwarg, which Encode always sends.
   - Even as a kwarg it does **not** stop the worker environment appearing in the `starting` status and `artifacts/<ident>/command`.
   - The action therefore deletes `command` and `env.list` from returned artifacts, and never persists the starting status.
4. **No change, but recorded:** `lineage.Record` stays as in the contract. Lane E's extra fields (`unreachable_hosts`, `failed_tasks`, `artifact_data`, `source`, …) live in `lineage.Extra`, returned by `lineage.ReadExtra`.
5. **Lint config:** the misspell locale `US` was removed so British spellings, used throughout the research docs and code comments, pass. Real misspellings are still caught.

## 4. Departures from the synthesis table

### 4.1 Secrets on `ansible_playbook_run` (decision 2): protocol wrapper

- **What experiment 02 found:** terraform-plugin-framework v1.19.0 hard-codes `WriteOnlyAttributesAllowed: false` in `internal/fwserver/server_validateactionconfig.go`. Any non-null WriteOnly action value then fails with `WriteOnly Attribute Not Allowed`. The line is unchanged on the framework's `main` branch as of 2026-11-04.
- **Terraform core is not the problem.** On 1.16.7 and 1.17.1, core accepts ephemeral values in WriteOnly action attributes and keeps them out of the plan file, `show -json`, state, stdout and trace logs.
- **What we do:**
  - `internal/provider/server.go` wraps the framework's protocol 6 server and drops exactly that diagnostic. It forwards the action **and** list-resource RPCs; `tf6server` type-asserts each separately, so a narrower wrapper would hide list resources.
  - It is not a mux: there is one framework server underneath.
  - Remove it when the framework allows WriteOnly action attributes.
- **Caveat:** Terraform does **not** scrub a *non-ephemeral* value given to a WriteOnly action attribute. It is stored in the plan protobuf under `action_invocations[].config_values`.
  - Every secret attribute's description, the README and the skill tell users to pass ephemeral values only.
  - The provider cannot detect a literal.

### 4.2 Other departures

| Area | Synthesis | Built | Why |
|---|---|---|---|
| `ansible_host.connection {}` | block | `connection_options = {...}` object | Terraform reserves `connection` as a root attribute name and refused the schema (Lane D) |
| `ansible_host.groups` | set | list | Matches upstream v1.5.0 state and `groups[0]` usage |
| Windows connection default | psrp > ssh > winrm | `type` unset + `windows = true` → psrp; otherwise ssh; winrm never automatic | Implements decision 10 as a simple rule; ssh + windows also sets `ansible_shell_type: powershell` |
| Host `*_wo` secrets | on `ansible_host` | Implemented and write-only, but cannot reach runs | Terraform passes write-only values only during that resource's own apply. Runs take secrets through their own write-only `ssh_private_key`, `become_password`, `connection_password`, `vault_password`, `secret_extra_vars` and the new `host_secrets` map (open question 3) |
| `ansible_inventory` | `hosts`, `groups`, `sources` | Adds `name` (identity), `group_memberships`, `variables`; inputs are dynamic lists accepting resource objects or names | Lets `hosts = [ansible_host.web]` work without unknowns propagating into `rendered` |
| Ephemeral `ansible_vault` / `ansible_vault_string` inputs | `file`, `password` | `vault_file`, `vault_password`, `vault_password_file`, `vault_id` (upstream names) | Decision 9: names match upstream v1.5.0 so migration is a provider swap. Password *scripts* are read as data, not executed |
| Upstream vault **data sources** and the SDKv2 `ansible_vault` resource | — | Not implemented | They put plaintext in state |
| `ansible_playbook_run` `check`, `diff` | `check`, `diff` | `check_mode`, `diff_mode` | Upstream names (decision 9). Also added `force_handlers`, `flush_cache`, `host_key_checking`, `vault_id`, write-only `connection_password` and `host_secrets` |
| `ansible_playbook_run` `target.container.image_digest` | `image_digest` | `image` (digest, image ID or tag; an unpinned tag warns) plus `network` | A locally built EE has only an image ID; `network` is needed to reach target containers |
| `ansible_playbook_run` `inventory` | — | Inventory **content** (YAML or JSON string), e.g. `ansible_inventory.lab.rendered` | One input, no path handling on Windows |
| Upstream `playbooks`, `inventories`, `*_file` inputs, `vault_ids`, `extra_vars_files`, connection flags | — | Dropped (see `internal/exec/UPSTREAM_DIFF.md`) | Single playbook per action; files are replaced by write-only values; connection flags belong in inventory |
| `target.receptor` | v1 | Schema present; configuring it is a ValidateConfig error | Decision 6: receptor is a later phase |
| `ansible_run` | `run_id` \| `artifacts_dir` | Same; a missing run gives `found = false` (no error). `lineage`, `artifact_data`, `query_result` are Sensitive. Extra outputs `dir`, `playbook`, `started`, `finished`, `lineage_source`, `unreachable_hosts` | The first plan before any run must not fail |
| `ansible_controller_runtime` | out `os`, `valid`, `reason`, `engine_version` | Adds `arch`, `engine_api_version`, `engine_os`, `lineage_plugin`; inputs `runner_path` and `require_valid` (default false: report via `valid`; true: an invalid runtime is an error). `local` on Windows is always a plan-time error on the action | A data source that errors would break plans on machines that only render content |
| `ansible_execution_environment` | `ansible_core`/`ansible_runner` optional | Required strings, no defaults | The provider never chooses pins |
| `ansible_execution_environment` base image | RPM family | Known non-RPM images (Debian, Ubuntu, Alpine, SUSE, distroless, official `python`/`node`/`golang`) are a plan-time error; unrecognised images warn | Decision 12 |
| `ansible_execution_environment` PowerShell | extension compiled away | Compiled into `additional_build_files` (under `.terraform-provider-ansible/…`, supplied in memory) and the first `append_final` steps; pwsh comes from the portable glibc tarball, not the RPM | The tarball covers x64 and arm64; running plain ansible-builder on `definition_yaml` alone would warn that the in-memory files are missing |
| `ansible_execution_environment` `context_path` default | — | Content-addressed `<UserCacheDir>/terraform-provider-ansible/ee/<sha[:16]>` | Deterministic; see open question 9 |
| `ansible_requirements` | per doc 03 | Adds `powershell_modules_json`, `galaxy_cfg` (no credentials), `galaxy_install_args`, `warnings`. Not built: `*_file` inputs, `connection_plugins`, typed per-entry outputs | Scope |
| `ansible_content` galaxy | v1 | Partial: anonymous access, published distribution, v3 `index/.../versions/<v>/`, sha256 verified. Remote git has no authentication | Scope; ansible.posix 2.0.0 fetched live |
| `ansible_run` `jq` | `jq` | `query` input, `query_result` output (always a JSON array, at most 1 MiB) | Bounded |
| `run_id` | — | Required pattern `^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`. Defaults to random, so `ansible_run` finds a run by name only when `run_id` is set. Re-running a `run_id` replaces its directory | Actions have no state in which to remember a generated id |
| `artifacts_dir` default | — | `.terraform/ansible/runs` under the working directory | Keeps artifacts beside the configuration |
| Secrets scrubbing | — | Every secret string of 4 or more characters is masked in all returned artifact files, progress lines and diagnostics | Defence in depth: a playbook can print a secret |

## 5. Experiment results

Full write-ups: [docs/experiments/](../experiments/README.md).

### 01: is there a 4 MB response cap?

- **Setup:** Terraform 1.16.7 and 1.17.1, throwaway framework v1.19.0 provider over protocol 6.
- **Sizes:** 1, 2, 3.9, 4, 4.1, 8, 16 and 64 MiB.
- **Steps exercised:** data source read at plan, resource apply, refresh, a single action progress message, destroy.
- **Result: every step passed at every size on both versions.**
- **Timings at 64 MiB (1.17.1):** apply 9 s, refresh 16.3 s, action 10.7 s, destroy 43.6 s, state file 67,109,457 bytes.
- **Limit from source (not measured):** the effective ceiling is terraform-plugin-go's 256 MiB gRPC limit. Nothing above 64 MiB was tested because of available RAM.
- **Effect:** `ansible_run` still bounds its output, for speed and not because of the protocol.

### 02: WriteOnly on an action attribute

Same results on 1.16.7 and 1.17.1.

| Value given | Outcome |
|---|---|
| Any value, with the framework as released | Fails with `WriteOnly Attribute Not Allowed` |
| Ephemeral value, diagnostic bypassed | Reaches Invoke (sha256 verified); absent from the plan file, `show -json`, state, stdout and `TF_LOG=trace` |
| Literal value in the WriteOnly attribute, bypassed | **Present** in the plan file and in `show -json` under `action_invocations[].config_values` |
| Plain (non-WriteOnly) attribute | Clear text in the plan file and `show -json`; absent from state and trace logs |
| Ephemeral value in a plain attribute | Rejected by core: `Ephemeral values are not valid for "normal", because it is not a write-only attribute and must be persisted to state.` |

Separately, config literals are always present in the plan file's `tfconfig/` snapshot.

### 03: OpenTofu and this schema

- **Versions:** tofu 1.13.8 (latest) and 1.12.11.
- **What works:** the provider loads. A configuration without actions runs init, validate, plan, apply and destroy, and the ephemeral opens and closes.
- **Schema:** `tofu providers schema -json` silently drops `action_schemas` and `list_resource_schemas`.
- **Any `action` or `action_trigger` block fails the whole configuration, including `init`:**
  ```
  Error: Unsupported block type ... Blocks of type "action" are not expected here.
  ```
- **Other commands:** `-invoke` fails with `flag provided but not defined: -invoke`, and `tofu query` with `OpenTofu has no command named "query".`
- **Effect:** one binary serves both tools, and the README documents the limits.

## 6. Test inventory

- **Default (`go test ./...`, no Docker, no Ansible):**
  - Unit tests and `resource.UnitTest` tests under Terraform 1.17.1.
  - Goldens for runner, builder, inventory and vault.
  - Fake-target action tests.
  - A write-only-absent-from-state test.
- **Opt-in:**

| Variable | Test |
|---|---|
| `ANSIBLE_RUNNER_DOCKER_TEST=1` | Encode → real `ansible-runner worker` round trip (Lane B) |
| `ANSIBLE_BUILDER_DRIFT=1` | Real ansible-builder 3.2.0 `create` vs the Go render (Lane C) |
| `ANSIBLE_EE_BUILD=1` | Real image build plus probe: pwsh, receptor, plugin (Lane C) |
| `ANSIBLE_EXEC_DOCKER_TEST=1` | Container target against busybox: piping, timeouts, cancellation, cleanup (Lane E) |
| `ANSIBLE_E2E_IMAGE=<img>` | Action plus `ansible_run` against a prebuilt EE (Lane E) |
| `TF_ACC=1 ANSIBLE_ACC_E2E=1` | **Integration e2e:** render EE → docker build → run → read back |
| `CONTENT_NETWORK=1` | Live Galaxy and GitHub fetches (Lane C) |

## 7. Test results at integration

**No test fails.** Every package reported `ok` in two runs:
- `go test ./... -count=1`;
- the same with `TF_ACC=1 ANSIBLE_ACC_E2E=1 ANSIBLE_RUNNER_DOCKER_TEST=1 ANSIBLE_EXEC_DOCKER_TEST=1 ANSIBLE_BUILDER_DRIFT=1 ANSIBLE_E2E_IMAGE=tfansible-test-ee:dev`.

A verbose rerun of the gated tests confirmed they ran and did not skip:

```
--- PASS: TestAccEndToEndBuildRunReadBack (8.93s)   # 53.35s on the first, uncached run
--- PASS: TestPlaybookRunActionRealCodec (1.71s)
--- PASS: TestPlaybookRunE2EContainer (7.14s)
--- PASS: TestDockerWorkerRoundTrip (7.66s)
--- PASS: TestDrift (22.99s)
--- PASS: TestDockerPipesStdinToStdout (0.72s)
--- PASS: TestDockerEnvAndExitCode (0.63s)
--- PASS: TestDockerIdleTimeout (3.49s)
--- PASS: TestDockerJobTimeout (5.11s)
--- PASS: TestDockerContextCancel (7.25s)
--- PASS: TestDockerProbe (0.01s)
--- SKIP: TestExecutionEnvironmentDockerBuild (0.00s)   # ANSIBLE_EE_BUILD not set at integration
```

Some tests were not run at integration:
- `TestExecutionEnvironmentDockerBuild`, which needs PyPI, Galaxy, GitHub releases and PSGallery. Lane C ran it and it passed.
- `CONTENT_NETWORK=1`. Lane C ran it and it passed.

Static checks:
- golangci-lint v2.15.0 reports `0 issues`. Before the fixes it reported 53, across Lanes B–E:
  - 28 were misspell UK spellings, resolved by the config change in §3;
  - the rest were errcheck, errorlint, staticcheck and unused.
- One lint "fix" introduced a variable-shadowing bug in `datadir.shellQuote` that would have stopped all quoting. It was caught during integration, fixed, and covered by the new `TestShellQuoteQuotesUnsafe`.
- `go vet` and `gofmt -l .` are clean.
- `Invoke-Build Docs` (tfplugindocs generate and validate, then genskill) succeeded: 15 pages, under `docs/{resources,data-sources,ephemeral-resources,actions}/`.
- `terraform fmt -check -recursive examples` is clean.
- `goreleaser check` was not run because goreleaser is not installed; CI runs it.

Leftover on this machine: image `tfansible-test-ee:dev`, which Lane E built for `ANSIBLE_E2E_IMAGE`. Remove it with `docker rmi tfansible-test-ee:dev`. The integration test removes its own image, `tfpa-acc-e2e:pass1`.

## 8. Dependencies added (go.mod)

- **Direct:**
  - `terraform-plugin-framework v1.19.0`, `terraform-plugin-go v0.31.0`, `terraform-plugin-testing v1.16.0`, `terraform-plugin-framework-validators v0.19.0`, `terraform-plugin-docs v0.25.0` (tools).
  - `hashicorp/go-version v1.9.0`: plugin-testing has `tfversion` constants only up to 1.15.0.
  - `github.com/moby/moby/client v0.6.2` and `moby/moby/api v1.56.1`: `docker/docker` stops at v28.5.2+incompatible.
  - `containerd/errdefs v1.0.0`.
  - `github.com/itchyny/gojq v0.12.20`.
  - `github.com/go-git/go-git/v5 v5.19.2`: **pinned**, because v5.19.3 needs Go 1.26.
  - `golang.org/x/crypto`, `gopkg.in/yaml.v3`.
- **Indirect bumps:** `go mod tidy` raised x/sys, x/net, x/text, x/tools, `mattn/go-isatty`, `go-runewidth` and `yaml.v2`. `go 1.25.8` is unchanged.

## 9. Notes for build pass 2

- **Receptor:**
  - `internal/exec/receptor` is a stub returning `exec.ErrNotImplemented`.
  - The `target.receptor` schema exists, and its models are kept with `//nolint:unused`.
  - The EE can already include receptor v1.6.9 (`include_receptor`).
  - Still needed: `ansible_receptor_node_config`, the control-service client (submit → stream → results), work signing, and `ansible_receptor_mesh`.
  - The stream codec is unchanged: receptor carries the same transmit and worker bytes.
- **`ansible_adhoc`:**
  - Reuse `playbook_run_action.go`'s DataDir building, Target and sink.
  - The transmit kwargs already include `module`, `module_args` and `host_pattern` (Lane B's kwargs table).
  - Run `binary` stays null.
- **`ansible_known_hosts`:** the run currently exposes `host_key_checking`.
  - The resource should render a `known_hosts` file into the data dir (`env/` is not the place; use a project-relative file plus `ANSIBLE_SSH_ARGS` / `UserKnownHostsFile`).
  - TOFU capture needs a run, so it is an action or a resource with a run.
- **List resources:**
  - `ListResources` returns an empty slice; `server.go` already forwards list RPCs.
  - `ansible_runs` can reuse `lineage.ReadExtra` over `artifacts_dir`.
  - `ansible_host` and `ansible_group` lists can reuse `internal/inventory`'s parsers.
- **`ansible_modules`** (opt-in plan-time, decision 7): needs a short worker run of `ansible-doc --list --json` or `ansible-galaxy collection list --format json` in the EE. `exec/container` supports a custom `RunOpts.Args`.
- **Framework:**
  - Track the framework issue for WriteOnly action attributes and delete `server.go`'s wrapper when it is fixed.
  - The `ProviderServerWith*` interfaces are deprecated in plugin-go v0.31.0. When they are folded into `ProviderServer`, simplify `fullServer`.
- **Lane B suggestions not yet in the contract:**
  - add `DataDir.Entries()` (paths, modes, order);
  - add `JobExplanation` and `ResultTraceback` to `events.Status`;
  - Encode refuses `Kwargs` that belong in DataDir fields.
- **Docker:**
  - Docker contexts (for example `desktop-linux`) are not resolved; `DOCKER_HOST` or the default npipe/socket is used.
  - Private-registry pull authentication is not implemented.
  - Pull-if-missing is untested; no images were deleted to test it.
- **The `local` target** has not been run against a real host ansible-runner. Only the POSIX `cat`/`sh` tests ran, in a `golang:1.25` container. `LineagePluginInstalled` is untested.
- **Lineage plugin install:** Lane C's EE installs it with an isolated pip build, which fetches setuptools from PyPI during the image build (verified working). Lane E recommended `--no-build-isolation` for offline builds, but that flag depends on setuptools being present in the base. Settle this when offline EE builds matter.

## 10. Open questions

1. **WriteOnly wrapper.** Accept `internal/provider/server.go`, which drops the framework's `WriteOnly Attribute Not Allowed` diagnostic, as the way to meet decision 2 until the framework is fixed? The alternatives are:
   - (b) keep secrets off the action and resolve references at Invoke;
   - (c) wait for upstream.

   Should we also file the framework issue?
2. **Literal secrets in saved plans.** Terraform stores a non-ephemeral value given to a WriteOnly action attribute in the saved plan. Docs warn about it, but the provider cannot detect it. Is documentation enough?
3. **Host `*_wo` attributes.** They are write-only on `ansible_host` but can never reach a run. Keep them for upstream compatibility (with a warning, as now), or drop them? Runs now have `host_secrets = { host = { var = value } }` (write-only), rendered as an in-memory `host_vars` file.
4. **Secrets in parsed inventories.** `data.ansible_inventory`'s `hosts`/`groups` outputs are not sensitive, so that `for_each` keeps working. An `ansible_password` in a parsed static inventory therefore lands in state. Accept it, as with any data source, or make them sensitive?
5. **The fixture ssh key.** `internal/runner/testdata/secrets/input/env/ssh_key` is a real-format ed25519 private key generated only for that golden (comment `FAKE-test-key-not-a-secret`). GitHub push protection or secret scanners may flag it. Keep it, or generate it at test time and give up byte-reproducing that golden?
6. **Upstream migration.** The README says `terraform state replace-provider` and to check the plan. Lane D tested state upgrades for `ansible_host` and `ansible_group` from upstream v0 and v1 JSON, but not a live `replace-provider` against real upstream state. Run that before 0.1.0?
7. **Missing upstream types.** Upstream's vault data sources and SDKv2 `ansible_vault` resource are not implemented because they put plaintext in state. Confirm they stay out.
8. **`run_id` default.** Random by default means `data.ansible_run` cannot find a run unless `run_id` is set. Should `run_id` be required, or derived from something stable?
9. **Shared EE context directory.** Two `ansible_execution_environment` resources with identical content share the default content-addressed directory, so destroying one makes the other re-create on its next refresh. Make the default per-resource?
10. **The `pwsh_modules` role** is unverified on Windows: `Install-PSResource -Quiet` on Windows PowerShell 5.1, and how `Get-InstalledPSResource` handles NuGet ranges. It needs a Windows target to test. Who supplies one?
11. **Experiment 01 above 64 MiB** was not run (memory). Is the 256 MiB ceiling from source good enough?
12. **CLAUDE.md "Facts state their sources" rule.** Lane A added it; it is not a gns3 rule. Keep it?
13. **`make` is not installed** on this machine. `.build.ps1` (Invoke-Build) covers Build, Lint, Test, Docs and TestAcc. Is the GNUmakefile still wanted, for CI and POSIX users?

## 11. Decisions after review (2026-11-04)

Jerry answered open questions 1, 3, 5 and 8. All four answers are implemented and staged.

| Q | Decision | What changed |
|---|---|---|
| 1 | Keep the WriteOnly wrapper and file the framework issue. Add a test that says when to remove the wrapper | Filed [hashicorp/terraform-plugin-framework#1334](https://github.com/hashicorp/terraform-plugin-framework/issues/1334). `internal/provider/server_test.go` has three tests: `TestFrameworkStillRejectsWriteOnlyActionAttributes` runs the unwrapped framework server against a minimal write-only action and fails, citing #1334, once the framework stops emitting the diagnostic; `TestWriteOnlyActionServerDropsOnlyThatDiagnostic` checks the wrapper keeps every other diagnostic; `TestProtocol6ServerForwardsListResources` checks it still forwards list-resource and action RPCs |
| 3 | Drop the `*_wo` attributes from `ansible_host` | Removed `password_wo`, `private_key_wo` and `become_password_wo` with their `_version` attributes, and the inventory's plan warning about them. A configuration that still sets one now fails validation with `Unsupported argument` (`TestAccHost_noSecretAttributes`). Migration: move the value to `host_secrets` on `ansible_playbook_run`; see README, CHANGELOG and `internal/inventory/UPSTREAM_DIFF.md`. Upstream v1.5.0 never had these attributes, so migrating from upstream is unaffected |
| 5 | Generate test keys at runtime | Deleted `internal/runner/testdata/secrets/input/env/ssh_key`. Recaptured the `secrets` golden with the same pinned image (`tpa-runner-capture`, runner 2.4.3), without the key and without the playbook's `ssh-add -l` task. `stream.TestDockerWorkerSSHKey` (opt-in) generates an ed25519 key, checks that ssh-agent loads it in a real worker, and checks the key appears in neither the worker output nor the artifacts. Golden coverage of the `verbose` event moved there too, because the "Identity added" line was the only golden verbose event. `playbook_run_action_test.go` no longer contains an armored fake key. The tree now has no `BEGIN … PRIVATE KEY` block |
| 8 | Make `run_id` required | `run_id` is `Required` and the random default is gone. The description and examples use `"${var.env}-site-${random_id.site_run.hex}"` with `random_id` keepers tied to the trigger. They also explain why `timestamp()` won't work: it changes on every plan, so the next plan's `data "ansible_run"` could never name the run. The "missing run_id" validation case is covered |

Checks run after these changes: `Invoke-Build Build, Lint, Test` PASS. `Invoke-Build TestAcc` with `ANSIBLE_ACC_E2E=1` and `ANSIBLE_E2E_IMAGE` set PASS (28 TestAcc tests, including the end-to-end test). The opt-in Docker suites PASS: runner round trip and SSH key, the container target, builder drift, the action e2e and the real codec. `Invoke-Build Docs` regenerated `docs/` and the skill.

Questions still open: 2, 4, 6, 7, 9, 10, 11, 12, 13.
