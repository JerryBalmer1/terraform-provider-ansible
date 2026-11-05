package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = (*groupMembershipResource)(nil)

// NewGroupMembershipResource returns the ansible_group_membership resource.
func NewGroupMembershipResource() resource.Resource { return &groupMembershipResource{} }

type groupMembershipResource struct{}

type groupMembershipModel struct {
	ID    types.String `tfsdk:"id"`
	Group types.String `tfsdk:"group"`
	Hosts types.List   `tfsdk:"hosts"`
}

func (r *groupMembershipResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group_membership"
}

func (r *groupMembershipResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Adds hosts to a group from the group's side (ansible/terraform-provider-ansible#141), so a group " +
			"module can own its member list without editing every `ansible_host`.\n\n" +
			"**Semantics.** Membership is *additive*: when `ansible_inventory` renders, a host is in a group if " +
			"`ansible_host.groups` lists the group, **or** any `ansible_group_membership` for that group lists the host, **or** " +
			"an inventory source puts it there. Nothing is ever removed by this resource, so it never conflicts with " +
			"`ansible_host.groups` (duplicates are harmless) and several membership resources may target the same group. " +
			"`ansible_group.children` is about groups, not hosts, and is unaffected. Hosts named here need not be " +
			"`ansible_host` resources; unknown names become hosts with no variables. Not read by the `cloud.terraform` " +
			"inventory plugin.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Same as `group`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"group": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Group name. Changing it replaces the resource.",
				Validators:          nameValidators(),
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"hosts": schema.ListAttribute{
				Required:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Host names to add to `group`.",
				Validators: []validator.List{
					listvalidator.UniqueValues(),
					listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
		},
	}
}

func (r *groupMembershipResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m groupMembershipModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.ID = m.Group
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *groupMembershipResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m groupMembershipModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.ID = m.Group
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *groupMembershipResource) Read(context.Context, resource.ReadRequest, *resource.ReadResponse) {
}

func (r *groupMembershipResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}
