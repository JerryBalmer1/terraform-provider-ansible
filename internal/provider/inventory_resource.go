package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/inventory"
)

var (
	_ resource.Resource                = (*inventoryResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*inventoryResource)(nil)
	_ resource.ResourceWithIdentity    = (*inventoryResource)(nil)
	_ resource.ResourceWithImportState = (*inventoryResource)(nil)
)

// NewInventoryResource returns the ansible_inventory resource.
func NewInventoryResource() resource.Resource { return &inventoryResource{} }

type inventoryResource struct{}

type inventoryModel struct {
	ID               types.String  `tfsdk:"id"`
	Name             types.String  `tfsdk:"name"`
	Hosts            types.Dynamic `tfsdk:"hosts"`
	Groups           types.Dynamic `tfsdk:"groups"`
	GroupMemberships types.Dynamic `tfsdk:"group_memberships"`
	Variables        types.Dynamic `tfsdk:"variables"`
	Sources          types.List    `tfsdk:"sources"`
	Rendered         types.String  `tfsdk:"rendered"`
	ContentSHA256    types.String  `tfsdk:"content_sha256"`
}

type inventorySourceModel struct {
	Path    types.String `tfsdk:"path"`
	Content types.String `tfsdk:"content"`
	Format  types.String `tfsdk:"format"`
}

type inventoryIdentityModel struct {
	Name types.String `tfsdk:"name"`
}

func (r *inventoryResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_inventory"
}

func (r *inventoryResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Materialises hosts, groups, memberships and static inventory sources into one Ansible YAML " +
			"inventory (`rendered`), the string `ansible_playbook_run` takes as `inventory`. Pure and local: nothing is " +
			"contacted, and `rendered` is recomputed at every plan, so edits to source files show up as a diff.\n\n" +
			"**Merge order** (later wins per variable key; group membership is always unioned): `sources` in list order, " +
			"then `groups`, then `hosts` (variables plus `connection_options`-derived `ansible_*` variables), then " +
			"`group_memberships`, then `variables` (as group `all` variables).\n\n" +
			"**Secrets.** `rendered` never contains secrets the provider knows about: `ansible_host` write-only attributes " +
			"are not retained by Terraform and so cannot be rendered. Anything you put in `variables` or in sources is " +
			"rendered and stored in state as written; keep secrets in Ansible Vault or pass them to the run as write-only " +
			"attributes.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Same as `name`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("default"),
				MarkdownDescription: "Inventory name, used for the resource identity and matching `ansible_host.inventory`. Defaults to `default`.",
				Validators:          nameValidators(),
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"hosts": schema.DynamicAttribute{
				Optional: true,
				MarkdownDescription: "List of hosts. Each element is either a host name string or an object with `name` and " +
					"optional `groups`, `variables` and `connection_options`, which is exactly the shape of an `ansible_host` resource, so " +
					"`hosts = [ansible_host.web, ansible_host.db]` or `hosts = values(ansible_host.all)` works. A name may appear once.",
			},
			"groups": schema.DynamicAttribute{
				Optional: true,
				MarkdownDescription: "List of groups. Each element is a group name string or an object with `name` and optional " +
					"`children`, `variables` and `hosts`; `ansible_group` resources fit as is.",
			},
			"group_memberships": schema.DynamicAttribute{
				Optional:            true,
				MarkdownDescription: "List of objects with `group` and `hosts`, for example `ansible_group_membership` resources. Additive.",
			},
			"variables": schema.DynamicAttribute{
				Optional:            true,
				MarkdownDescription: "Variables for group `all`. Rendered in plain text.",
				Validators:          []validator.Dynamic{variablesObjectValidator{}},
			},
			"sources": schema.ListNestedAttribute{
				Optional: true,
				MarkdownDescription: "Static inventories merged first, each given by `path` or inline `content`. INI and YAML/JSON " +
					"static inventories are supported; inventory plugin configurations (`plugin:`) and scripts are not.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"path": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "Path to an inventory file, relative to the working directory (use `path.module`). Read at every plan.",
							Validators: []validator.String{
								stringvalidator.ExactlyOneOf(path.MatchRelative().AtParent().AtName("content")),
							},
						},
						"content": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "Inline inventory text.",
						},
						"format": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "`auto` (default), `ini`, `yaml` or `json`. `auto` treats content that parses as a YAML mapping as YAML and anything else as INI.",
							Validators:          []validator.String{stringvalidator.OneOf(inventory.Formats...)},
						},
					},
				},
			},
			"rendered": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "The inventory as Ansible YAML, ready to be written as the runner `inventory/hosts` file. " +
					"Shape: `all.vars` (group `all` variables), `all.hosts.<host>` (every host with **all** its variables), " +
					"`all.children.<group>` (every other group, flat, with `vars`, `hosts: {<host>: null}` and " +
					"`children: {<group>: null}`). Keys are sorted, so the text is stable.",
			},
			"content_sha256": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Lowercase hex SHA-256 of `rendered`; use it as an action trigger.",
			},
		},
	}
}

func (r *inventoryResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{RequiredForImport: true, Description: "Inventory name."},
		},
	}
}

// render builds and renders the model. It returns errUnknownValue when inputs
// are not yet known.
func (r *inventoryResource) render(ctx context.Context, m inventoryModel) (string, []string, error) {
	in := managedInventoryInput{Hosts: m.Hosts, Groups: m.Groups, Memberships: m.GroupMemberships}
	if m.Sources.IsUnknown() {
		return "", nil, errUnknownValue
	}
	if !m.Sources.IsNull() {
		var srcs []inventorySourceModel
		if diags := m.Sources.ElementsAs(ctx, &srcs, false); diags.HasError() {
			// Unknown nested values surface as conversion errors.
			return "", nil, errUnknownValue
		}
		for _, s := range srcs {
			if s.Path.IsUnknown() || s.Content.IsUnknown() || s.Format.IsUnknown() {
				return "", nil, errUnknownValue
			}
			in.Sources = append(in.Sources, inventorySource{Path: s.Path.ValueString(), Content: s.Content.ValueString(), Format: s.Format.ValueString()})
		}
	}
	vars, err := dynamicToVars(ctx, m.Variables)
	if err != nil {
		return "", nil, err
	}
	in.Variables = vars
	res, err := buildManagedInventory(ctx, in)
	if err != nil {
		return "", nil, err
	}
	out, err := res.Inventory.RenderYAML()
	return out, res.SecretHosts, err
}

func secretHostsWarning(hosts []string) (string, string) {
	return "Host write-only secrets are not part of the inventory",
		fmt.Sprintf("Hosts %s set a *_wo_version, but Terraform does not keep write-only values, so `rendered` cannot "+
			"contain them. Pass connection and become secrets to `ansible_playbook_run` through its write-only attributes.",
			strings.Join(hosts, ", "))
}

func (r *inventoryResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var m inventoryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.ID = m.Name
	out, secretHosts, err := r.render(ctx, m)
	switch {
	case errors.Is(err, errUnknownValue):
		m.Rendered, m.ContentSHA256 = types.StringUnknown(), types.StringUnknown()
	case err != nil:
		resp.Diagnostics.AddError("Invalid inventory", err.Error())
		return
	default:
		m.Rendered, m.ContentSHA256 = types.StringValue(out), types.StringValue(inventory.SHA256Hex(out))
		if len(secretHosts) > 0 {
			resp.Diagnostics.AddWarning(secretHostsWarning(secretHosts))
		}
	}
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &m)...)
}

func (r *inventoryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m inventoryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &m, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, inventoryIdentityModel{Name: m.Name})...)
}

func (r *inventoryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m inventoryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &m, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, inventoryIdentityModel{Name: m.Name})...)
}

func (r *inventoryResource) apply(ctx context.Context, m *inventoryModel, diags diagAppender) {
	out, _, err := r.render(ctx, *m)
	if err != nil {
		diags.AddError("Invalid inventory", err.Error())
		return
	}
	if !m.Rendered.IsUnknown() && !m.Rendered.IsNull() && m.Rendered.ValueString() != out {
		diags.AddError("Inventory changed during apply",
			"An inventory source changed between plan and apply. Run terraform plan again.")
		return
	}
	m.ID = m.Name
	m.Rendered = types.StringValue(out)
	m.ContentSHA256 = types.StringValue(inventory.SHA256Hex(out))
}

func (r *inventoryResource) Read(context.Context, resource.ReadRequest, *resource.ReadResponse) {}

func (r *inventoryResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *inventoryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("name"), path.Root("name"), req, resp)
	name := req.ID
	if name == "" && req.Identity != nil {
		var id inventoryIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &id)...)
		name = id.Name.ValueString()
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), name)...)
}
