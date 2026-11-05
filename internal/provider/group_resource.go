package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                 = (*groupResource)(nil)
	_ resource.ResourceWithIdentity     = (*groupResource)(nil)
	_ resource.ResourceWithImportState  = (*groupResource)(nil)
	_ resource.ResourceWithUpgradeState = (*groupResource)(nil)
)

// NewGroupResource returns the ansible_group resource.
func NewGroupResource() resource.Resource { return &groupResource{} }

type groupResource struct{}

type groupModel struct {
	ID        types.String  `tfsdk:"id"`
	Name      types.String  `tfsdk:"name"`
	Inventory types.String  `tfsdk:"inventory"`
	Children  types.List    `tfsdk:"children"`
	Variables types.Dynamic `tfsdk:"variables"`
}

type groupIdentityModel struct {
	Inventory types.String `tfsdk:"inventory"`
	Name      types.String `tfsdk:"name"`
}

func (r *groupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

func (r *groupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An Ansible inventory group. Pass groups to `ansible_inventory` to render them. " +
			"Attribute names `id`, `name`, `children` and `variables` match `ansible/ansible` v1.5.0 and are what the " +
			"`cloud.terraform.terraform_provider` inventory plugin reads. Hosts join a group through `ansible_host.groups` " +
			"or `ansible_group_membership`.",
		Version: 1,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Same as `name` (kept for compatibility with `ansible/ansible`).",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Group name. `all` sets variables for every host. Changing it replaces the resource.",
				Validators:          nameValidators(),
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"inventory": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional inventory namespace, used only in the resource identity `{inventory, name}`. Changing it replaces the resource.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"children": schema.ListAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Names of child groups. Cycles are rejected when the inventory is rendered.",
				Validators: []validator.List{
					listvalidator.UniqueValues(),
					listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1), stringvalidator.NoneOf("all")),
				},
			},
			"variables": schema.DynamicAttribute{
				Optional:            true,
				MarkdownDescription: "Group variables: an object of any HCL values. Stored in state in plain text; do not put secrets here.",
				Validators:          []validator.Dynamic{variablesObjectValidator{}},
			},
		},
	}
}

func (r *groupResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"inventory": identityschema.StringAttribute{OptionalForImport: true, Description: "Inventory namespace (the `inventory` attribute)."},
			"name":      identityschema.StringAttribute{RequiredForImport: true, Description: "Group name."},
		},
	}
}

func (r *groupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan.Get, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *groupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan.Get, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *groupResource) Read(context.Context, resource.ReadRequest, *resource.ReadResponse) {}

func (r *groupResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (r *groupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var inv, name types.String
	if req.ID != "" {
		i, n := splitImportID(req.ID)
		name, inv = types.StringValue(n), types.StringNull()
		if i != "" {
			inv = types.StringValue(i)
		}
	} else {
		var id groupIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &id)...)
		if resp.Diagnostics.HasError() {
			return
		}
		inv, name = id.Inventory, id.Name
	}
	if name.ValueString() == "" {
		resp.Diagnostics.AddError("Invalid import ID", "Expected `name` or `inventory/name`.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), name)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), name)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("inventory"), inv)...)
	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, groupIdentityModel{Inventory: inv, Name: name})...)
	}
}

func (r *groupResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return map[int64]resource.StateUpgrader{0: legacyMapVariablesUpgrader("children", func(id, name types.String, members types.List, vars types.Dynamic) any {
		return groupModel{ID: id, Name: name, Children: members, Variables: vars, Inventory: types.StringNull()}
	})}
}

func (r *groupResource) write(ctx context.Context, get stateGetter, state stateSetter, identity identitySetter, diags diagAppender) {
	var m groupModel
	diags.Append(get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	m.ID = m.Name
	diags.Append(state.Set(ctx, &m)...)
	if identity != nil {
		diags.Append(identity.Set(ctx, groupIdentityModel{Inventory: m.Inventory, Name: m.Name})...)
	}
}
