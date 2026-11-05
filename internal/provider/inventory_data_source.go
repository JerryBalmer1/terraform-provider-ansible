package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/inventory"
)

var (
	_ datasource.DataSource                     = (*inventoryDataSource)(nil)
	_ datasource.DataSourceWithConfigValidators = (*inventoryDataSource)(nil)
)

// NewInventoryDataSource returns the ansible_inventory data source.
func NewInventoryDataSource() datasource.DataSource { return &inventoryDataSource{} }

type inventoryDataSource struct{}

type inventoryDataModel struct {
	Source  types.String  `tfsdk:"source"`
	Content types.String  `tfsdk:"content"`
	Format  types.String  `tfsdk:"format"`
	Group   types.List    `tfsdk:"group"`
	JSON    types.String  `tfsdk:"json"`
	Hosts   types.Dynamic `tfsdk:"hosts"`
	Groups  types.Dynamic `tfsdk:"groups"`
}

// blockGroupLevels is how many `group` blocks may nest (root plus two), the
// depth ansible/ansible v1.5.0 accepts.
const blockGroupLevels = 3

// upstreamHostFields are the typed host attributes of ansible/ansible's
// ansible_inventory data source, in its JSON field order. Each renders as an
// inventory variable of the same name.
var upstreamHostFields = []struct {
	name, desc string
	kind       string // "string" | "int" | "bool"
	sensitive  bool
}{
	{"ansible_connection", "Connection plugin (`ssh`, `paramiko`, `psrp`, `winrm`, ...).", "string", false},
	{"ansible_host", "Address to connect to when it differs from `name`.", "string", false},
	{"ansible_port", "Connection port.", "int", false},
	{"ansible_user", "Login user.", "string", false},
	{"ansible_password", "Login password. Persisted in state (sensitive); prefer Ansible Vault.", "string", true},
	{"ansible_private_key_file", "SSH private key file path.", "string", false},
	{"ansible_ssh_common_args", "Arguments appended to ssh, scp and sftp.", "string", false},
	{"ansible_sftp_extra_args", "Extra sftp arguments.", "string", false},
	{"ansible_scp_extra_args", "Extra scp arguments.", "string", false},
	{"ansible_ssh_extra_args", "Extra ssh arguments.", "string", false},
	{"ansible_ssh_pipelining", "Enable SSH pipelining.", "bool", false},
	{"ansible_ssh_executable", "ssh executable.", "string", false},
	{"ansible_become", "Force privilege escalation.", "bool", false},
	{"ansible_become_method", "Become plugin.", "string", false},
	{"ansible_become_user", "Become user.", "string", false},
	{"ansible_become_password", "Become password. Persisted in state (sensitive); prefer Ansible Vault.", "string", true},
	{"ansible_become_exe", "Become executable.", "string", false},
	{"ansible_become_flags", "Become flags.", "string", false},
	{"ansible_shell_type", "Remote shell type.", "string", false},
	{"ansible_python_interpreter", "Remote Python interpreter.", "string", false},
	{"ansible_shell_executable", "Remote shell executable.", "string", false},
}

func (d *inventoryDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_inventory"
}

func groupBlock(level int) schema.ListNestedBlock {
	hostAttrs := map[string]schema.Attribute{
		"name": schema.StringAttribute{Required: true, MarkdownDescription: "Host name."},
		"vars": schema.MapAttribute{Optional: true, ElementType: types.StringType,
			MarkdownDescription: "Extra host variables. A key that matches a typed `ansible_*` attribute set on the same host is ignored with a warning."},
	}
	for _, f := range upstreamHostFields {
		switch f.kind {
		case "int":
			hostAttrs[f.name] = schema.Int64Attribute{Optional: true, MarkdownDescription: f.desc}
		case "bool":
			hostAttrs[f.name] = schema.BoolAttribute{Optional: true, MarkdownDescription: f.desc}
		default:
			hostAttrs[f.name] = schema.StringAttribute{Optional: true, Sensitive: f.sensitive, MarkdownDescription: f.desc}
		}
	}
	blocks := map[string]schema.Block{
		"host": schema.ListNestedBlock{
			MarkdownDescription: "A host in this group.",
			NestedObject:        schema.NestedBlockObject{Attributes: hostAttrs},
		},
	}
	if level < blockGroupLevels-1 {
		blocks["group"] = groupBlock(level + 1)
	}
	return schema.ListNestedBlock{
		MarkdownDescription: "An inventory group (compatible with `ansible/ansible` v1.5.0). Up to three levels of nested `group` blocks.",
		NestedObject: schema.NestedBlockObject{
			Attributes: map[string]schema.Attribute{
				"name": schema.StringAttribute{Required: true, MarkdownDescription: "Group name."},
				"vars": schema.MapAttribute{Optional: true, ElementType: types.StringType, MarkdownDescription: "Group variables."},
			},
			Blocks: blocks,
		},
	}
}

func (d *inventoryDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a static Ansible inventory, from a file (`source`), inline text (`content`), or " +
			"`group` blocks (the `ansible/ansible` v1.5.0 form), and exposes it as structured `hosts` and `groups` plus a " +
			"`json` rendering. INI (host ranges such as `web[01:03]`, `host:port`, `:children`, `:vars`, quoted `key=value`) " +
			"and YAML/JSON static inventories are parsed in Go, with no Ansible installed. Inventory plugin configurations " +
			"and scripts are not executed.\n\n" +
			"Like every data source, its results are stored in state: any secrets in the inventory end up there. " +
			"Keep secrets vault-encrypted (`!vault` values stay ciphertext).",
		Attributes: map[string]schema.Attribute{
			"source": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Path to a static inventory file.",
			},
			"content": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Inline static inventory text.",
			},
			"format": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "`auto` (default), `ini`, `yaml` or `json`, for `source`/`content`.",
				Validators:          []validator.String{stringvalidator.OneOf(inventory.Formats...)},
			},
			"json": schema.StringAttribute{
				Computed:  true,
				Sensitive: true,
				MarkdownDescription: "The inventory as JSON. For `group` blocks this is the `ansible/ansible` shape " +
					"(top-level groups with `hosts`, `vars` and nested `children`); for `source`/`content` it is the same " +
					"`all`-rooted shape as `ansible_inventory.rendered`. Either form is a valid Ansible YAML/JSON inventory.",
			},
			"hosts": schema.DynamicAttribute{
				Computed: true,
				MarkdownDescription: "Object keyed by host name; each value has `name`, `groups` (sorted direct groups) and " +
					"`variables` (an object with the parsed values: INI values follow ansible's literal parsing, so `port=22` " +
					"is a number).",
			},
			"groups": schema.DynamicAttribute{
				Computed:            true,
				MarkdownDescription: "Object keyed by group name; each value has `name`, `hosts` and `children` (sorted direct members) and `variables`.",
			},
		},
		Blocks: map[string]schema.Block{"group": groupBlock(0)},
	}
}

func (d *inventoryDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{inventoryDataSourceSourcesValidator{}}
}

// inventoryDataSourceSourcesValidator allows at most one of source, content
// and group blocks.
type inventoryDataSourceSourcesValidator struct{}

func (inventoryDataSourceSourcesValidator) Description(context.Context) string {
	return "at most one of source, content or group blocks may be set"
}

func (v inventoryDataSourceSourcesValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (inventoryDataSourceSourcesValidator) ValidateDataSource(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var m inventoryDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	n := 0
	for _, set := range []bool{!m.Source.IsNull(), !m.Content.IsNull(), !m.Group.IsNull() && len(m.Group.Elements()) > 0} {
		if set {
			n++
		}
	}
	if n > 1 {
		resp.Diagnostics.AddAttributeError(path.Root("source"), "Conflicting inventory inputs",
			"Set only one of `source`, `content` or `group` blocks.")
	}
}

func (d *inventoryDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m inventoryDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var (
		inv     *inventory.Inventory
		jsonOut string
		err     error
	)
	switch {
	case !m.Group.IsNull() && len(m.Group.Elements()) > 0:
		var warnings []string
		inv, jsonOut, warnings, err = inventoryFromBlocks(ctx, m.Group)
		for _, w := range warnings {
			resp.Diagnostics.AddWarning("Host variable ignored", w)
		}
	default:
		content := m.Content.ValueString()
		if !m.Source.IsNull() {
			var b []byte
			b, err = os.ReadFile(m.Source.ValueString())
			if err != nil {
				resp.Diagnostics.AddAttributeError(path.Root("source"), "Cannot read inventory", err.Error())
				return
			}
			content = string(b)
		}
		inv, err = inventory.Parse(content, m.Format.ValueString())
		if err == nil {
			jsonOut, err = inv.RenderJSON()
		}
	}
	if err != nil {
		resp.Diagnostics.AddError("Invalid inventory", err.Error())
		return
	}
	hosts, groups, err := inventoryOutputs(inv)
	if err != nil {
		resp.Diagnostics.AddError("Cannot convert inventory", err.Error())
		return
	}
	m.JSON, m.Hosts, m.Groups = types.StringValue(jsonOut), hosts, groups
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// inventoryOutputs builds the `hosts` and `groups` dynamic outputs.
func inventoryOutputs(inv *inventory.Inventory) (types.Dynamic, types.Dynamic, error) {
	hosts := map[string]any{}
	for _, n := range inv.SortedHostNames() {
		groups := inv.HostGroups(n)
		if groups == nil {
			groups = []string{}
		}
		hosts[n] = map[string]any{"name": n, "groups": groups, "variables": inv.Hosts[n].Vars}
	}
	groups := map[string]any{}
	for _, n := range inv.SortedGroupNames() {
		g := inv.Groups[n]
		hs, cs := g.SortedMembers()
		if hs == nil {
			hs = []string{}
		}
		if cs == nil {
			cs = []string{}
		}
		groups[n] = map[string]any{"name": n, "hosts": hs, "children": cs, "variables": g.Vars}
	}
	hd, err := goToDynamic(hosts)
	if err != nil {
		return types.DynamicNull(), types.DynamicNull(), err
	}
	gd, err := goToDynamic(groups)
	return hd, gd, err
}

// inventoryFromBlocks converts `group` blocks into the model and the
// ansible/ansible-compatible JSON: {"<group>": {"hosts": {"<host>": {typed
// vars, empty values omitted}}, "vars": {...}, "children": {...}}}, with
// "children" present on groups that may nest and "hosts"/"vars" omitted when
// empty.
func inventoryFromBlocks(ctx context.Context, groups types.List) (*inventory.Inventory, string, []string, error) {
	g, err := attrToGo(ctx, groups)
	if err != nil {
		return nil, "", nil, err
	}
	inv := inventory.New()
	var warnings []string
	var walk func(list any, level int, parent string) (map[string]any, error)
	walk = func(list any, level int, parent string) (map[string]any, error) {
		out := map[string]any{}
		items, _ := list.([]any)
		for _, it := range items {
			gm, _ := it.(map[string]any)
			name, _ := gm["name"].(string)
			if name == "" {
				return nil, fmt.Errorf("group name must not be empty")
			}
			grp := inv.Group(name)
			if parent != "" {
				if err := inv.AddChild(parent, name); err != nil {
					return nil, err
				}
			}
			node := map[string]any{}
			if vars, ok := gm["vars"].(map[string]any); ok && len(vars) > 0 {
				for k, v := range vars {
					grp.Vars[k] = v
				}
				node["vars"] = vars
			}
			hostsOut := map[string]any{}
			hl, _ := gm["host"].([]any)
			for _, h := range hl {
				hm, _ := h.(map[string]any)
				hn, _ := hm["name"].(string)
				if hn == "" {
					return nil, fmt.Errorf("group %q: host name must not be empty", name)
				}
				typed := map[string]any{}
				for _, f := range upstreamHostFields {
					switch v := hm[f.name].(type) {
					case nil:
					case string:
						if v != "" {
							typed[f.name] = v
						}
					case int64:
						if v != 0 {
							typed[f.name] = v
						}
					case bool:
						if v {
							typed[f.name] = v
						}
					}
				}
				vars := map[string]any{}
				if extra, ok := hm["vars"].(map[string]any); ok {
					keys := make([]string, 0, len(extra))
					for k := range extra {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					for _, k := range keys {
						if _, clash := typed[k]; clash {
							warnings = append(warnings, fmt.Sprintf("host %q: vars.%s is ignored because the typed attribute %s is set", hn, k, k))
							continue
						}
						vars[k] = extra[k]
					}
				}
				for k, v := range typed {
					vars[k] = v
				}
				hostsOut[hn] = vars
				for k, v := range vars {
					inv.Host(hn).Vars[k] = v
				}
				inv.AddHostToGroup(hn, name)
			}
			if len(hostsOut) > 0 {
				node["hosts"] = hostsOut
			}
			if level < blockGroupLevels-1 {
				children, err := walk(gm["group"], level+1, name)
				if err != nil {
					return nil, err
				}
				node["children"] = children
			}
			out[name] = node
		}
		return out, nil
	}
	tree, err := walk(g, 0, "")
	if err != nil {
		return nil, "", nil, err
	}
	if err := inv.Validate(); err != nil {
		return nil, "", nil, err
	}
	b, err := json.Marshal(tree)
	if err != nil {
		return nil, "", nil, err
	}
	return inv, string(b), warnings, nil
}
