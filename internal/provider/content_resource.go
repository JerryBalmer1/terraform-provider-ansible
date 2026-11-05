package provider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/content"
)

var (
	_ resource.Resource                     = (*contentResource)(nil)
	_ resource.ResourceWithModifyPlan       = (*contentResource)(nil)
	_ resource.ResourceWithConfigValidators = (*contentResource)(nil)
)

// NewContentResource is the ansible_content resource.
func NewContentResource() resource.Resource { return &contentResource{fetcher: &content.Fetcher{}} }

type contentResource struct {
	fetcher *content.Fetcher
}

type contentModel struct {
	ID          types.String        `tfsdk:"id"`
	Source      *contentSourceModel `tfsdk:"source"`
	Destination types.String        `tfsdk:"destination"`
	Path        types.String        `tfsdk:"path"`
	Digest      types.String        `tfsdk:"digest"`
	ResolvedRef types.String        `tfsdk:"resolved_ref"`
}

type contentSourceModel struct {
	Type   types.String `tfsdk:"type"`
	URI    types.String `tfsdk:"uri"`
	Ref    types.String `tfsdk:"ref"`
	Subdir types.String `tfsdk:"subdir"`
	SHA256 types.String `tfsdk:"sha256"`
	Server types.String `tfsdk:"server"`
}

func (s *contentSourceModel) source() content.Source {
	return content.Source{
		Type: s.Type.ValueString(), URI: s.URI.ValueString(), Ref: s.Ref.ValueString(),
		Subdir: s.Subdir.ValueString(), SHA256: s.SHA256.ValueString(), Server: s.Server.ValueString(),
	}
}

func (r *contentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_content"
}

func (r *contentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Ansible project content (playbooks, roles, collections) materialised into a local directory from a local " +
			"directory, a git repository, a Galaxy collection or a tarball. Pass `path` to `ansible_playbook_run.content`.\n\n" +
			"Fetching happens at apply time; git goes through go-git in-process (no git binary). `digest` is a normalised sha256 " +
			"of the materialised tree. Refresh recomputes it from disk: if the directory is gone or was edited, the resource is " +
			"planned for re-creation. For `type = \"local\"`, plan also re-reads the source directory and plans an update when it " +
			"changed. Remote sources are not re-checked at plan time, so pin `ref` to a tag or commit (or `sha256` for tarballs).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true,
				MarkdownDescription: "Random identifier; also the name of the directory under `destination`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"destination": schema.StringAttribute{Optional: true,
				MarkdownDescription: "Parent directory for the materialised content; the content goes to `<destination>/<id>`. Default " +
					"`<user cache dir>/terraform-provider-ansible/content` (for example `%LOCALAPPDATA%` on Windows, `~/.cache` on Linux). " +
					"Changing it replaces the resource.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"path": schema.StringAttribute{Computed: true,
				MarkdownDescription: "Absolute path of the directory holding the content (after `subdir` selection).",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"digest": schema.StringAttribute{Computed: true,
				MarkdownDescription: "sha256 (hex) over the sorted `<path>\\0<sha256 of file>\\n` lines of every regular file; `.git` directories, " +
					"empty directories, modes and symlinks are excluded, so it is the same on Windows and Linux.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"resolved_ref": schema.StringAttribute{Computed: true,
				MarkdownDescription: "What `ref` resolved to: the full commit hash (git), the collection version (galaxy), `sha256:<hex>` of " +
					"the archive (tarball) or the absolute source directory (local).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		},
		Blocks: map[string]schema.Block{
			"source": schema.SingleNestedBlock{
				MarkdownDescription: "Where the content comes from. Required.",
				Validators:          []validator.Object{objectvalidator.IsRequired()},
				Attributes: map[string]schema.Attribute{
					"type": schema.StringAttribute{Optional: true,
						MarkdownDescription: "`local`, `git`, `galaxy` or `tarball`.",
						Validators:          []validator.String{stringvalidator.OneOf(content.Types...)}},
					"uri": schema.StringAttribute{Optional: true,
						MarkdownDescription: "`local`: a directory. `git`: a clone URL (`https://`, `ssh://` without credentials in the URL) or a local " +
							"repository path. `galaxy`: the collection name `namespace.name`. `tarball`: an `http(s)` URL or a local `.tar.gz`/`.tar` file."},
					"ref": schema.StringAttribute{Optional: true,
						MarkdownDescription: "`git`: branch, tag or full commit hash (default `HEAD`). `galaxy`: exact collection version (default the highest)."},
					"subdir": schema.StringAttribute{Optional: true,
						MarkdownDescription: "Relative directory inside the content to materialise instead of the whole tree (no `..`). For tarballs " +
							"it applies after a single top-level directory is stripped."},
					"sha256": schema.StringAttribute{Optional: true,
						MarkdownDescription: "Expected sha256 of the archive (`tarball`, `galaxy`); the apply fails on a mismatch. Galaxy downloads are " +
							"always checked against the digest the server publishes.",
						Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^(sha256:)?[0-9a-fA-F]{64}$`), "must be 64 hex digits")}},
					"server": schema.StringAttribute{Optional: true,
						MarkdownDescription: "`galaxy` only: API root. Default `" + content.DefaultGalaxyServer + "`. Anonymous access only."},
				},
			},
		},
	}
}

func (r *contentResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{contentSourceValidator{}}
}

type contentSourceValidator struct{}

func (contentSourceValidator) Description(context.Context) string {
	return "source.type and source.uri are required; ref, sha256 and server only where they apply"
}
func (v contentSourceValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (contentSourceValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var s *contentSourceModel
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("source"), &s)...)
	if resp.Diagnostics.HasError() || s == nil {
		return
	}
	p := path.Root("source")
	if s.Type.IsNull() {
		resp.Diagnostics.AddAttributeError(p.AtName("type"), "Missing source type", "source.type is required.")
	}
	if s.URI.IsNull() {
		resp.Diagnostics.AddAttributeError(p.AtName("uri"), "Missing source uri", "source.uri is required.")
	}
	if s.Type.IsUnknown() || s.Type.IsNull() {
		return
	}
	t := s.Type.ValueString()
	if !s.Ref.IsNull() && (t == content.TypeLocal || t == content.TypeTarball) {
		resp.Diagnostics.AddAttributeError(p.AtName("ref"), "ref does not apply", "source.ref is only used with type git or galaxy.")
	}
	if !s.SHA256.IsNull() && (t == content.TypeLocal || t == content.TypeGit) {
		resp.Diagnostics.AddAttributeError(p.AtName("sha256"), "sha256 does not apply", "source.sha256 is only used with type tarball or galaxy.")
	}
	if !s.Server.IsNull() && t != content.TypeGalaxy {
		resp.Diagnostics.AddAttributeError(p.AtName("server"), "server does not apply", "source.server is only used with type galaxy.")
	}
	if !s.URI.IsUnknown() && (t == content.TypeGit || t == content.TypeTarball) {
		if u, err := url.Parse(s.URI.ValueString()); err == nil && u.User != nil {
			if _, hasPassword := u.User.Password(); hasPassword {
				resp.Diagnostics.AddAttributeWarning(p.AtName("uri"), "Credentials in the source URL",
					"The URL contains a password. It is stored in state in clear text; use a credential-free URL.")
			}
		}
	}
}

// ModifyPlan re-reads local sources at plan time: a changed source
// directory plans an update.
func (r *contentResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var plan, state contentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || plan.Source == nil || state.Source == nil {
		return
	}
	changed := *plan.Source != *state.Source
	if !changed && plan.Source.Type.ValueString() == content.TypeLocal && !plan.Source.URI.IsUnknown() {
		d, err := content.LocalDigest(plan.Source.source())
		if err != nil {
			resp.Diagnostics.AddAttributeWarning(path.Root("source").AtName("uri"), "Cannot read the local source", err.Error())
			return
		}
		changed = d != state.Digest.ValueString()
	}
	if changed {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("digest"), types.StringUnknown())...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("resolved_ref"), types.StringUnknown())...)
	}
}

func contentRoot(dest types.String) (string, error) {
	if !dest.IsNull() && dest.ValueString() != "" {
		return filepath.Abs(dest.ValueString())
	}
	return content.DefaultRoot()
}

func (r *contentResource) materialise(ctx context.Context, m *contentModel, diags *diag.Diagnostics) bool {
	res, err := r.fetcher.Materialize(ctx, m.Source.source(), m.Path.ValueString())
	if err != nil {
		diags.AddError("Materialising content failed", err.Error())
		return false
	}
	if len(res.Skipped) > 0 {
		diags.AddWarning("Some content was not materialised",
			fmt.Sprintf("Symlinks, submodules and other non-regular entries are skipped: %s", strings.Join(res.Skipped, ", ")))
	}
	m.Path = types.StringValue(res.Path)
	m.Digest = types.StringValue(res.Digest)
	m.ResolvedRef = types.StringValue(res.ResolvedRef)
	return true
}

func (r *contentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan contentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		resp.Diagnostics.AddError("Cannot generate an id", err.Error())
		return
	}
	id := hex.EncodeToString(b[:])
	root, err := contentRoot(plan.Destination)
	if err != nil {
		resp.Diagnostics.AddError("No content destination", err.Error())
		return
	}
	plan.ID = types.StringValue(id)
	plan.Path = types.StringValue(filepath.Join(root, id))
	if !r.materialise(ctx, &plan, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *contentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state contentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID, plan.Path = state.ID, state.Path
	if !r.materialise(ctx, &plan, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *contentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state contentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	d, err := content.Check(state.Path.ValueString())
	if errors.Is(err, content.ErrNotMaterialised) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading materialised content failed", err.Error())
		return
	}
	if d != state.Digest.ValueString() {
		// Edited on disk: plan a fresh copy rather than trusting it.
		resp.Diagnostics.AddWarning("Materialised content changed on disk",
			fmt.Sprintf("%s no longer matches digest %s; it will be materialised again.", state.Path.ValueString(), state.Digest.ValueString()))
		resp.State.RemoveResource(ctx)
		return
	}
}

func (r *contentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state contentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if p := state.Path.ValueString(); p != "" {
		if err := os.RemoveAll(p); err != nil {
			resp.Diagnostics.AddWarning("Could not remove materialised content", err.Error())
		}
	}
}
