# 03: How does OpenTofu treat a provider whose schema has actions and list resources?

Up: [Experiments](README.md)

**Answer:** OpenTofu 1.13.8 (latest, 2026-11-04) and 1.12.11 install and load the provider without complaint. A configuration that uses only resources, data sources and ephemeral resources runs init, validate, plan, apply and destroy cleanly. `tofu providers schema -json` silently drops the action and list resource schemas. Any `action` block or `action_trigger` makes the **whole** configuration fail at parse time, `init` included. `-invoke` is not a tofu flag, and `tofu query` does not exist. A `.tfquery.hcl` file in the directory is ignored.

## Setup

| Item | Version |
|---|---|
| OpenTofu | 1.13.8 (`tofu_1.13.8_windows_amd64.zip`, SHA256 `8f01d1b523e770e0363207ec463b2fdb70f437405b261321533c8961f65297ba` checked against `tofu_1.13.8_SHA256SUMS`) and 1.12.11 (SHA256 `e568066584decfc67886bc97493acacb62c26ffcf81a62a7d7db17ece519ba49`), from github.com/opentofu/opentofu releases |
| Control | Terraform 1.17.1 |
| Provider | throwaway, [03-opentofu-schema/provider/main.go](03-opentofu-schema/provider/main.go): framework v1.19.0, protocol 6. Resource `exp03_thing` with identity `{name}`, list resource `exp03_thing`, data source `exp03_echo`, ephemeral `exp03_token`, action `exp03_ping` |
| Address | `example.local/jerrybalmer1/exp03` (one address for both tools, no registry involved) |

Install modes:

- **mirror**: a `filesystem_mirror` CLI config plus `init`. This is the path a registry user takes, because the binary is installed into `.terraform/`.
- **dev**: `dev_overrides`.

Root modules: **noaction** (resource, data source reading it, ephemeral, output), **withaction** (noaction plus `action "exp03_ping" "p"` and a `terraform_data` with `action_trigger`), and **query** (noaction plus `things.tfquery.hcl` holding a `list "exp03_thing" "all"` block).

## Command

```powershell
./docs/experiments/03-opentofu-schema/run.ps1 -Binary <tofu1.13.8>\tofu.exe, <tf1.17.1>\terraform.exe -WorkRoot $env:TEMP\exp03
./docs/experiments/03-opentofu-schema/run.ps1 -Binary <tofu1.12.11>\tofu.exe -WorkRoot $env:TEMP\exp03b
```

## Results

Exit codes. tofu 1.13.8 and 1.12.11 are identical, except for the wording of the `-invoke` error.

| Module | Command | tofu (mirror) | tofu (dev) | terraform 1.17.1 (both) |
|---|---|---|---|---|
| noaction | init | 0 | 1 (see below) | 0 |
| noaction | validate, plan, apply, destroy | 0 | 0 | 0 |
| noaction | providers schema -json | 0 | 0 | 0 |
| withaction | init, validate, plan, providers schema | **1** | **1** | 0 |
| withaction | apply -invoke=action.exp03_ping.p | **1** | **1** | 0 (`Actions: 1 to invoke`) |
| query | init, validate, plan | 0 | 0 (init 1) | 0 |
| query | query | **1** | **1** | 0 (lists `one`, `two`) |

`providers schema -json` keys for the provider:

- tofu 1.12.11 and 1.13.8: `data_source_schemas, ephemeral_resource_schemas, provider, resource_identity_schemas, resource_schemas`
- terraform 1.17.1: `action_schemas, data_source_schemas, ephemeral_resource_schemas, list_resource_schemas, provider, resource_identity_schemas, resource_schemas`

tofu `init` / `validate` / `plan` with an action (verbatim, 1.13.8; 1.12.11 is the same):

```
Error: Unsupported block type

  on main.tf line 21:
  21: action "exp03_ping" "p" {

Blocks of type "action" are not expected here.

Error: Unsupported block type

  on main.tf line 30, in resource "terraform_data" "trigger":
  30:     action_trigger {

Blocks of type "action_trigger" are not expected here.
```

`tofu apply -invoke=...`. On 1.13.8:

```
Error: Failed to parse command-line options

flag provided but not defined: -invoke
```

On 1.12.11:

```
Error: Failed to parse command-line flags

flag provided but not defined: -invoke
```

`tofu query`:

```
OpenTofu has no command named "query".
```

tofu `init` with `dev_overrides` (mode artefact, not caused by the schema; validate and plan then work without init):

```
Error: Failed to resolve provider packages

Could not resolve provider example.local/jerrybalmer1/exp03: could not
connect to example.local: failed to request discovery document: Get
"https://example.local/.well-known/terraform.json": dial tcp: lookup
example.local: no such host

Skip tofu init when using provider development overrides. It is not necessary
and may error unexpectedly.
```

The noaction plan on tofu opened and closed the ephemeral (`ephemeral.exp03_token.t: Opening... Close complete`), planned the resource, and apply produced `echo = "alpha"`.

## Conclusion

The provider can ship one binary for both tools. Having actions and list resources in the schema does not stop OpenTofu ≥ 1.12 from loading the provider, and resources, data sources and ephemeral resources work there. OpenTofu cannot run actions or list resources at all, and the failure is per configuration, not per resource. A module that contains even one `action` block or `action_trigger` cannot be `init`ed by OpenTofu. So the README must say that OpenTofu users write no `action` blocks: no playbook runs from OpenTofu. Example and module authors should keep actions in root modules or in Terraform-only modules, so reusable inventory, content and EE modules stay portable.
