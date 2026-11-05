package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = (*requirementsDataSource)(nil)

// NewRequirementsDataSource is data.ansible_requirements.
func NewRequirementsDataSource() datasource.DataSource { return &requirementsDataSource{} }

type requirementsDataSource struct{}

type requirementsModel struct {
	Collection      []reqCollectionModel     `tfsdk:"collection"`
	Role            []reqRoleModel           `tfsdk:"role"`
	PythonPackage   []reqPythonModel         `tfsdk:"python_package"`
	SystemPackage   []reqSystemModel         `tfsdk:"system_package"`
	PowerShell      []reqPowerShellModel     `tfsdk:"powershell_module"`
	GalaxyServer    []reqGalaxyServerModel   `tfsdk:"galaxy_server"`
	SignaturePolicy *reqSignaturePolicyModel `tfsdk:"signature_policy"`
	RequirementsYML types.String             `tfsdk:"requirements_yml"`
	RequirementsTXT types.String             `tfsdk:"requirements_txt"`
	BindepTXT       types.String             `tfsdk:"bindep_txt"`
	PowerShellJSON  types.String             `tfsdk:"powershell_modules_json"`
	GalaxyCfg       types.String             `tfsdk:"galaxy_cfg"`
	GalaxyArgs      []types.String           `tfsdk:"galaxy_install_args"`
	Unpinned        []types.String           `tfsdk:"unpinned"`
	Warnings        []types.String           `tfsdk:"warnings"`
	ContentHash     types.String             `tfsdk:"content_hash"`
}

type reqCollectionModel struct {
	Name       types.String   `tfsdk:"name"`
	Version    types.String   `tfsdk:"version"`
	Source     types.String   `tfsdk:"source"`
	Type       types.String   `tfsdk:"type"`
	Signatures []types.String `tfsdk:"signatures"`
}

type reqRoleModel struct {
	Name    types.String `tfsdk:"name"`
	Src     types.String `tfsdk:"src"`
	Scm     types.String `tfsdk:"scm"`
	Version types.String `tfsdk:"version"`
}

type reqPythonModel struct {
	Requirement types.String   `tfsdk:"requirement"`
	Hashes      []types.String `tfsdk:"hashes"`
}

type reqSystemModel struct {
	Name     types.String   `tfsdk:"name"`
	Version  types.String   `tfsdk:"version"`
	Profiles []types.String `tfsdk:"profiles"`
}

type reqPowerShellModel struct {
	Name       types.String `tfsdk:"name"`
	Version    types.String `tfsdk:"version"`
	Repository types.String `tfsdk:"repository"`
	Prerelease types.Bool   `tfsdk:"prerelease"`
}

type reqGalaxyServerModel struct {
	ID            types.String `tfsdk:"id"`
	URL           types.String `tfsdk:"url"`
	AuthURL       types.String `tfsdk:"auth_url"`
	ValidateCerts types.Bool   `tfsdk:"validate_certs"`
}

type reqSignaturePolicyModel struct {
	Keyring                 types.String   `tfsdk:"keyring"`
	RequiredValidSignatures types.String   `tfsdk:"required_valid_signatures"`
	IgnoreStatusCodes       []types.String `tfsdk:"ignore_signature_status_codes"`
}

func (d *requirementsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_requirements"
}

func (d *requirementsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	strList := func(desc string) schema.ListAttribute {
		return schema.ListAttribute{ElementType: types.StringType, Optional: true, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Normalises Ansible collection, role, Python, system (bindep) and PowerShell requirements into " +
			"canonical files and a content hash. It is pure: it runs in the provider process, reads no files, makes no " +
			"network calls and works on Windows. Entries are de-duplicated and sorted, so the outputs only change when the " +
			"requirements do. Feed `requirements_yml`, `requirements_txt` and `bindep_txt` to " +
			"`ansible_execution_environment.requirements`, and use `content_hash` as an image rebuild trigger.",
		Blocks: map[string]schema.Block{
			"collection": schema.ListNestedBlock{
				MarkdownDescription: "An Ansible collection for the `collections:` list of `requirements.yml`.",
				NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
					"name": schema.StringAttribute{Required: true,
						MarkdownDescription: "Collection name `namespace.name` for Galaxy collections; for other `type`s, the URL, git URL (`git+https://host/repo.git`) or path ansible-galaxy accepts."},
					"version": schema.StringAttribute{Optional: true,
						MarkdownDescription: "Version specifier: `==1.2.3` or bare `1.2.3` (exact), or a range such as `>=1.0.0,<2.0.0`. For `type = \"git\"`, a branch, tag or commit. Only exact versions and full git commit hashes count as pinned."},
					"source": schema.StringAttribute{Optional: true,
						MarkdownDescription: "Galaxy server to install from: a server URL or the `id` of a `galaxy_server` block."},
					"type": schema.StringAttribute{Optional: true,
						MarkdownDescription: "Source type: one of `galaxy`, `git`, `url`, `file`, `dir`, `subdirs`. ansible-galaxy infers it from `name` when unset.",
						Validators:          []validator.String{stringvalidator.OneOf(collectionTypes...)}},
					"signatures": schema.ListAttribute{ElementType: types.StringType, Optional: true,
						MarkdownDescription: "Detached signature URLs or paths. ansible-galaxy verifies signatures only for collections from a Galaxy server."},
				}},
			},
			"role": schema.ListNestedBlock{
				MarkdownDescription: "An Ansible role for the `roles:` list of `requirements.yml`. Roles take exact refs only; ranges are rejected.",
				NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
					"src": schema.StringAttribute{Required: true,
						MarkdownDescription: "Galaxy `namespace.role`, a git URL, or a `.tar.gz` URL."},
					"name": schema.StringAttribute{Optional: true, MarkdownDescription: "Name to install the role as."},
					"scm": schema.StringAttribute{Optional: true, MarkdownDescription: "`git` or `hg` for an SCM `src`.",
						Validators: []validator.String{stringvalidator.OneOf(roleScms...)}},
					"version": schema.StringAttribute{Optional: true,
						MarkdownDescription: "Tag, branch or commit. A role with a `version` counts as pinned."},
				}},
			},
			"python_package": schema.ListNestedBlock{
				MarkdownDescription: "A Python package for `requirements.txt`.",
				NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
					"requirement": schema.StringAttribute{Required: true,
						MarkdownDescription: "A PEP 508 requirement line, for example `pypsrp[kerberos]==0.8.1`. Pinned when its only specifier is `==` or `===` without a wildcard."},
					"hashes": strList("pip hash-checking values such as `sha256:<hex>`. When any package has hashes, all must (pip's rule)."),
				}},
			},
			"system_package": schema.ListNestedBlock{
				MarkdownDescription: "A system package for `bindep.txt`, rendered as `name [profiles] version`.",
				NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
					"name": schema.StringAttribute{Required: true, MarkdownDescription: "Package name, for example `krb5-workstation`."},
					"version": schema.StringAttribute{Optional: true,
						MarkdownDescription: "bindep version constraints, for example `>=1.2,<2`. Pinned only with a single `==` constraint."},
					"profiles": strList("bindep selectors, for example `[\"platform:rpm\"]` or `[\"platform:rpm\", \"compile\"]`. In an execution environment, " +
						"`compile` packages are installed only in the builder stage and `epel` enables EPEL. Order is kept."),
				}},
			},
			"powershell_module": schema.ListNestedBlock{
				MarkdownDescription: "A PowerShell module for `powershell_modules_json` (PSResourceGet `Install-PSResource` parameters). " +
					"Pass it to `ansible_execution_environment.powershell.modules` for the image, or to the `pwsh_modules` role for Windows targets.",
				NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
					"name": schema.StringAttribute{Required: true, MarkdownDescription: "Module name, for example `Pester`."},
					"version": schema.StringAttribute{Optional: true,
						MarkdownDescription: "NuGet version or range, for example `[5.0.0,6.0.0)`. A bare version such as `5.6.1` means **exactly** that version."},
					"repository": schema.StringAttribute{Optional: true, MarkdownDescription: "Repository name, for example `PSGallery`."},
					"prerelease": schema.BoolAttribute{Optional: true, MarkdownDescription: "Allow prerelease versions."},
				}},
			},
			"galaxy_server": schema.ListNestedBlock{
				MarkdownDescription: "A Galaxy or Automation Hub server for `galaxy_cfg`. Order is kept: it is ansible-galaxy's search order. " +
					"Tokens are never accepted here; supply them at build or run time (for example `ANSIBLE_GALAXY_SERVER_<ID>_TOKEN`).",
				NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
					"id":             schema.StringAttribute{Required: true, MarkdownDescription: "Server id (letters, digits, `_`), used in `server_list` and as a collection `source`."},
					"url":            schema.StringAttribute{Required: true, MarkdownDescription: "API URL, ending in `/`."},
					"auth_url":       schema.StringAttribute{Optional: true, MarkdownDescription: "SSO token endpoint (Automation Hub)."},
					"validate_certs": schema.BoolAttribute{Optional: true, MarkdownDescription: "TLS certificate validation; ansible-galaxy's default when unset."},
				}},
			},
			"signature_policy": schema.SingleNestedBlock{
				MarkdownDescription: "Collection signature verification, rendered as `galaxy_install_args`.",
				Attributes: map[string]schema.Attribute{
					"keyring": schema.StringAttribute{Optional: true, MarkdownDescription: "GPG keyring path as seen by ansible-galaxy (`--keyring`)."},
					"required_valid_signatures": schema.StringAttribute{Optional: true,
						MarkdownDescription: "`--required-valid-signature-count`: a number or `all`; a `+` prefix fails when a collection has no signatures."},
					"ignore_signature_status_codes": strList("GPG status codes to ignore (`--ignore-signature-status-code`)."),
				},
			},
		},
		Attributes: map[string]schema.Attribute{
			"requirements_yml": schema.StringAttribute{Computed: true,
				MarkdownDescription: "ansible-galaxy `requirements.yml` with `collections:` and `roles:`, sorted by name. Empty when there are none."},
			"requirements_txt": schema.StringAttribute{Computed: true, MarkdownDescription: "pip `requirements.txt`, sorted by normalised package name."},
			"bindep_txt":       schema.StringAttribute{Computed: true, MarkdownDescription: "bindep `bindep.txt`, sorted by package name."},
			"powershell_modules_json": schema.StringAttribute{Computed: true,
				MarkdownDescription: "JSON list of `{name, version, repository, prerelease}` objects, sorted by name. `[]` when there are none."},
			"galaxy_cfg": schema.StringAttribute{Computed: true,
				MarkdownDescription: "`ansible.cfg` fragment with `[galaxy] server_list` and one `[galaxy_server.<id>]` section per server, without credentials."},
			"galaxy_install_args": schema.ListAttribute{ElementType: types.StringType, Computed: true,
				MarkdownDescription: "`ansible-galaxy collection install` arguments from `signature_policy`."},
			"unpinned": schema.ListAttribute{ElementType: types.StringType, Computed: true,
				MarkdownDescription: "Entries without an exact pin, as `<kind>:<name>` (`collection:`, `role:`, `python:`, `system:`, `powershell:`), sorted."},
			"warnings": schema.ListAttribute{ElementType: types.StringType, Computed: true,
				MarkdownDescription: "Non-fatal findings, also reported as warning diagnostics."},
			"content_hash": schema.StringAttribute{Computed: true,
				MarkdownDescription: "sha256 (hex) over the canonical outputs. Changes exactly when an output changes."},
		},
	}
}

func reqStrs(in []types.String) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !s.IsNull() && !s.IsUnknown() {
			out = append(out, s.ValueString())
		}
	}
	return out
}

func reqTStrs(in []string) []types.String {
	out := make([]types.String, 0, len(in))
	for _, s := range in {
		out = append(out, types.StringValue(s))
	}
	return out
}

func (m *requirementsModel) input() requirementsInput {
	var in requirementsInput
	for _, c := range m.Collection {
		in.Collections = append(in.Collections, reqCollection{Name: c.Name.ValueString(), Version: c.Version.ValueString(),
			Source: c.Source.ValueString(), Type: c.Type.ValueString(), Signatures: reqStrs(c.Signatures)})
	}
	for _, r := range m.Role {
		in.Roles = append(in.Roles, reqRole{Name: r.Name.ValueString(), Src: r.Src.ValueString(), Scm: r.Scm.ValueString(), Version: r.Version.ValueString()})
	}
	for _, p := range m.PythonPackage {
		in.Python = append(in.Python, reqPython{Requirement: p.Requirement.ValueString(), Hashes: reqStrs(p.Hashes)})
	}
	for _, s := range m.SystemPackage {
		in.System = append(in.System, reqSystem{Name: s.Name.ValueString(), Version: s.Version.ValueString(), Profiles: reqStrs(s.Profiles)})
	}
	for _, p := range m.PowerShell {
		in.PowerShell = append(in.PowerShell, reqPowerShell{Name: p.Name.ValueString(), Version: p.Version.ValueString(),
			Repository: p.Repository.ValueString(), Prerelease: p.Prerelease.ValueBool()})
	}
	for _, g := range m.GalaxyServer {
		s := reqGalaxyServer{ID: g.ID.ValueString(), URL: g.URL.ValueString(), AuthURL: g.AuthURL.ValueString()}
		if !g.ValidateCerts.IsNull() {
			v := g.ValidateCerts.ValueBool()
			s.ValidateCerts = &v
		}
		in.GalaxyServers = append(in.GalaxyServers, s)
	}
	if sp := m.SignaturePolicy; sp != nil && (!sp.Keyring.IsNull() || !sp.RequiredValidSignatures.IsNull() || len(sp.IgnoreStatusCodes) > 0) {
		in.SignaturePolicy = &reqSignaturePolicy{Keyring: sp.Keyring.ValueString(), RequiredValidSignatures: sp.RequiredValidSignatures.ValueString(),
			IgnoreSignatureStatusCodes: reqStrs(sp.IgnoreStatusCodes)}
	}
	return in
}

func (d *requirementsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m requirementsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	out, err := renderRequirements(m.input())
	if err != nil {
		resp.Diagnostics.AddError("Invalid requirements", err.Error())
		return
	}
	for _, w := range out.Warnings {
		resp.Diagnostics.AddWarning("Requirements warning", w)
	}
	m.RequirementsYML = types.StringValue(out.RequirementsYML)
	m.RequirementsTXT = types.StringValue(out.RequirementsTXT)
	m.BindepTXT = types.StringValue(out.BindepTXT)
	m.PowerShellJSON = types.StringValue(out.PowerShellModulesJSON)
	m.GalaxyCfg = types.StringValue(out.GalaxyCfg)
	m.GalaxyArgs = reqTStrs(out.GalaxyInstallArgs)
	m.Unpinned = reqTStrs(out.Unpinned)
	m.Warnings = reqTStrs(out.Warnings)
	m.ContentHash = types.StringValue(out.ContentHash)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
