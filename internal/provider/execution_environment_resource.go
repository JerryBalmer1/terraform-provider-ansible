package provider

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/builder"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/lineage"
)

var (
	_ resource.Resource               = (*eeResource)(nil)
	_ resource.ResourceWithModifyPlan = (*eeResource)(nil)
)

// NewExecutionEnvironmentResource is the ansible_execution_environment
// resource, wired to the lineage plugin shipped with this provider.
func NewExecutionEnvironmentResource() resource.Resource {
	return &eeResource{pluginFiles: func() (fs.FS, error) { return eeLineagePluginFiles() }}
}

// eeLineagePluginFiles is the lineage plugin source; tests replace it.
var eeLineagePluginFiles = lineage.PluginFiles

type eeResource struct {
	// pluginFiles supplies the lineage plugin tree (injected for tests).
	pluginFiles func() (fs.FS, error)
}

type eeModel struct {
	BaseImage            types.String         `tfsdk:"base_image"`
	AnsibleCore          types.String         `tfsdk:"ansible_core"`
	AnsibleRunner        types.String         `tfsdk:"ansible_runner"`
	PythonInterpreter    *eePythonModel       `tfsdk:"python_interpreter"`
	Requirements         *eeRequirementsModel `tfsdk:"requirements"`
	Exclude              *eeExcludeModel      `tfsdk:"exclude"`
	AdditionalBuildSteps *eeStepsModel        `tfsdk:"additional_build_steps"`
	AdditionalBuildFiles []eeBuildFileModel   `tfsdk:"additional_build_files"`
	BuildArgDefaults     map[string]string    `tfsdk:"build_arg_defaults"`
	Options              *eeOptionsModel      `tfsdk:"options"`
	GalaxySignatures     *eeGalaxySigModel    `tfsdk:"galaxy_signatures"`
	PowerShell           *eePowerShellModel   `tfsdk:"powershell"`
	IncludeLineagePlugin types.Bool           `tfsdk:"include_lineage_plugin"`
	IncludeReceptor      types.Bool           `tfsdk:"include_receptor"`
	ContextPath          types.String         `tfsdk:"context_path"`
	RenderOnly           types.Bool           `tfsdk:"render_only"`
	Containerfile        types.String         `tfsdk:"containerfile"`
	DefinitionYAML       types.String         `tfsdk:"definition_yaml"`
	ContextSHA256        types.String         `tfsdk:"context_sha256"`
	Warnings             types.List           `tfsdk:"warnings"`
}

type eePythonModel struct {
	PackageSystem types.String `tfsdk:"package_system"`
	PythonPath    types.String `tfsdk:"python_path"`
}

type eeRequirementsModel struct {
	RequirementsYML types.String `tfsdk:"requirements_yml"`
	RequirementsTXT types.String `tfsdk:"requirements_txt"`
	BindepTXT       types.String `tfsdk:"bindep_txt"`
}

type eeExcludeModel struct {
	Python             []string `tfsdk:"python"`
	System             []string `tfsdk:"system"`
	AllFromCollections []string `tfsdk:"all_from_collections"`
}

type eeStepsModel struct {
	PrependBase    []string `tfsdk:"prepend_base"`
	AppendBase     []string `tfsdk:"append_base"`
	PrependGalaxy  []string `tfsdk:"prepend_galaxy"`
	AppendGalaxy   []string `tfsdk:"append_galaxy"`
	PrependBuilder []string `tfsdk:"prepend_builder"`
	AppendBuilder  []string `tfsdk:"append_builder"`
	PrependFinal   []string `tfsdk:"prepend_final"`
	AppendFinal    []string `tfsdk:"append_final"`
}

type eeBuildFileModel struct {
	Src  types.String `tfsdk:"src"`
	Dest types.String `tfsdk:"dest"`
}

type eeOptionsModel struct {
	PackageManagerPath     types.String     `tfsdk:"package_manager_path"`
	SkipAnsibleCheck       types.Bool       `tfsdk:"skip_ansible_check"`
	SkipPipInstall         types.Bool       `tfsdk:"skip_pip_install"`
	RelaxPasswdPermissions types.Bool       `tfsdk:"relax_passwd_permissions"`
	Workdir                types.String     `tfsdk:"workdir"`
	User                   types.String     `tfsdk:"user"`
	ContainerInit          *eeContainerInit `tfsdk:"container_init"`
	Tags                   []string         `tfsdk:"tags"`
}

type eeContainerInit struct {
	PackagePip types.String `tfsdk:"package_pip"`
	Entrypoint types.String `tfsdk:"entrypoint"`
	Cmd        types.String `tfsdk:"cmd"`
}

type eeGalaxySigModel struct {
	Keyring                     types.String `tfsdk:"keyring"`
	RequiredValidSignatureCount types.Int64  `tfsdk:"required_valid_signature_count"`
	IgnoreSignatureStatusCodes  []string     `tfsdk:"ignore_signature_status_codes"`
}

type eePowerShellModel struct {
	Version       types.String      `tfsdk:"version"`
	SHA256X64     types.String      `tfsdk:"sha256_x64"`
	SHA256Arm64   types.String      `tfsdk:"sha256_arm64"`
	Repository    types.String      `tfsdk:"repository"`
	RepositoryURI types.String      `tfsdk:"repository_uri"`
	Modules       []eePSModuleModel `tfsdk:"modules"`
	ModulesJSON   types.String      `tfsdk:"modules_json"`
}

type eePSModuleModel struct {
	Name       types.String `tfsdk:"name"`
	Version    types.String `tfsdk:"version"`
	Repository types.String `tfsdk:"repository"`
	Prerelease types.Bool   `tfsdk:"prerelease"`
}

func (r *eeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_execution_environment"
}

func eeOptStr(desc string) schema.StringAttribute {
	return schema.StringAttribute{Optional: true, MarkdownDescription: desc}
}

func eeOptList(desc string) schema.ListAttribute {
	return schema.ListAttribute{ElementType: types.StringType, Optional: true, MarkdownDescription: desc}
}

func (r *eeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	stepAttrs := map[string]schema.Attribute{}
	for _, k := range builder.StepSections {
		stepAttrs[k] = eeOptList("Containerfile lines inserted at `" + k + "`, one directive per element.")
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Renders an execution environment (EE) build context: the `Containerfile` and `_build/` directory that " +
			"`ansible-builder create` (3.2.0, definition version 3) would write, generated in Go so it works on Windows. " +
			"The provider never builds the image: point the Docker provider's image build at `context_path` " +
			"(with `dockerfile = \"Containerfile\"`) and use `context_sha256` as its rebuild trigger.\n\n" +
			"On top of builder v3 it compiles three extensions away into plain `additional_build_files` and " +
			"`additional_build_steps.append_final`, so `definition_yaml` is a pure v3 definition: `powershell` " +
			"(pinned PowerShell plus PSResourceGet modules), `include_lineage_plugin` (the provider's ansible-runner " +
			"lineage plugin) and `include_receptor` (a pinned receptor binary; the provider's receptor execution target is not supported yet).\n\n" +
			"Outputs are computed at plan time from local inputs only (no network). Base images must be RPM/dnf " +
			"based, as ansible-builder requires; UBI 9 (`registry.access.redhat.com/ubi9/ubi`) is the tested family.",
		Attributes: map[string]schema.Attribute{
			"base_image": schema.StringAttribute{Required: true,
				MarkdownDescription: "Base image (`images.base_image.name`), with a tag or digest. Must be RPM/dnf based: Debian, Ubuntu, " +
					"Alpine, SUSE and the Debian-based official `python`/`node`/`golang` images are rejected; images that are not " +
					"recognisably UBI/RHEL/CentOS/Rocky/Alma/Fedora or an Ansible EE get a warning."},
			"ansible_core": schema.StringAttribute{Required: true,
				MarkdownDescription: "pip requirement for ansible-core (`dependencies.ansible_core.package_pip`), for example `ansible-core==2.18.6`."},
			"ansible_runner": schema.StringAttribute{Required: true,
				MarkdownDescription: "pip requirement for ansible-runner (`dependencies.ansible_runner.package_pip`), for example `ansible-runner==2.4.1`. " +
					"The provider's run engine needs 2.4.x."},
			"python_interpreter": schema.SingleNestedAttribute{Optional: true,
				MarkdownDescription: "`dependencies.python_interpreter`. UBI 9's default `python3` is 3.9, too old for current ansible-core; " +
					"set `package_system = \"python3.12\"` and `python_path = \"/usr/bin/python3.12\"`.",
				Attributes: map[string]schema.Attribute{
					"package_system": eeOptStr("System package that provides the interpreter, installed in the base stage."),
					"python_path":    eeOptStr("Interpreter path (`PYCMD`). Default `/usr/bin/python3`."),
				}},
			"requirements": schema.SingleNestedAttribute{Optional: true,
				MarkdownDescription: "File contents for `dependencies.galaxy`, `.python` and `.system`. Pass `data.ansible_requirements.<name>` " +
					"directly or set the strings yourself. Empty strings are omitted.",
				Attributes: map[string]schema.Attribute{
					"requirements_yml": eeOptStr("ansible-galaxy `requirements.yml` content (collections and roles)."),
					"requirements_txt": eeOptStr("pip `requirements.txt` content."),
					"bindep_txt":       eeOptStr("bindep `bindep.txt` content."),
				}},
			"exclude": schema.SingleNestedAttribute{Optional: true,
				MarkdownDescription: "`dependencies.exclude`: drop requirements that collections declare.",
				Attributes: map[string]schema.Attribute{
					"python":               eeOptList("Python package names (exact, or `~regex`)."),
					"system":               eeOptList("System package names (exact, or `~regex`)."),
					"all_from_collections": eeOptList("Collections whose Python and system requirements are all ignored."),
				}},
			"additional_build_steps": schema.SingleNestedAttribute{Optional: true,
				MarkdownDescription: "`additional_build_steps`. `append_final` runs as root before the image's `USER`; provider extension steps " +
					"(PowerShell, receptor, lineage plugin) come first in it. Do not put `USER` directives here.",
				Attributes: stepAttrs},
			"additional_build_files": schema.ListNestedAttribute{Optional: true,
				MarkdownDescription: "`additional_build_files`: files copied into `_build/<dest>/` for `COPY` steps. Relative `src` globs resolve " +
					"against Terraform's working directory; prefer `\"${path.module}/files/*.cfg\"`.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"src":  schema.StringAttribute{Required: true, MarkdownDescription: "File, directory or glob. A directory's contents are copied."},
					"dest": schema.StringAttribute{Required: true, MarkdownDescription: "Directory under `_build/`; relative, without `..`."},
				}}},
			"build_arg_defaults": schema.MapAttribute{ElementType: types.StringType, Optional: true,
				MarkdownDescription: "`build_arg_defaults`: keys `ANSIBLE_GALAXY_CLI_COLLECTION_OPTS`, `ANSIBLE_GALAXY_CLI_ROLE_OPTS`, `PKGMGR_PRESERVE_CACHE`."},
			"options": schema.SingleNestedAttribute{Optional: true,
				MarkdownDescription: "v3 `options`. Unset values take ansible-builder's defaults.",
				Attributes: map[string]schema.Attribute{
					"package_manager_path": schema.StringAttribute{Optional: true,
						MarkdownDescription: "Package manager (`PKGMGR`): `/usr/bin/dnf` (default) or `/usr/bin/microdnf` for minimal images.",
						Validators:          []validator.String{stringvalidator.RegexMatches(eeAbsPathRe, "must be an absolute path")}},
					"skip_ansible_check":       schema.BoolAttribute{Optional: true, MarkdownDescription: "Skip the check that ansible-core and ansible-runner are installed. Default `false`."},
					"skip_pip_install":         schema.BoolAttribute{Optional: true, MarkdownDescription: "Skip installing pip in the base stage. Default `false`."},
					"relax_passwd_permissions": schema.BoolAttribute{Optional: true, MarkdownDescription: "Make `/etc/passwd` group-writable for arbitrary UIDs. Default `true`."},
					"workdir":                  eeOptStr("Final `WORKDIR`, created group-writable. Default `/runner`; empty string for none."),
					"user":                     eeOptStr("Final `USER`. Default `1000`."),
					"container_init": schema.SingleNestedAttribute{Optional: true,
						MarkdownDescription: "`options.container_init`. When set, unset members are omitted (no default ENTRYPOINT, CMD or init package), as in ansible-builder.",
						Attributes: map[string]schema.Attribute{
							"package_pip": eeOptStr("pip package for the init process. Default `dumb-init==1.2.5`."),
							"entrypoint":  eeOptStr("Literal `ENTRYPOINT` value. Default `[\"/opt/builder/bin/entrypoint\", \"dumb-init\"]`."),
							"cmd":         eeOptStr("Literal `CMD` value. Default `[\"bash\"]`."),
						}},
					"tags": eeOptList("`options.tags`. Recorded in `definition_yaml` only; image names belong to the Docker provider."),
				}},
			"galaxy_signatures": schema.SingleNestedAttribute{Optional: true,
				MarkdownDescription: "Collection signature verification in the galaxy stage (ansible-builder's `--galaxy-*` flags). Without it, verification is disabled.",
				Attributes: map[string]schema.Attribute{
					"keyring": schema.StringAttribute{Required: true,
						MarkdownDescription: "Local path of the GPG keyring; copied to `_build/keyring.gpg`."},
					"required_valid_signature_count": schema.Int64Attribute{Optional: true,
						MarkdownDescription: "`--required-valid-signature-count`."},
					"ignore_signature_status_codes": eeOptList("`--ignore-signature-status-code` values."),
				}},
			"powershell": schema.SingleNestedAttribute{Optional: true,
				MarkdownDescription: "Provider extension: install PowerShell (portable glibc build from the GitHub release, sha256-checked) and modules " +
					"with PSResourceGet `Install-PSResource -Scope AllUsers`. Compiled to `_build/tf-ee/powershell/` plus two `append_final` steps.",
				Attributes: map[string]schema.Attribute{
					"version": eeOptStr("PowerShell release. Default `" + eePwshDefaultVersion + "` (LTS), whose sha256 digests are pinned in the provider."),
					"sha256_x64": eeOptStr("sha256 of `powershell-<version>-linux-x64.tar.gz`. Needed to verify a non-default `version`; " +
						"without it the download is not verified."),
					"sha256_arm64":   eeOptStr("sha256 of `powershell-<version>-linux-arm64.tar.gz`."),
					"repository":     eeOptStr("Default repository name for modules. Default `PSGallery`."),
					"repository_uri": eeOptStr("If set, `repository` is registered (trusted) with this NuGet feed URI first."),
					"modules": schema.ListNestedAttribute{Optional: true,
						MarkdownDescription: "Modules to install.",
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"name":       schema.StringAttribute{Required: true, MarkdownDescription: "Module name."},
							"version":    eeOptStr("NuGet version or range; a bare version is exact."),
							"repository": eeOptStr("Repository name; default `powershell.repository`."),
							"prerelease": schema.BoolAttribute{Optional: true, MarkdownDescription: "Allow prerelease versions."},
						}}},
					"modules_json": eeOptStr("Additional modules as JSON, in the `data.ansible_requirements.powershell_modules_json` format."),
				}},
			"include_lineage_plugin": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Install the provider's ansible-runner lineage plugin (copied to `_build/lineage_plugin/`, then `pip install`ed in the final stage). " +
					"Runs read their lineage from it. Default `false`."},
			"include_receptor": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Install receptor " + eeReceptorVersion + " (`/usr/bin/receptor`, from the ansible/receptor GitHub release, sha256-checked) so the image can run as a receptor worker node. This only installs the binary: the provider's receptor execution target is not supported yet. Default `false`."},
			"context_path": schema.StringAttribute{Optional: true, Computed: true,
				MarkdownDescription: "Directory to render into. The provider owns `Containerfile` and `_build/` there and replaces them on every change; " +
					"other files are left alone. Default `<user cache dir>/terraform-provider-ansible/ee/<first 16 hex of context_sha256>`. " +
					"Null when `render_only` is set and no path is given."},
			"render_only": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Only compute `definition_yaml`, `containerfile` and `context_sha256`; write nothing. Default `false`."},
			"containerfile": schema.StringAttribute{Computed: true, MarkdownDescription: "The rendered `Containerfile`."},
			"definition_yaml": schema.StringAttribute{Computed: true,
				MarkdownDescription: "The compiled `execution-environment.yml` (pure v3). Extension files appear as `additional_build_files` " +
					"with `.terraform-provider-ansible/...` sources, which only this provider can supply."},
			"context_sha256": schema.StringAttribute{Computed: true,
				MarkdownDescription: "sha256 over the rendered tree (`Containerfile` and `_build/`): sorted `<path>\\0<sha256 of file>\\n` lines. " +
					"Refresh recomputes it from disk, so edits under `context_path` show up as drift."},
			"warnings": schema.ListAttribute{ElementType: types.StringType, Computed: true,
				MarkdownDescription: "Non-fatal findings (ansible-builder's warnings and the provider's)."},
		},
	}
}

var eeAbsPathRe = regexp.MustCompile(`^/`)

func (r *eeResource) spec(m *eeModel) (eeSpec, error) {
	s := eeSpec{
		BaseImage:       m.BaseImage.ValueString(),
		AnsibleCore:     m.AnsibleCore.ValueString(),
		AnsibleRunner:   m.AnsibleRunner.ValueString(),
		IncludeLineage:  m.IncludeLineagePlugin.ValueBool(),
		IncludeReceptor: m.IncludeReceptor.ValueBool(),
		Steps:           map[string][]string{},
	}
	if wd, err := os.Getwd(); err == nil {
		s.BaseDir = wd
	}
	if p := m.PythonInterpreter; p != nil {
		s.PythonPackageSys, s.PythonPath = p.PackageSystem.ValueString(), p.PythonPath.ValueString()
	}
	if q := m.Requirements; q != nil {
		s.RequirementsYML, s.RequirementsTXT, s.BindepTXT = q.RequirementsYML.ValueString(), q.RequirementsTXT.ValueString(), q.BindepTXT.ValueString()
	}
	if e := m.Exclude; e != nil {
		s.ExcludePython, s.ExcludeSystem, s.ExcludeCollection = e.Python, e.System, e.AllFromCollections
	}
	if st := m.AdditionalBuildSteps; st != nil {
		for k, v := range map[string][]string{
			"prepend_base": st.PrependBase, "append_base": st.AppendBase,
			"prepend_galaxy": st.PrependGalaxy, "append_galaxy": st.AppendGalaxy,
			"prepend_builder": st.PrependBuilder, "append_builder": st.AppendBuilder,
			"prepend_final": st.PrependFinal, "append_final": st.AppendFinal,
		} {
			if len(v) > 0 {
				s.Steps[k] = v
			}
		}
	}
	for _, f := range m.AdditionalBuildFiles {
		s.BuildFiles = append(s.BuildFiles, builder.BuildFile{Src: f.Src.ValueString(), Dest: f.Dest.ValueString()})
	}
	if len(m.BuildArgDefaults) > 0 {
		s.BuildArgDefaults = map[string]string{}
		for k, v := range m.BuildArgDefaults {
			s.BuildArgDefaults[k] = v
		}
	}
	if o := m.Options; o != nil {
		bo := &builder.Options{}
		bp := func(b types.Bool) *bool {
			if b.IsNull() || b.IsUnknown() {
				return nil
			}
			v := b.ValueBool()
			return &v
		}
		sp := func(v types.String) *string {
			if v.IsNull() || v.IsUnknown() {
				return nil
			}
			x := v.ValueString()
			return &x
		}
		bo.PackageManagerPath = sp(o.PackageManagerPath)
		bo.SkipAnsibleCheck = bp(o.SkipAnsibleCheck)
		bo.SkipPipInstall = bp(o.SkipPipInstall)
		bo.RelaxPasswdPermissions = bp(o.RelaxPasswdPermissions)
		bo.Workdir = sp(o.Workdir)
		bo.User = sp(o.User)
		if ci := o.ContainerInit; ci != nil {
			bo.ContainerInit = &builder.ContainerInit{PackagePip: sp(ci.PackagePip), Entrypoint: sp(ci.Entrypoint), Cmd: sp(ci.Cmd)}
		}
		if o.Tags != nil {
			bo.Tags, bo.TagsSet = o.Tags, true
		}
		s.Options = bo
	}
	if g := m.GalaxySignatures; g != nil {
		s.GalaxyKeyring = g.Keyring.ValueString()
		if s.GalaxyKeyring != "" && !filepath.IsAbs(s.GalaxyKeyring) {
			s.GalaxyKeyring = filepath.Join(s.BaseDir, s.GalaxyKeyring)
		}
		s.GalaxySigCount = int(g.RequiredValidSignatureCount.ValueInt64())
		s.GalaxyIgnoreCodes = g.IgnoreSignatureStatusCodes
	}
	if p := m.PowerShell; p != nil {
		ps := &eePowerShell{Version: p.Version.ValueString(), SHA256X64: p.SHA256X64.ValueString(), SHA256Arm64: p.SHA256Arm64.ValueString(),
			Repository: p.Repository.ValueString(), RepositoryURI: p.RepositoryURI.ValueString()}
		for _, mm := range p.Modules {
			ps.Modules = append(ps.Modules, eePSModule{Name: mm.Name.ValueString(), Version: mm.Version.ValueString(),
				Repository: mm.Repository.ValueString(), Prerelease: mm.Prerelease.ValueBool()})
		}
		if j := strings.TrimSpace(p.ModulesJSON.ValueString()); j != "" {
			var extra []eePSModule
			if err := eeDecodeJSONStrict(j, &extra); err != nil {
				return s, fmt.Errorf("powershell.modules_json: %w", err)
			}
			ps.Modules = append(ps.Modules, extra...)
		}
		s.PowerShell = ps
	}
	return s, nil
}

// eeRender is everything computed from the configuration.
type eeRender struct {
	ctx      *builder.Context
	yaml     string
	warnings []string
}

func (r *eeResource) render(m *eeModel) (*eeRender, error) {
	s, err := r.spec(m)
	if err != nil {
		return nil, err
	}
	def, opts, warnings, err := compileEE(s, r.pluginFiles)
	if err != nil {
		return nil, err
	}
	ctx, err := builder.Render(def, opts)
	if err != nil {
		return nil, err
	}
	y, err := def.MarshalYAML()
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, ctx.Warnings...)
	return &eeRender{ctx: ctx, yaml: string(y), warnings: warnings}, nil
}

func defaultEEContextPath(sha string) (string, error) {
	c, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(c, "terraform-provider-ansible", "ee", sha[:16]), nil
}

func (m *eeModel) setRendered(rr *eeRender) diag.Diagnostics {
	var diags diag.Diagnostics
	m.Containerfile = types.StringValue(rr.ctx.Containerfile)
	m.DefinitionYAML = types.StringValue(rr.yaml)
	m.ContextSHA256 = types.StringValue(rr.ctx.SHA256())
	vals := make([]attr.Value, 0, len(rr.warnings))
	for _, w := range rr.warnings {
		vals = append(vals, types.StringValue(w))
	}
	l, d := types.ListValue(types.StringType, vals)
	diags.Append(d...)
	m.Warnings = l
	return diags
}

func (r *eeResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var cfgPath types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("context_path"), &cfgPath)...)
	if !req.Config.Raw.IsFullyKnown() {
		for _, a := range []string{"containerfile", "definition_yaml", "context_sha256"} {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(a), types.StringUnknown())...)
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("warnings"), types.ListUnknown(types.StringType))...)
		if cfgPath.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("context_path"), types.StringUnknown())...)
		}
		return
	}
	var m eeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rr, err := r.render(&m)
	if err != nil {
		resp.Diagnostics.AddError("Invalid execution environment", err.Error())
		return
	}
	for _, w := range rr.warnings {
		resp.Diagnostics.AddWarning("Execution environment warning", w)
	}
	resp.Diagnostics.Append(m.setRendered(rr)...)
	if cfgPath.IsNull() {
		if m.RenderOnly.ValueBool() {
			m.ContextPath = types.StringNull()
		} else {
			p, err := defaultEEContextPath(rr.ctx.SHA256())
			if err != nil {
				resp.Diagnostics.AddError("No default context_path", err.Error())
				return
			}
			m.ContextPath = types.StringValue(p)
		}
	}
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &m)...)
}

// apply renders and writes; shared by Create and Update.
func (r *eeResource) apply(ctx context.Context, plan *eeModel, diags *diag.Diagnostics) {
	planned := plan.ContextSHA256
	rr, err := r.render(plan)
	if err != nil {
		diags.AddError("Invalid execution environment", err.Error())
		return
	}
	diags.Append(plan.setRendered(rr)...)
	if !planned.IsUnknown() && !planned.IsNull() && planned.ValueString() != plan.ContextSHA256.ValueString() {
		diags.AddError("Execution environment inputs changed during apply",
			"The build context rendered at apply time differs from the one planned (context_sha256 "+planned.ValueString()+
				" planned, "+plan.ContextSHA256.ValueString()+" now). A file it reads (additional_build_files, the galaxy keyring "+
				"or the lineage plugin) changed after the plan. Run terraform plan again.")
		return
	}
	if plan.ContextPath.IsUnknown() || plan.ContextPath.IsNull() {
		if plan.RenderOnly.ValueBool() {
			plan.ContextPath = types.StringNull()
		} else {
			p, err := defaultEEContextPath(rr.ctx.SHA256())
			if err != nil {
				diags.AddError("No default context_path", err.Error())
				return
			}
			plan.ContextPath = types.StringValue(p)
		}
	}
	if plan.RenderOnly.ValueBool() {
		return
	}
	if err := rr.ctx.WriteTo(plan.ContextPath.ValueString()); err != nil {
		diags.AddError("Writing the build context failed", err.Error())
	}
}

func (r *eeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan eeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *eeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state eeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !state.RenderOnly.ValueBool() && !state.ContextPath.IsNull() &&
		(plan.RenderOnly.ValueBool() || state.ContextPath.ValueString() != plan.ContextPath.ValueString()) {
		removeEEContext(state.ContextPath.ValueString(), &resp.Diagnostics)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *eeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state eeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.RenderOnly.ValueBool() || state.ContextPath.IsNull() {
		return
	}
	sum, err := builder.HashDir(state.ContextPath.ValueString(), builder.DefaultOutputFilename)
	if errors.Is(err, fs.ErrNotExist) {
		// The rendered context is gone (cache cleared, another machine):
		// plan a fresh render.
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading the build context failed", err.Error())
		return
	}
	state.ContextSHA256 = types.StringValue(sum)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *eeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state eeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !state.RenderOnly.ValueBool() && !state.ContextPath.IsNull() {
		removeEEContext(state.ContextPath.ValueString(), &resp.Diagnostics)
	}
}

// removeEEContext deletes what the resource rendered, and the directory
// itself when nothing else is left in it.
func removeEEContext(dir string, diags *diag.Diagnostics) {
	if err := builder.RemoveRendered(dir, builder.DefaultOutputFilename); err != nil {
		diags.AddWarning("Could not remove the old build context", err.Error())
		return
	}
	_ = os.Remove(dir) // only succeeds when empty
}
