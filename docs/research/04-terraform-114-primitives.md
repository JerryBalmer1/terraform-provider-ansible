# Lane 4: Terraform 1.14+ primitives and the plugin-framework contract

Research date: 2026-11-04. Scope: actions, ephemeral resources, write-only attributes, list resources and `terraform query`, resource identity, the version and compatibility matrix, and a provider skeleton. Sources are public and linked inline, and every number, version, or behavior has a URL in "What I found".

> **Headline for the orchestrator.** Running playbooks as actions is technically sound in Terraform ≥ 1.14, but it has three hard limits.
>
> 1. **Actions return diagnostics and progress messages only.** They cannot write state, set computed attributes, or produce values that other config can reference.
> 2. **Ephemeral values (for example, decrypted vault material) can go into an action only through attributes marked `WriteOnly`.** HashiCorp closed the request to relax this as "not planned".
> 3. **OpenTofu has no actions and no list/query.** Both features are still `pending-decision` upstream, with no timeline.
>
> If any consumer needs data back from a run (facts, the changed count, a rendered file, a run ID for drift), an action can't supply it. We need a companion managed resource, or a data source that reads runner artifacts on the *next* plan. See §1.6 and §8.

---

## 1. Actions

### 1.1 Go contract (terraform-plugin-framework v1.19.0, verified against the source at the `v1.19.0` tag)

Package `github.com/hashicorp/terraform-plugin-framework/action`, with schema package `github.com/hashicorp/terraform-plugin-framework/action/schema`.

```go
type Action interface {
    Schema(context.Context, SchemaRequest, *SchemaResponse)
    Metadata(context.Context, MetadataRequest, *MetadataResponse)
    Invoke(context.Context, InvokeRequest, *InvokeResponse)
}
type ActionWithConfigure interface {
    Action
    Configure(context.Context, ConfigureRequest, *ConfigureResponse)        // req.ProviderData any
}
type ActionWithModifyPlan interface {
    Action
    ModifyPlan(context.Context, ModifyPlanRequest, *ModifyPlanResponse)
}
type ActionWithConfigValidators interface {
    Action
    ConfigValidators(context.Context) []ConfigValidator
}
type ActionWithValidateConfig interface {
    Action
    ValidateConfig(context.Context, ValidateConfigRequest, *ValidateConfigResponse)
}

type InvokeRequest  struct { Config tfsdk.Config }
type InvokeResponse struct {
    Diagnostics  diag.Diagnostics
    SendProgress func(event InvokeProgressEvent) // provided by framework; call many times
}
type InvokeProgressEvent struct { Message string }

type ModifyPlanRequest  struct { Config tfsdk.Config; ClientCapabilities ModifyPlanClientCapabilities }
type ModifyPlanClientCapabilities struct { DeferralAllowed bool }   // experimental
type ModifyPlanResponse struct { Diagnostics diag.Diagnostics; Deferred *Deferred } // Deferred experimental
```

Source: <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/action/action.go>, <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/action/invoke.go>, <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/action/modify_plan.go>, <https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/action>.

Key points:

- **Action schema.** `action/schema.Schema` has `Attributes`, `Blocks`, `Description`, `MarkdownDescription`, and `DeprecationMessage`. Attributes have `Required`, `Optional`, `Validators`, `CustomType`, and **`WriteOnly`**. They have **no `Computed`, `Sensitive`, `Default`, or plan modifiers**: `IsComputed()` and `IsSensitive()` are hard-coded to `false` (<https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/action/schema/string_attribute.go>). `WriteOnly` was added in framework v1.17.0 (<https://github.com/hashicorp/terraform-plugin-framework/releases/tag/v1.17.0>). Because there is no `Sensitive`, a non-write-only attribute is stored in the plan file in clear text. Secrets must be write-only.
- **Configure.** It is not called during `terraform validate`, because offline validation has no provider configuration. Always nil-check `ProviderData` (<https://developer.hashicorp.com/terraform/plugin/framework/actions/implementation>).
- **ModifyPlan.** It can only validate, emit diagnostics, or defer. "Actions are currently not able to propose resource state modifications during the plan" (same URL). Example: terraform-provider-local's `local_command` action uses `ModifyPlan` to run `exec.LookPath` at plan time (<https://github.com/hashicorp/terraform-provider-local/blob/main/internal/provider/action_local_command.go>).
- **Invoke.** "Actions can only return diagnostics and progress messages" (<https://developer.hashicorp.com/terraform/plugin/framework/actions/implementation>).
  - On the wire, `InvokeAction` is a server-streaming RPC whose events are `Progress{message}` or `Completed{diagnostics}`, and nothing else (<https://github.com/hashicorp/terraform-plugin-go/blob/v0.31.0/tfprotov6/internal/tfplugin6/tfplugin6.proto>, protocol 6.11).
  - `SendProgress` messages are sent "immediately" to Terraform for the console or HCP Terraform (<https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/action/invoke.go>).
  - HashiCorp's own local provider batches stdout into one progress message. Its reason: "each progress message gets a prefix per line, so it'd be difficult to read without batching lines together with an arbitrary time interval" (<https://github.com/hashicorp/terraform-provider-local/blob/main/internal/provider/action_local_command.go>).
  - **Implication for us:** stream ansible-runner events (one per task or play recap, or batched every N seconds), not raw stdout lines.
- **Registration.** `provider.ProviderWithActions { Actions(context.Context) []func() action.Action }`. Provider data is passed via `ConfigureResponse.ActionData` (<https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/provider>).

### 1.2 Lifecycle (plan, then invoke)

- **RPCs:** `ValidateActionConfig`, then `PlanAction` (framework `ModifyPlan`), then `InvokeAction` (stream) (<https://github.com/hashicorp/terraform-plugin-go/blob/v0.31.0/tfprotov6/internal/tfplugin6/tfplugin6.proto>).
- **Plan files.** Action plans are stored in the plan file, which is the stated reason ephemeral values are restricted (<https://github.com/hashicorp/terraform/issues/38390>).
- **Ordering.** Terraform 1.16.0 fixed "Actions are now invoked with respect to all resource dependencies" (<https://github.com/hashicorp/terraform/blob/v1.16/CHANGELOG.md>). Before that, a reported bug had `after_create`/`after_update` actions firing before the target instance finished (search result for hashicorp/terraform bug reports; I did not open the exact issue). **This argues for a 1.16 floor.**

### 1.3 How actions are triggered from configuration

```hcl
action "ansible_playbook" "site" {
  config {
    playbook  = "${path.module}/site.yml"
    inventory = ansible_inventory.lab.path
    extra_vars = { node = caller.id }   # `caller` only when triggered via action_trigger
  }
  # count / for_each / provider meta-arguments are supported
}

resource "terraform_data" "site_rev" {
  input = filesha256("${path.module}/site.yml")
  lifecycle {
    action_trigger {
      events     = [after_create, after_update]   # also before_create, before_update, before_destroy, after_destroy
      condition  = var.run_ansible                 # optional
      actions    = [action.ansible_playbook.site]  # ordered list
      on_failure = halt                            # halt (default) | continue | taint
    }
  }
}
```

- **`action` block.** Arguments are `config {}`, `count`, `for_each`, and `provider`. `caller` "represents the value of a resource instance invoking the action from an `action_trigger`" (<https://developer.hashicorp.com/terraform/language/block/action>, <https://developer.hashicorp.com/terraform/language/invoke-actions>).
- **`action_trigger`.** Arguments are `events` (required), `condition` (optional), `actions` (required, ordered), and `on_failure` (optional) (<https://developer.hashicorp.com/terraform/language/meta-arguments/lifecycle>).
  - The documented event set is `before_create`, `after_create`, `before_update`, `after_update`, `before_destroy`, and `after_destroy` (same URL).
  - The **destroy events and `on_failure` modes arrived in Terraform 1.16.0**: "Resource action triggers can now use `on_failure` modes of `halt`, `taint`, or `continue`" and "Actions can now use `before_destroy` and `after_destroy` events" (<https://github.com/hashicorp/terraform/blob/v1.16/CHANGELOG.md>). On 1.14 and 1.15 only the four create/update events are available. I don't know what failure semantics 1.14 had beyond halting.
  - `action_trigger` is valid only in `resource` blocks. Using it in `data` or `ephemeral` lifecycles crashed until 1.15.1, which now rejects it (<https://github.com/hashicorp/terraform/blob/v1.15/CHANGELOG.md>).
  - `after_update` also fires when Terraform detects drift on the triggering resource (<https://developer.hashicorp.com/terraform/language/invoke-actions>).
- **CLI.** `terraform plan|apply -invoke=action.<type>.<label>` "runs only the action and excludes all other configurations" (<https://developer.hashicorp.com/terraform/language/invoke-actions>). Since 1.16.0, `-invoke` can be combined with `-target` to choose the calling resource instance (<https://github.com/hashicorp/terraform/blob/v1.16/CHANGELOG.md>). `-invoke` is not available for Stacks (same invoke-actions URL).
- **Re-run semantics (design consequence).** A playbook runs only when its trigger resource is created, updated, or destroyed, or when it is invoked explicitly. To re-run on content change, put a hash of the playbook, roles, and vars into a `terraform_data.input` or `triggers_replace` and trigger on `after_create`/`after_update` (pattern derived from the event list above, and the testing docs recommend `terraform_data` as a trigger carrier: <https://developer.hashicorp.com/terraform/plugin/framework/actions/testing>).

### 1.4 What actions can and cannot return

| Capability | Status | Source |
|---|---|---|
| Diagnostics (error/warning) | Yes | <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/action/invoke.go> |
| Progress messages (streamed) | Yes | same |
| Write state / set computed values | **No**. "Actions are currently not able to modify resource state, but future work is planned" | <https://developer.hashicorp.com/terraform/plugin/framework/actions> |
| Values referenceable by other config/outputs | **No**. Actions don't produce output data other configuration can reference | <https://developer.hashicorp.com/terraform/plugin/framework/actions/implementation> |
| Taint the caller on failure | Yes, via `on_failure = taint` (TF ≥ 1.16) | <https://github.com/hashicorp/terraform/blob/v1.16/CHANGELOG.md> |
| Accept ephemeral values | Only into **write-only** action attributes | <https://github.com/hashicorp/terraform/issues/38390> |

### 1.5 Linked / unlinked / lifecycle action types

- An early design had action "types" and `linked_resources` (linked actions were the path to state modification). Terraform core PR #37616, merged 2025-09-16 for 1.14.x, "removes remaining references to action types and linked_resources" and describes them as "partially implemented (or implemented but gated and not working)" (<https://github.com/hashicorp/terraform/pull/37616>).
- In protocol 6.11, `message ActionSchema { Schema schema = 1; }` has no type and no linked resources (<https://github.com/hashicorp/terraform-plugin-go/blob/v0.31.0/tfprotov6/internal/tfplugin6/tfplugin6.proto>).
- **Status today: only one action kind exists (what the framework beta called "unlinked").** Linked actions are not shipped and have no published timeline. "future work is planned" is the only public statement (<https://developer.hashicorp.com/terraform/plugin/framework/actions>).

### 1.6 Gated, experimental, or preview

- Framework v1.16.0: "Support for the new `action{}` block is in technical preview and offered without compatibility promises until Terraform 1.14 is generally available" (<https://github.com/hashicorp/terraform-plugin-framework/releases/tag/v1.16.0>). Terraform 1.14.0 went GA on 2025-11-19 (<https://github.com/hashicorp/terraform/blob/v1.14/CHANGELOG.md>), so that condition is met. **I found no later explicit "actions are GA" statement** in framework release notes.
- Still experimental: `Deferred` and `DeferralAllowed` on `ModifyPlan` ("deferred actions", alpha builds of Terraform only: <https://github.com/hashicorp/terraform/blob/v1.17/CHANGELOG.md>), state stores, and `MetaSchema` (<https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/provider>). Don't use any of them.
- **Undermining flag for "playbook runs are actions":** facts gathered or outputs computed by a playbook cannot flow back into Terraform from an action. Workarounds:
  - (a) A managed resource such as `ansible_playbook_run` whose Create/Update runs the playbook and stores selected outputs. This is the marshallford approach; ask Lane 5.
  - (b) A data source that reads the runner `artifact_dir` of the previous run. It is one apply stale, because data sources read during plan, before actions invoke in apply. This is my inference from the RPC order; I have not tested it.
  - (c) Ephemeral `terraform_data.store` (TF ≥ 1.16) does not help, because the action can't write to it.

  Recommendation: keep actions as the primary primitive, and specify one companion resource for the "I need results" case. The orchestrator should decide.

### 1.7 Acceptance-testing story (terraform-plugin-testing v1.16.0)

- There is no action-specific test mode. The recommended way is Config mode plus a `terraform_data` resource with `lifecycle.action_trigger` and `events = [after_create]`, with `TerraformVersionChecks: []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)}`. Assert side effects in `PostApplyFunc func()`, because "Actions cannot write to plan or state" (<https://developer.hashicorp.com/terraform/plugin/framework/actions/testing>).
- `PostApplyFunc` was added in testing v1.14.0 (<https://github.com/hashicorp/terraform-plugin-testing/releases/tag/v1.14.0>). The `tfversion.Version1_14_0`, `Version1_15_0`, and related constants exist in v1.16.0 (<https://github.com/hashicorp/terraform-plugin-testing/blob/v1.16.0/tfversion/versions.go>).
- For us, the assertion target is the managed host (for example, a file the playbook created, checked over SSH or in a Docker container) or the runner `artifact_dir` on the controller. Captured progress output is not asserted, because testing does not expose it. I found no API that does, so I don't know of one.

---

## 2. Ephemeral resources and write-only attributes

### 2.1 Go contract

Package `github.com/hashicorp/terraform-plugin-framework/ephemeral`, with schema package `.../ephemeral/schema`.

```go
type EphemeralResource interface {
    Metadata(context.Context, MetadataRequest, *MetadataResponse)
    Schema(context.Context, SchemaRequest, *SchemaResponse)
    Open(context.Context, OpenRequest, *OpenResponse)
}
type EphemeralResourceWithRenew          interface { EphemeralResource; Renew(context.Context, RenewRequest, *RenewResponse) }
type EphemeralResourceWithClose          interface { EphemeralResource; Close(context.Context, CloseRequest, *CloseResponse) }
type EphemeralResourceWithConfigure      interface { EphemeralResource; Configure(context.Context, ConfigureRequest, *ConfigureResponse) }
type EphemeralResourceWithConfigValidators interface { EphemeralResource; ConfigValidators(context.Context) []ConfigValidator }
type EphemeralResourceWithValidateConfig interface { EphemeralResource; ValidateConfig(context.Context, ValidateConfigRequest, *ValidateConfigResponse) }

type OpenRequest  struct { Config tfsdk.Config; ClientCapabilities OpenClientCapabilities }
type OpenResponse struct {
    Result      tfsdk.EphemeralResultData   // pre-populated from config
    Private     *privatestate.ProviderData  // passed to Renew/Close
    RenewAt     time.Time                   // Terraform calls Renew when now >= RenewAt
    Diagnostics diag.Diagnostics
    Deferred    *Deferred                   // experimental
}
// RenewRequest{Private}, RenewResponse{RenewAt, Private, Diagnostics}; CloseRequest{Private}, CloseResponse{Diagnostics}
```

Sources: <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/ephemeral/ephemeral_resource.go>, <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/ephemeral/open.go>, <https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/ephemeral>.

- **Renew cannot return new result data.** It extends a lease only (<https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/ephemeral>). For Ansible Vault, which decrypts content locally with no lease, Renew is unnecessary. **Close is valuable**: use it to delete any temporary decrypted file or password file written for ansible-runner (`env/passwords`, `--vault-password-file`).
- **Lifecycle.**
  - Open runs when Terraform "needs access to the resource's result".
  - Renew runs if the resource is needed longer than its expiry.
  - Close runs "after dependent providers finish their work for the current run phase".
  - If inputs are unknown at plan, opening is deferred to apply. (<https://developer.hashicorp.com/terraform/language/block/ephemeral>)
  - **Nothing is stored in state or plan** (<https://developer.hashicorp.com/terraform/language/manage-sensitive-data/ephemeral>).
- **Since TF 1.17.0, diagnostics raised during Renew are surfaced.** They were previously swallowed (<https://github.com/hashicorp/terraform/blob/v1.17/CHANGELOG.md>).

### 2.2 Where ephemeral values may be referenced

These are the allowed contexts (<https://developer.hashicorp.com/terraform/language/block/ephemeral>):

- managed-resource **write-only** arguments
- other `ephemeral` blocks
- `locals`
- `variable` blocks with `ephemeral = true`
- child-module `output` blocks with `ephemeral = true`
- `provider` blocks
- provisioners and `connection` blocks

"Referring to an ephemeral resource anywhere else causes an error."

- **Action config:** only into attributes the action marks `WriteOnly`. With TF 1.14.8, `Ephemeral values are not valid for "command", because it is not a write-only attribute and must be persisted to state.` A maintainer called this intentional, and on 2026-05-07 said "only allowing ephemeral values where they are explicitly expected to be assigned is going to remain" (<https://github.com/hashicorp/terraform/issues/38390>).
- **Design rule for us:**
  - Every secret-bearing action attribute must be `WriteOnly: true`: `vault_password`, `become_password`, `ssh_private_key`, and `extra_vars_secret`.
  - The same applies to secret attributes on `ansible_host` (for example, `ansible_password_wo`), with the `_wo_version` companion pattern (<https://developer.hashicorp.com/terraform/plugin/framework/resources/write-only-arguments>).
  - Note that a write-only nested attribute cannot take an ephemeral value in a nested field of a *dynamic* attribute (<https://github.com/hashicorp/terraform/issues/36518>). Keep secret attributes as flat `String` or `Map(String)`, not `Dynamic`.
- **Write-only constraints:** TF ≥ 1.11; can't be `Computed`; not allowed on set or set-nested attributes; children of a write-only nested attribute must all be write-only; values are always null in plan and state (<https://developer.hashicorp.com/terraform/plugin/framework/resources/write-only-arguments>).
- **New in TF 1.16:** the `terraform_data` `store` block "can hold ephemeral and sensitive values across plan and apply" (<https://github.com/hashicorp/terraform/blob/v1.16/CHANGELOG.md>).

### 2.3 Version minimums

- Ephemeral resources: Terraform ≥ 1.10 (<https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/provider>).
- Write-only arguments: Terraform ≥ 1.11 (<https://developer.hashicorp.com/terraform/plugin/framework/resources/write-only-arguments>).
- Both are below our 1.14 floor, so neither adds a constraint.
- Testing ephemerals: `github.com/hashicorp/terraform-plugin-testing/echoprovider` copies ephemeral data into state for assertions (<https://github.com/hashicorp/terraform-plugin-testing/blob/v1.16.0/echoprovider/doc.go>). TF 1.17 adds `mock_provider` support for ephemerals in `terraform test` (<https://github.com/hashicorp/terraform/blob/v1.17/CHANGELOG.md>).

---

## 3. List resources and `terraform query`

### 3.1 Go contract

Package `github.com/hashicorp/terraform-plugin-framework/list`, with schema package `.../list/schema`.

```go
type ListResource interface {
    Metadata(context.Context, resource.MetadataRequest, *resource.MetadataResponse) // MUST equal the managed resource type name
    ListResourceConfigSchema(context.Context, ListResourceSchemaRequest, *ListResourceSchemaResponse) // Schema list/schema.Schema
    List(context.Context, ListRequest, *ListResultsStream)
}
type ListResourceWithConfigure        interface { ListResource; Configure(context.Context, resource.ConfigureRequest, *resource.ConfigureResponse) }
type ListResourceWithConfigValidators interface { ListResource; ListResourceConfigValidators(context.Context) []ConfigValidator }
type ListResourceWithValidateConfig   interface { ListResource; ValidateListResourceConfig(context.Context, ValidateConfigRequest, *ValidateConfigResponse) }
// ListResourceWithRawV5Schemas / ListResourceWithRawV6Schemas: only for non-framework resources

type ListRequest struct {
    Config tfsdk.Config; IncludeResource bool; Limit int64
    ResourceSchema, ResourceIdentitySchema fwschema.Schema
}
func (r ListRequest) NewListResult(ctx context.Context) ListResult
type ListResultsStream struct { Results iter.Seq[ListResult] }
type ListResult struct {
    Identity *tfsdk.ResourceIdentity; Resource *tfsdk.Resource
    DisplayName string; Diagnostics diag.Diagnostics
}
var NoListResults = func(push func(ListResult) bool) {}
func ListResultsStreamDiagnostics(diags diag.Diagnostics) iter.Seq[ListResult]
```

Sources: <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/list/list_resource.go>, <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/list/schema.go>, <https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/list>.

- **Identity is mandatory.** The list type name must match a managed resource, and a nil `Identity` is an error diagnostic (<https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/list>). So a list resource is only possible for a managed resource that implements `ResourceWithIdentity`.
- **Registration and data.** Register via `provider.ProviderWithListResources`. Provider data comes from `ConfigureResponse.ListResourceData` (<https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/provider>).
- **`.tfquery.hcl` `list` block.**
  - `provider` (required), `config {}`, `include_resource` (bool), `limit` (default 100), and `count`/`for_each` (<https://developer.hashicorp.com/terraform/language/block/tfquery/list>).
  - `terraform query` can generate import config (<https://github.com/hashicorp/terraform/blob/v1.14/CHANGELOG.md>).
  - Since framework v1.19.0, `-generate-config-out` generation for TF ≥ 1.14 moved into the framework (<https://github.com/hashicorp/terraform-plugin-framework/releases/tag/v1.19.0>).
  - TF 1.17 made Terraform Policy GA, including query policies over list results (<https://github.com/hashicorp/terraform/blob/v1.17/CHANGELOG.md>).
- **Testing.** `TestStep.Query bool` and `TestStep.QueryResultChecks []querycheck.QueryResultCheck`, plus `querycheck.ExpectLength`, `ExpectLengthAtLeast`, `ExpectTotalLengthForMatching`, `ExpectResourceDisplayName`, and `ExpectResourceKnownValues` (<https://github.com/hashicorp/terraform-plugin-testing/blob/v1.16.0/helper/resource/testing.go>, <https://github.com/hashicorp/terraform-plugin-testing/releases/tag/v1.16.0>, <https://github.com/hashicorp/terraform-plugin-testing/releases/tag/v1.14.0>).

### 3.2 When it is worth implementing for us

| Candidate | Verdict | Why |
|---|---|---|
| `ansible_host` / `ansible_group` listed from an existing inventory source (INI/YAML file, or `ansible-inventory --list` output of a dynamic inventory plugin) | **Worth it, phase 2** | It is the onboarding story: "import my existing inventory into Terraform". It requires those resources to have identity (for example `{inventory, name}`). |
| Receptor work units | **No** | There is no matching managed resource. Runs are actions, and list types must equal a managed resource type. |
| Execution-environment images | **No** | Images belong to the Docker provider (family rule: providers don't overlap). |
| Collections/roles installed (if Lane 2 or 3 propose a managed `ansible_collection` resource) | Maybe | Only if that resource exists and has a stable identity (`{path, fqcn}`). |

OpenTofu users get nothing from list resources (§5), so they must remain optional sugar.

---

## 4. Resource identity and import blocks

- `resource.ResourceWithIdentity { IdentitySchema(ctx, resource.IdentitySchemaRequest, *resource.IdentitySchemaResponse) }`. The schema type is `github.com/hashicorp/terraform-plugin-framework/resource/identityschema.Schema`. There is also `ResourceWithUpgradeIdentity { UpgradeIdentity(ctx) map[int64]IdentityUpgrader }` (<https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/resource/resource.go>, <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/resource/identity_schema.go>).
- **Identity attribute rules.** Only primitive and list types are allowed. Each identity attribute sets exactly one of `RequiredForImport` or `OptionalForImport`.
- **Setting identity.** Set it in Create, Read, and Update with `resp.Identity.Set(ctx, m)`.
- **Mutability.** Identity must not change. The framework raises "Unexpected Identity Change" unless `MetadataResponse.ResourceBehavior.MutableIdentity = true`.
- **Import helper.** `resource.ImportStatePassthroughWithIdentity(ctx, stateAttrPath, identityAttrPath, req, resp)`. Requires TF ≥ 1.12. (<https://developer.hashicorp.com/terraform/plugin/framework/resources/identity>)
- **Import block.** `import { to = ...; identity = { ... } }`. `id` and `identity` are mutually exclusive (same URL).
- **Identity sources.** `ImportStateRequest.Identity` and `ImportStateResponse.Identity` are `*tfsdk.ResourceIdentity` (<https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/resource/import_state.go>).
- **Testing.** `ImportStateKind: resource.ImportBlockWithResourceIdentity` and `ImportBlockWithID` (<https://github.com/hashicorp/terraform-plugin-testing/blob/v1.16.0/helper/resource/testing.go>).
- **OpenTofu.** It has supported `identity` in import blocks since 1.12 (<https://opentofu.org/blog/help-us-test-opentofu-1-12-0-beta1/>, <https://opentofu.org/docs/language/import/>).
- **Recommendation.** Give every managed resource identity from day one: `ansible_host {inventory_id?, name}`, `ansible_group {name}`, and `ansible_inventory {id/path}`. It enables list resources, `terraform query`, and import-by-identity at near-zero cost.

---

## 5. Compatibility matrix

| Feature | Terraform min | Framework min | Protocol | OpenTofu | Source |
|---|---|---|---|---|---|
| Provider-defined functions | 1.8 | (≥1.8 era) | 5/6 | yes (I did not verify the version) | <https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/provider> |
| Ephemeral resources | 1.10 | 1.13-era (I did not verify the exact version) | 5/6 | **1.11+** | <https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/provider>, <https://github.com/opentofu/opentofu/blob/v1.11/CHANGELOG.md> |
| Write-only attributes | 1.11 | 1.14-era (I did not verify the exact version) | 5/6 | **1.11+** | <https://developer.hashicorp.com/terraform/plugin/framework/resources/write-only-arguments>, <https://github.com/opentofu/opentofu/blob/v1.11/CHANGELOG.md> |
| Resource identity / import by identity | 1.12 | 1.15.0 | 5/6 | **1.12+** | <https://github.com/hashicorp/terraform-plugin-framework/releases/tag/v1.15.0>, <https://opentofu.org/blog/help-us-test-opentofu-1-12-0-beta1/> |
| Actions (`action`, `action_trigger`, `-invoke`) | **1.14.0** | **1.16.0** (WriteOnly in action schema: **1.17.0**) | 5/6 (plugin-go v0.29.0+) | **No.** #3309 open, `pending-decision` | <https://github.com/hashicorp/terraform-plugin-framework/releases/tag/v1.16.0>, <https://github.com/opentofu/opentofu/issues/3309> |
| `action_trigger` destroy events, `on_failure`, dependency-correct ordering, `-invoke` + `-target` | **1.16.0** | 1.16.0 | — | No | <https://github.com/hashicorp/terraform/blob/v1.16/CHANGELOG.md> |
| List resources / `terraform query` | **1.14.0** | 1.16.0 | 5/6 | **No.** #3787 open, `pending-decision`; maintainers lean toward "something quite different" | <https://github.com/opentofu/opentofu/issues/3787> |
| Framework-side `-generate-config-out` | 1.14 | 1.19.0 | — | — | <https://github.com/hashicorp/terraform-plugin-framework/releases/tag/v1.19.0> |

Current releases as of 2026-11-04:

- Terraform **1.17.1** (2026-10-28), with 1.16.7 the latest on the previous line (<https://github.com/hashicorp/terraform/releases>).
- OpenTofu **1.13.8** (2026-11-04) (<https://github.com/opentofu/opentofu/releases>).
- framework **v1.19.0** (2026-03-10, still the newest tag) (<https://github.com/hashicorp/terraform-plugin-framework/releases>).
- plugin-go **v0.31.0** (protocol 6.11 and 5.11) (<https://github.com/hashicorp/terraform-plugin-go/releases/tag/v0.31.0>).
- plugin-testing **v1.16.0** (<https://github.com/hashicorp/terraform-plugin-testing/releases/tag/v1.16.0>).
- plugin-mux **v0.23.1** (<https://github.com/hashicorp/terraform-plugin-mux/releases>).

Go version: framework v1.19.0, plugin-go v0.31.0, testing v1.15.0+, and mux v0.23.0 all require **Go 1.25** (release notes linked above; framework `go.mod` says `go 1.25.0`: <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/go.mod>). The sibling `terraform-provider-gns3` already pins `go 1.25.8`, framework v1.19.0, plugin-go v0.31.0, and testing v1.16.0 (local `go.mod`), so the family is aligned.

Co-upgrade constraint: plugin-go v0.31.0 says "ensure your Go module is updated to at least terraform-plugin-framework@v1.19.0 ... terraform-plugin-testing@v1.15.0" (<https://github.com/hashicorp/terraform-plugin-go/releases/tag/v0.31.0>).

Protocol: `providerserver.ServeOpts.ProtocolVersion` "Defaults to protocol version 6" (<https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/providerserver/serve_opts.go>). Use protocol 6, with `terraform-registry-manifest.json` set to `"protocol_versions": ["6.0"]`, as gns3 already does. I don't know the exact protocol minor that Terraform 1.14.0 speaks, and I did not find a published mapping.

### Pins I recommend

- `required_version = ">= 1.14.0"` is the hard floor for actions and list resources. **Document and CI-test ≥ 1.16.0** as the supported floor, because it adds `on_failure`, destroy events, and the "invoked with respect to all resource dependencies" fix. The orchestrator decides between 1.14 and 1.16; my recommendation is **1.16**.
- Go **1.25.x** (match gns3: 1.25.8).
- `terraform-plugin-framework v1.19.0`, `terraform-plugin-go v0.31.0`, `terraform-plugin-testing v1.16.0`, and `terraform-plugin-framework-validators v0.19.0` (the gns3 pin).
- **No terraform-plugin-mux.** Mux is only needed to combine multiple provider servers, such as SDKv2 with the framework. We are a single framework provider, so it's not needed.
- OpenTofu: resources, data sources, and ephemerals work on 1.11+ (1.12+ for identity import). **Actions and list do not work on any OpenTofu release.** An OpenTofu user would get a config error on any `action` block. I did not test whether OpenTofu rejects a provider schema containing actions. I believe it ignores the unknown schema section, but **I don't know**.

---

## 6. Skeleton (in this report only; not written to the repo)

Aligned with `terraform-provider-gns3` conventions: `main.go` with `-debug`/`-version` flags, `internal/provider`, a `New(version) func() provider.Provider` factory, a `clientFrom(data any, diags)` helper that nil-checks before Configure, and compile-time interface assertions.

### main.go

```go
package main

import (
	"context"
	"flag"
	"fmt"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/provider"
)

var version = "0.0.0-dev" // set by GoReleaser: -X main.version=...

func main() {
	var debug, showVersion bool
	flag.BoolVar(&debug, "debug", false, "run the provider with support for debuggers like delve")
	flag.BoolVar(&showVersion, "version", false, "print the provider version and exit")
	flag.Parse()
	if showVersion {
		fmt.Println(version)
		return
	}
	// Protocol 6 is the default (ServeOpts.ProtocolVersion). No mux: single framework provider.
	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/JerryBalmer1/ansible",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err.Error())
	}
}
```

### internal/provider/provider.go

```go
package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ provider.Provider                       = (*ansibleProvider)(nil)
	_ provider.ProviderWithActions            = (*ansibleProvider)(nil)
	_ provider.ProviderWithEphemeralResources = (*ansibleProvider)(nil)
	_ provider.ProviderWithListResources      = (*ansibleProvider)(nil)
)

type ansibleProvider struct{ version string }

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &ansibleProvider{version: version} }
}

type providerModel struct {
	RunnerPath   types.String `tfsdk:"runner_path"`   // ansible-runner executable; Lane 2 decides
	ProcessIsolation types.String `tfsdk:"process_isolation"` // "none" | "podman" | "docker"; Lane 2
	WorkDir      types.String `tfsdk:"work_dir"`      // private_data_dir root
}

// Runner is the single client handed to every primitive (Lane 2 defines it).
type Runner interface{ /* Run(ctx, Spec, func(Event)) (Result, error) ... */ }

func (p *ansibleProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "ansible"
	resp.Version = p.version
}

func (p *ansibleProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"runner_path":       schema.StringAttribute{Optional: true},
			"process_isolation": schema.StringAttribute{Optional: true},
			"work_dir":          schema.StringAttribute{Optional: true},
		},
	}
}

func (p *ansibleProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var m providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var r Runner // = newRunner(m) — probe ansible-runner here, Windows-aware (Lane 2/3)
	resp.ResourceData = r
	resp.DataSourceData = r
	resp.EphemeralResourceData = r
	resp.ActionData = r
	resp.ListResourceData = r
}

func (p *ansibleProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{NewHostResource, NewGroupResource, NewInventoryResource}
}
func (p *ansibleProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{NewInventoryDataSource}
}
func (p *ansibleProvider) EphemeralResources(_ context.Context) []func() ephemeral.EphemeralResource {
	return []func() ephemeral.EphemeralResource{NewVaultEphemeral}
}
func (p *ansibleProvider) Actions(_ context.Context) []func() action.Action {
	return []func() action.Action{NewPlaybookAction}
}
func (p *ansibleProvider) ListResources(_ context.Context) []func() list.ListResource {
	return []func() list.ListResource{NewHostListResource}
}

// clientFrom: data is nil before Configure (validate) — return nil, no error.
func clientFrom(data any, diags *diag.Diagnostics) Runner {
	if data == nil {
		return nil
	}
	r, ok := data.(Runner)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("expected Runner, got %T. This is a provider bug.", data))
		return nil
	}
	return r
}
```

### internal/provider/playbook_action.go (shape only)

```go
package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ action.Action              = (*playbookAction)(nil)
	_ action.ActionWithConfigure = (*playbookAction)(nil)
	_ action.ActionWithModifyPlan = (*playbookAction)(nil)
)

func NewPlaybookAction() action.Action { return &playbookAction{} }

type playbookAction struct{ runner Runner }

func (a *playbookAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_playbook"
}

func (a *playbookAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"playbook":        schema.StringAttribute{Required: true},
			"inventory":       schema.StringAttribute{Optional: true},
			"limit":           schema.StringAttribute{Optional: true},
			"tags":            schema.ListAttribute{Optional: true, ElementType: types.StringType},
			"extra_vars":      schema.MapAttribute{Optional: true, ElementType: types.StringType},
			"check_mode":      schema.BoolAttribute{Optional: true},
			"ee_image":        schema.StringAttribute{Optional: true}, // from docker provider output
			// Secrets: WriteOnly so ephemeral values (ansible_vault, random_password) are accepted (TF #38390).
			"vault_password":  schema.StringAttribute{Optional: true, WriteOnly: true},
			"become_password": schema.StringAttribute{Optional: true, WriteOnly: true},
			"ssh_private_key": schema.StringAttribute{Optional: true, WriteOnly: true},
			"secret_extra_vars": schema.MapAttribute{Optional: true, WriteOnly: true, ElementType: types.StringType},
		},
	}
}

func (a *playbookAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.runner = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan: plan-time validation only (playbook exists, syntax-check, runner present). Cannot set values.
func (a *playbookAction) ModifyPlan(ctx context.Context, req action.ModifyPlanRequest, resp *action.ModifyPlanResponse) {}

func (a *playbookAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	// 1. req.Config.Get(ctx, &model)
	// 2. write private_data_dir (secrets to env/ files, 0600 / Windows ACL), start ansible-runner
	// 3. for each runner event (task start/ok/changed/failed, play recap):
	//        resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf(...)})
	//    batch lines — each progress message is line-prefixed by Terraform (see terraform-provider-local).
	// 4. on rc != 0 or failures > 0: resp.Diagnostics.AddError("Playbook failed", recap)
	// 5. always delete secret files. NOTHING can be returned to Terraform except diagnostics.
	_ = fmt.Sprintf
}
```

### Ephemeral vault, host list resource, identity (signatures only)

```go
// ephemeral "ansible_vault": decrypt a vault file/string; Result.plaintext; Close wipes temp files.
var (
	_ ephemeral.EphemeralResource              = (*vaultEphemeral)(nil)
	_ ephemeral.EphemeralResourceWithConfigure = (*vaultEphemeral)(nil)
	_ ephemeral.EphemeralResourceWithClose     = (*vaultEphemeral)(nil)
)
func (e *vaultEphemeral) Metadata(_ context.Context, req ephemeral.MetadataRequest, resp *ephemeral.MetadataResponse) { resp.TypeName = req.ProviderTypeName + "_vault" }
func (e *vaultEphemeral) Schema(context.Context, ephemeral.SchemaRequest, *ephemeral.SchemaResponse)            {} // ephemeral/schema
func (e *vaultEphemeral) Configure(context.Context, ephemeral.ConfigureRequest, *ephemeral.ConfigureResponse)   {}
func (e *vaultEphemeral) Open(ctx context.Context, req ephemeral.OpenRequest, resp *ephemeral.OpenResponse) {
	// resp.Result.Set(ctx, model); resp.Private.SetKey(ctx, "tmp", []byte(`{"path":"..."}`))
}
func (e *vaultEphemeral) Close(context.Context, ephemeral.CloseRequest, *ephemeral.CloseResponse) {}

// list "ansible_host": same TypeName as the managed resource; requires identity on hostResource.
var (
	_ list.ListResource              = (*hostListResource)(nil)
	_ list.ListResourceWithConfigure = (*hostListResource)(nil)
)
func (l *hostListResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) { resp.TypeName = req.ProviderTypeName + "_host" }
func (l *hostListResource) ListResourceConfigSchema(context.Context, list.ListResourceSchemaRequest, *list.ListResourceSchemaResponse) {} // list/schema: inventory_source, pattern
func (l *hostListResource) Configure(context.Context, resource.ConfigureRequest, *resource.ConfigureResponse) {}
func (l *hostListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
	stream.Results = func(push func(list.ListResult) bool) {
		// for each host from `ansible-inventory --list`:
		//   r := req.NewListResult(ctx); r.DisplayName = name
		//   r.Diagnostics.Append(r.Identity.Set(ctx, hostIdentity{Name: ...})...)
		//   if req.IncludeResource { r.Diagnostics.Append(r.Resource.Set(ctx, hostModel{...})...) }
		//   if !push(r) { return }
	}
}

// managed "ansible_host" identity
var _ resource.ResourceWithIdentity = (*hostResource)(nil)
func (r *hostResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"name":      identityschema.StringAttribute{RequiredForImport: true},
		"inventory": identityschema.StringAttribute{OptionalForImport: true},
	}}
}
// ImportState: resource.ImportStatePassthroughWithIdentity(ctx, path.Root("name"), path.Root("name"), req, resp)
```

Import paths used: `.../action`, `.../action/schema`, `.../ephemeral`, `.../ephemeral/schema`, `.../list`, `.../list/schema`, `.../resource`, `.../resource/identityschema`, `.../provider`, `.../provider/schema`, `.../providerserver`. All are confirmed present at framework v1.19.0 (<https://github.com/hashicorp/terraform-plugin-framework/tree/v1.19.0>).

Test factory (same as gns3): `map[string]func() (tfprotov6.ProviderServer, error){"ansible": providerserver.NewProtocol6WithError(New("test")())}` (<https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/providerserver/providerserver.go>).

---

## What I found

- Terraform 1.14.0 was released 2025-11-19. It added `action` blocks (triggered "through the lifecycle of a resource or through passing the `-invoke` CLI flag"), list resources in `*.tfquery.hcl`, `terraform query`, and the GenerateResourceConfiguration RPC. <https://github.com/hashicorp/terraform/blob/v1.14/CHANGELOG.md>
- Terraform 1.15.0 was released 2026-04-29. It added Windows ARM64 builds and `fmt` for `.tfquery.hcl`. 1.15.1 fixed a crash with `action_trigger` in `data` or `ephemeral` lifecycles. <https://github.com/hashicorp/terraform/blob/v1.15/CHANGELOG.md>
- Terraform 1.16.0 (2026-08-26) added:
  - `on_failure` = `halt`/`taint`/`continue`
  - `before_destroy`/`after_destroy` events
  - `-invoke` combined with `-target`
  - "Actions are now invoked with respect to all resource dependencies"
  - the `terraform_data` `store` block for ephemeral values
  - a `caller` symbol for Stacks

  Source: <https://github.com/hashicorp/terraform/blob/v1.16/CHANGELOG.md>
- Terraform 1.17.0 (2026-10-21) and 1.17.1 (2026-10-28, latest): Policy is GA (including query policies over list blocks), ephemeral Renew diagnostics are now surfaced, and `mock_provider` supports ephemerals. Deferred actions remain alpha-only. <https://github.com/hashicorp/terraform/blob/v1.17/CHANGELOG.md>, <https://github.com/hashicorp/terraform/releases>
- `action_trigger` arguments: `events` (required), `condition`, `actions` (ordered), and `on_failure`. Events are `before_create`, `after_create`, `before_update`, `after_update`, `before_destroy`, and `after_destroy`. It is valid only in `resource` blocks. <https://developer.hashicorp.com/terraform/language/meta-arguments/lifecycle>
- "Actions do not affect resource state". `-invoke` "runs only the action and excludes all other configurations". `after_update` fires on drift. <https://developer.hashicorp.com/terraform/language/invoke-actions>
- The `action` block takes `config`, `count`, `for_each`, and `provider`. `caller` is available only from `action_trigger`. <https://developer.hashicorp.com/terraform/language/block/action>
- "Actions can only return diagnostics and progress messages". ModifyPlan cannot propose state. <https://developer.hashicorp.com/terraform/plugin/framework/actions/implementation>
- "Actions are currently not able to modify resource state, but future work is planned". <https://developer.hashicorp.com/terraform/plugin/framework/actions>
- The Go interfaces and structs for `action` are as quoted in §1.1. <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/action/action.go>
- Action schema attributes have `WriteOnly` (since v1.17.0) and no Computed or Sensitive. <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/action/schema/string_attribute.go>, <https://github.com/hashicorp/terraform-plugin-framework/releases/tag/v1.17.0>
- The protocol 6.11 `InvokeAction` stream carries only `Progress{message}` and `Completed{diagnostics}`. `ActionSchema` carries only `schema`. <https://github.com/hashicorp/terraform-plugin-go/blob/v0.31.0/tfprotov6/internal/tfplugin6/tfplugin6.proto>
- Action types and `linked_resources` were removed from core for 1.14 (merged 2025-09-16). <https://github.com/hashicorp/terraform/pull/37616>
- Ephemeral values in action config are rejected unless the attribute is write-only. This is intentional and will remain (2026-05-07). <https://github.com/hashicorp/terraform/issues/38390>
- Progress messages are line-prefixed, so the local provider batches stdout. <https://github.com/hashicorp/terraform-provider-local/blob/main/internal/provider/action_local_command.go>
- Testing actions: Config mode plus `terraform_data` with `action_trigger`, `tfversion.SkipBelow(tfversion.Version1_14_0)`, and assertions in `PostApplyFunc`. "Actions cannot write to plan or state". <https://developer.hashicorp.com/terraform/plugin/framework/actions/testing>
- Framework v1.16.0 (2025-09-17): actions and list are in "technical preview ... until Terraform 1.14 is generally available"; it requires Go 1.24. <https://github.com/hashicorp/terraform-plugin-framework/releases/tag/v1.16.0>
- Framework v1.19.0 (2026-03-10) is the newest tag. It requires Go 1.25 and moved `-generate-config-out` into the framework for TF ≥ 1.14. <https://github.com/hashicorp/terraform-plugin-framework/releases/tag/v1.19.0>, <https://github.com/hashicorp/terraform-plugin-framework/tags>
- Framework v1.15.0 added resource identity and requires TF 1.12+. <https://github.com/hashicorp/terraform-plugin-framework/releases/tag/v1.15.0>
- The `provider` package defines `ProviderWithActions`, `ProviderWithEphemeralResources`, `ProviderWithListResources`, `ProviderWithFunctions`, and the experimental `ProviderWithStateStores`/`MetaSchema`. `ConfigureResponse` has `ActionData`, `ListResourceData`, `EphemeralResourceData`, and related fields. Actions need TF 1.14+ and ephemerals TF 1.10+. <https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/provider>
- The ephemeral interfaces and the Open, Renew, and Close fields are as in §2.1. Renew can't return new result data. <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/ephemeral/open.go>, <https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/ephemeral>
- Ephemeral references are allowed only in write-only args, other ephemerals, locals, ephemeral variables and outputs, provider blocks, and provisioners or connection. Opening is deferred to apply if inputs are unknown. <https://developer.hashicorp.com/terraform/language/block/ephemeral>
- Write-only args need TF 1.11+. They can't be Computed, aren't allowed on set types, and are always null in plan and state. Use the `_wo_version` pattern. <https://developer.hashicorp.com/terraform/plugin/framework/resources/write-only-arguments>
- The list resource type name must match the managed resource. A nil Identity is an error. <https://pkg.go.dev/github.com/hashicorp/terraform-plugin-framework/list>, <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/list/list_resource.go>
- The `list` block takes `provider` (required), `config`, `include_resource`, `limit` (default 100), and `count`/`for_each`. <https://developer.hashicorp.com/terraform/language/block/tfquery/list>
- Identity requires TF 1.12+. Attributes use `RequiredForImport`/`OptionalForImport`, `MutableIdentity` is opt-in, and the helper is `ImportStatePassthroughWithIdentity`. <https://developer.hashicorp.com/terraform/plugin/framework/resources/identity>
- plugin-go v0.31.0 requires Go 1.25 and framework ≥ 1.19.0 and testing ≥ 1.15.0. <https://github.com/hashicorp/terraform-plugin-go/releases/tag/v0.31.0>
- plugin-go v0.29.0 added the action and list protocol types. <https://github.com/hashicorp/terraform-plugin-go/releases/tag/v0.29.0>
- plugin-testing v1.16.0 (2026-04-23) adds `GenerateConfig` mode and `ExpectTotalLengthForMatching`. v1.14.0 added `PostApplyFunc` and query checks. <https://github.com/hashicorp/terraform-plugin-testing/releases>
- plugin-mux v0.23.1 (2026-04-13). v0.21.0 added action and list support. <https://github.com/hashicorp/terraform-plugin-mux/releases>
- `ServeOpts.ProtocolVersion` defaults to 6. <https://github.com/hashicorp/terraform-plugin-framework/blob/v1.19.0/providerserver/serve_opts.go>
- `echoprovider` is the tool for testing ephemerals. <https://github.com/hashicorp/terraform-plugin-testing/blob/v1.16.0/echoprovider/doc.go>
- OpenTofu latest is v1.13.8 (2026-11-04). <https://github.com/opentofu/opentofu/releases>
- OpenTofu actions: issue #3309 is open and `pending-decision`. On 2026-10-28 a maintainer said they are paying down tech debt "before taking on large additional projects", with no timeline. <https://github.com/opentofu/opentofu/issues/3309>
- OpenTofu list/query: issue #3787 is open and `pending-decision`. Maintainers are "leaning towards doing something a quite different". <https://github.com/opentofu/opentofu/issues/3787>
- OpenTofu 1.11 added ephemeral resources, write-only attributes, and ephemeral variables and outputs. <https://github.com/opentofu/opentofu/blob/v1.11/CHANGELOG.md>
- OpenTofu 1.12 added import by `identity`. <https://opentofu.org/blog/help-us-test-opentofu-1-12-0-beta1/>, <https://opentofu.org/docs/language/import/>
- HashiCorp's own action docs name "Ansible playbooks" as an example use case for actions. <https://developer.hashicorp.com/terraform/language/block/action>, <https://developer.hashicorp.com/terraform/language/invoke-actions>

## How far I got / what I could not verify

- **Verified against source at tags:** all Go interfaces and structs quoted (framework v1.19.0, plugin-go v0.31.0 proto, testing v1.16.0), the local provider's action, and the gns3 sibling layout.
- **Not compiled.** The skeleton is assembled from verified signatures, but I wrote no Go into the repo and did not run `go build`. Small slips are possible, for example in import grouping or unused imports in the shapes.
- **Partly verified by me:**
  - The bug reports on pre-1.16 `after_create` timing and `-target` not firing triggers came from search snippets. I did not open them. The 1.16 changelog fix is verified.
  - What failure semantics Terraform 1.14 and 1.15 apply without `on_failure`: I don't know.
- **No explicit statement that actions or list left "technical preview"** after TF 1.14 GA. The condition stated in v1.16.0 implies it, but I found no GA announcement.
- **I don't know** whether Terraform 1.14.0 itself honors `WriteOnly` on action attributes, or whether that needs a later core. Framework v1.17.0 shipped it and #38390 (TF 1.14.8) implies write-only action attributes accept ephemerals. I found no core changelog line.
- **I don't know** whether actions run during `-refresh-only`, or whether there is an Invoke timeout. Context cancellation is the only mechanism I saw.
- **I don't know** how OpenTofu behaves when a provider's schema includes actions or list resources: ignored, or an error. I did not run it.
- **I don't know** the exact protocol minor that each Terraform release speaks.
- The framework version that introduced ephemerals and write-only (the 1.13/1.14 era) was not re-verified. It is moot given our v1.19.0 pin.
- I did not inspect terraform-provider-aws actions or provider-tls/random ephemerals in source. The local provider was enough to confirm the patterns.

## Needs from other lanes

1. **Lane 2:** Can ansible-runner stream events to the Go process in real time (for example `--json` stdout or an event callback through `artifact_dir/job_events`) so `Invoke` can `SendProgress` per task? And what is the cancellation story (SIGINT/ctx) on Windows? *Assumption:* we tail `artifact_dir/<ident>/job_events/*.json` and batch them into progress messages.
2. **Lane 2:** Where does ansible-runner on a Windows controller actually run (WSL, container `process_isolation`, or native)? This sets whether `Configure` probes `wsl.exe` or `podman`. *Assumption:* the controller-side runner runs inside an EE container or WSL. Native Windows ansible-core is not supported.
3. **Lane 5:** Does marshallford's provider model runs as a **resource** (`ansible_navigator_run`) to capture outputs or artifacts, and do users rely on those outputs downstream? This decides whether we need a companion `ansible_playbook_run` resource next to the action. *Assumption:* yes. Keep a resource variant for "results needed".
4. **Lane 1:** Does the official `ansible/terraform-provider-ansible` `ansible_playbook` resource expose outputs (for example `ansible_playbook_stdout`) that users consume? If yes, the move to actions is a regression for them, and a migration note or companion resource is required. *Assumption:* yes, it does.
5. **Lane 3:** Which secret inputs are needed per connection type (WinRM password, Kerberos, SSH key, `become`)? Each must become a `WriteOnly` action attribute or a `*_wo` resource attribute. *Assumption:* the four listed in §6.
6. **Lane 2:** Is `ansible-inventory --list` (or runner's `get_inventory`) the right enumerator for the `ansible_host` list resource? *Assumption:* yes.
7. **Orchestrator:** Is a floor of Terraform 1.16 acceptable, and is "no OpenTofu support for runs" acceptable? Resources, data sources, and ephemerals still work on OpenTofu ≥ 1.12.

## Proposed provider primitives from this lane

| Primitive | Kind | Purpose | Key attributes |
|---|---|---|---|
| `ansible_host` | resource (with identity) | Inventory host managed in TF | `name`, `groups`, `variables` (map), `connection` (ssh/winrm/docker), `password_wo` + `password_wo_version`; identity `{name, inventory}` |
| `ansible_group` | resource (with identity) | Inventory group | `name`, `children`, `variables`; identity `{name, inventory}` |
| `ansible_inventory` | resource (with identity) | Renders hosts and groups to an on-disk inventory (YAML) for runner | `path`, `format`, computed `content_sha256`; identity `{path}` |
| `ansible_inventory` | data | Parses an existing static or dynamic inventory | `source`, computed `hosts`, `groups` |
| `ansible_playbook` | action | Runs a playbook via ansible-runner; streams progress; failure becomes a diagnostic | `playbook`, `inventory`, `limit`, `tags`, `extra_vars`, `check_mode`, `ee_image`, write-only: `vault_password`, `become_password`, `ssh_private_key`, `secret_extra_vars` |
| `ansible_adhoc` | action | Runs a single module ad hoc (`ansible -m`) | `module`, `args`, `pattern`, `inventory`, same write-only secrets |
| `ansible_playbook_run` | resource (optional companion; decision pending Lane 1/5) | A run whose results must flow back into TF (outputs in state) | as action plus `triggers`, computed `stats`, `rc`, `artifact_id` |
| `ansible_vault` | ephemeral | Decrypts a vault file or string without persisting it; Close wipes temp files | `file` or `content`, write-only-sourced `password`; result `plaintext`/`yaml` (map) |
| `ansible_host` | list | `terraform query` enumeration of hosts from an inventory source for import | config: `inventory_source`, `pattern`; results: identity `{name, inventory}` |
| `ansible_group` | list (phase 2) | Same, for groups | config: `inventory_source` |

## Dependency order

1. **Provider and Configure (runner client)**, with a Windows-aware probe. Everything else depends on it.
2. **`ansible_host` and `ansible_group` resources with identity.** Identity is a prerequisite for list resources and import by identity. Host connection details often come from the **Docker provider** (`docker_container` IPs and names), or from the GNS3 provider (node console and IPs), through root-module wiring only.
3. **`ansible_inventory` resource**, which depends on hosts and groups, and the `ansible_inventory` data source, which has no dependency.
4. **`ansible_vault` ephemeral**, independent of 2 and 3. Its consumers are the actions' write-only attributes.
5. **`ansible_playbook` and `ansible_adhoc` actions**, which depend on 1, take their inventory from 3, and take secrets from 4. They take `ee_image` from the **Docker provider** (`docker_image` / registry image digest) when running with container isolation. Their trigger carrier is any resource, typically `terraform_data`, an `ansible_host`, or a Docker/GNS3 resource via `action_trigger`.
6. **`ansible_playbook_run` companion resource** (optional), which depends on the same pieces as 5 and shares its runner code.
7. **`ansible_host` and `ansible_group` list resources**, which depend on 2 (identity) and on the inventory enumerator (Lane 2).

Docker-dependent primitives: `ansible_playbook`, `ansible_adhoc`, and `ansible_playbook_run` (EE image, and containers as targets), and `ansible_host` (container targets). The dependency runs only through typed root-module values. There is no import of the Docker provider.
