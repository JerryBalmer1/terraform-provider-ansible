package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Small CRUD helpers shared by the inventory resources.
type (
	stateGetter    func(context.Context, any) diag.Diagnostics
	stateSetter    = *tfsdk.State
	identitySetter = *tfsdk.ResourceIdentity
	diagAppender   = *diag.Diagnostics
)

// legacyMapVariablesUpgrader upgrades schema version 0 state (the SDKv2-era
// `ansible/ansible` schema, where `variables` was map(string)) to version 1.
// membersAttr is "groups" for hosts and "children" for groups; build returns
// the full current model.
func legacyMapVariablesUpgrader(membersAttr string, build func(id, name types.String, members types.List, vars types.Dynamic) any) resource.StateUpgrader {
	return resource.StateUpgrader{
		PriorSchema: &schema.Schema{
			Attributes: map[string]schema.Attribute{
				"id":        schema.StringAttribute{Computed: true},
				"name":      schema.StringAttribute{Required: true},
				membersAttr: schema.ListAttribute{Optional: true, ElementType: types.StringType},
				"variables": schema.MapAttribute{Optional: true, ElementType: types.StringType},
			},
		},
		StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
			var (
				id, name types.String
				members  types.List
				vars     types.Map
			)
			resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
			resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("name"), &name)...)
			resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(membersAttr), &members)...)
			resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("variables"), &vars)...)
			if resp.Diagnostics.HasError() {
				return
			}
			dv := types.DynamicNull()
			if !vars.IsNull() {
				dv = types.DynamicValue(vars)
			}
			resp.Diagnostics.Append(resp.State.Set(ctx, build(id, name, members, dv))...)
		},
	}
}
