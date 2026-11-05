package provider

import (
	"context"
	"errors"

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
	_ resource.Resource                   = (*hostResource)(nil)
	_ resource.ResourceWithIdentity       = (*hostResource)(nil)
	_ resource.ResourceWithImportState    = (*hostResource)(nil)
	_ resource.ResourceWithUpgradeState   = (*hostResource)(nil)
	_ resource.ResourceWithValidateConfig = (*hostResource)(nil)
)

// NewHostResource returns the ansible_host resource.
func NewHostResource() resource.Resource { return &hostResource{} }

type hostResource struct{}

type hostModel struct {
	ID                      types.String  `tfsdk:"id"`
	Name                    types.String  `tfsdk:"name"`
	Inventory               types.String  `tfsdk:"inventory"`
	Groups                  types.List    `tfsdk:"groups"`
	Variables               types.Dynamic `tfsdk:"variables"`
	Connection              types.Object  `tfsdk:"connection_options"`
	PasswordWO              types.String  `tfsdk:"password_wo"`
	PasswordWOVersion       types.String  `tfsdk:"password_wo_version"`
	PrivateKeyWO            types.String  `tfsdk:"private_key_wo"`
	PrivateKeyWOVersion     types.String  `tfsdk:"private_key_wo_version"`
	BecomePasswordWO        types.String  `tfsdk:"become_password_wo"`
	BecomePasswordWOVersion types.String  `tfsdk:"become_password_wo_version"`
}

type hostIdentityModel struct {
	Inventory types.String `tfsdk:"inventory"`
	Name      types.String `tfsdk:"name"`
}

func (r *hostResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_host"
}

const writeOnlyNote = " Write-only (Terraform 1.11+): never stored in plan or state and never rendered into " +
	"`ansible_inventory.rendered`. Terraform does not keep write-only values after this resource's apply, so they cannot " +
	"reach a later `ansible_playbook_run`; pass run-time secrets through that action's write-only attributes instead. " +
	"Change the matching `*_wo_version` to signal a rotation."

func writeOnlyPair(what string) (schema.StringAttribute, schema.StringAttribute) {
	wo := schema.StringAttribute{
		Optional:            true,
		WriteOnly:           true,
		Sensitive:           true,
		MarkdownDescription: what + "." + writeOnlyNote,
	}
	ver := schema.StringAttribute{
		Optional: true,
		MarkdownDescription: "Arbitrary version string for the write-only " + what + ". Terraform cannot diff write-only " +
			"values, so change this to make the change visible in a plan.",
	}
	return wo, ver
}

func (r *hostResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	pw, pwv := writeOnlyPair("Connection password (`ansible_password`)")
	pk, pkv := writeOnlyPair("SSH private key in PEM or OpenSSH format")
	bp, bpv := writeOnlyPair("Privilege escalation password (`ansible_become_password`)")
	pwv.Validators = []validator.String{stringvalidator.AlsoRequires(path.MatchRoot("password_wo"))}
	pkv.Validators = []validator.String{stringvalidator.AlsoRequires(path.MatchRoot("private_key_wo"))}
	bpv.Validators = []validator.String{stringvalidator.AlsoRequires(path.MatchRoot("become_password_wo"))}

	resp.Schema = schema.Schema{
		MarkdownDescription: "An Ansible inventory host. Pass hosts to `ansible_inventory` to render a runnable inventory. " +
			"Attribute names `id`, `name`, `groups` and `variables` match `ansible/ansible` v1.5.0, so state written by that " +
			"provider is read as is, and the `cloud.terraform.terraform_provider` inventory plugin still finds these resources " +
			"(it reads `name`, `groups` and `variables`). The resource never contacts the host.",
		Version: 1,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Same as `name` (kept for compatibility with `ansible/ansible`).",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Inventory host name (`inventory_hostname`). Changing it replaces the resource.",
				Validators:          nameValidators(),
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"inventory": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Optional inventory namespace, used only in the resource identity `{inventory, name}` so " +
					"the same host name can exist in several inventories. Changing it replaces the resource.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"groups": schema.ListAttribute{
				Optional:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Groups this host belongs to. Membership is the union of this list, `ansible_group_membership` " +
					"resources naming the host, and inventory sources; listing the same pair twice is harmless.",
				Validators: []validator.List{listvalidator.UniqueValues(), listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
			},
			"variables": schema.DynamicAttribute{
				Optional: true,
				MarkdownDescription: "Host variables: an object of any HCL values (strings, numbers, bools, lists, objects). " +
					"Stored in state in plain text; do not put secrets here.",
				Validators: []validator.Dynamic{variablesObjectValidator{}},
			},
			"connection_options":         connectionSchemaAttribute(),
			"password_wo":                pw,
			"password_wo_version":        pwv,
			"private_key_wo":             pk,
			"private_key_wo_version":     pkv,
			"become_password_wo":         bp,
			"become_password_wo_version": bpv,
		},
	}
}

func (r *hostResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"inventory": identityschema.StringAttribute{OptionalForImport: true, Description: "Inventory namespace (the `inventory` attribute)."},
			"name":      identityschema.StringAttribute{RequiredForImport: true, Description: "Host name."},
		},
	}
}

func (r *hostResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m hostModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := hostModelVars(ctx, m.Variables, m.Connection); err != nil && !errors.Is(err, errUnknownValue) {
		resp.Diagnostics.AddAttributeError(path.Root("connection_options"), "Invalid host connection", err.Error())
	}
}

// hostModelVars returns the merged inventory variables for a host.
func hostModelVars(ctx context.Context, vars types.Dynamic, conn types.Object) (map[string]any, error) {
	user, err := dynamicToVars(ctx, vars)
	if err != nil {
		return nil, err
	}
	cg, err := attrToGo(ctx, conn)
	if err != nil {
		return nil, err
	}
	c, err := connectionFromGo(cg)
	if err != nil {
		return nil, err
	}
	return hostVars(user, c)
}

func (r *hostResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan.Get, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *hostResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan.Get, &resp.State, resp.Identity, &resp.Diagnostics)
}

// Read is a no-op: the resource is pure inventory data with nothing remote.
func (r *hostResource) Read(context.Context, resource.ReadRequest, *resource.ReadResponse) {}

func (r *hostResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (r *hostResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var inv, name types.String
	if req.ID != "" {
		i, n := splitImportID(req.ID)
		name = types.StringValue(n)
		inv = types.StringNull()
		if i != "" {
			inv = types.StringValue(i)
		}
	} else {
		var id hostIdentityModel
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
		resp.Diagnostics.Append(resp.Identity.Set(ctx, hostIdentityModel{Inventory: inv, Name: name})...)
	}
}

func (r *hostResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return map[int64]resource.StateUpgrader{0: legacyMapVariablesUpgrader("groups", func(id, name types.String, members types.List, vars types.Dynamic) any {
		return hostModel{
			ID: id, Name: name, Groups: members, Variables: vars,
			Inventory:  types.StringNull(),
			Connection: types.ObjectNull(connectionAttrTypes()),
			PasswordWO: types.StringNull(), PasswordWOVersion: types.StringNull(),
			PrivateKeyWO: types.StringNull(), PrivateKeyWOVersion: types.StringNull(),
			BecomePasswordWO: types.StringNull(), BecomePasswordWOVersion: types.StringNull(),
		}
	})}
}

func (r *hostResource) write(ctx context.Context, get stateGetter, state stateSetter, identity identitySetter, diags diagAppender) {
	var m hostModel
	diags.Append(get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	if _, err := hostModelVars(ctx, m.Variables, m.Connection); err != nil {
		diags.AddAttributeError(path.Root("connection_options"), "Invalid host connection", err.Error())
		return
	}
	m.ID = m.Name
	// Write-only values are null in the plan already; make it explicit.
	m.PasswordWO, m.PrivateKeyWO, m.BecomePasswordWO = types.StringNull(), types.StringNull(), types.StringNull()
	diags.Append(state.Set(ctx, &m)...)
	if identity != nil {
		diags.Append(identity.Set(ctx, hostIdentityModel{Inventory: m.Inventory, Name: m.Name})...)
	}
}
