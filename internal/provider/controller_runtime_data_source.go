package provider

import (
	"context"
	"fmt"
	osexec "os/exec"
	"runtime"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec/receptor"
)

// controllerRuntimeDataSource is ansible_controller_runtime: checks whether
// this controller can run playbooks on an execution target. It only probes
// (a Docker Engine version call, a PATH lookup); it never runs a container
// or Ansible.
type controllerRuntimeDataSource struct {
	deps runDeps
}

var (
	_ datasource.DataSource                   = (*controllerRuntimeDataSource)(nil)
	_ datasource.DataSourceWithValidateConfig = (*controllerRuntimeDataSource)(nil)
)

// NewControllerRuntimeDataSource returns the ansible_controller_runtime data source.
func NewControllerRuntimeDataSource() datasource.DataSource {
	return &controllerRuntimeDataSource{deps: runDependencies}
}

const runProbeTimeout = 10 * time.Second

type controllerRuntimeModel struct {
	ExecutionTarget   types.String `tfsdk:"execution_target"`
	EngineHost        types.String `tfsdk:"engine_host"`
	RunnerPath        types.String `tfsdk:"runner_path"`
	Image             types.String `tfsdk:"image"`
	RequireValid      types.Bool   `tfsdk:"require_valid"`
	OS                types.String `tfsdk:"os"`
	Arch              types.String `tfsdk:"arch"`
	Valid             types.Bool   `tfsdk:"valid"`
	Reason            types.String `tfsdk:"reason"`
	EngineVersion     types.String `tfsdk:"engine_version"`
	EngineAPIVersion  types.String `tfsdk:"engine_api_version"`
	EngineOS          types.String `tfsdk:"engine_os"`
	LineagePlugin     types.Bool   `tfsdk:"lineage_plugin"`
	ImagePresent      types.Bool   `tfsdk:"image_present"`
	RegistryReachable types.Bool   `tfsdk:"registry_reachable"`
}

func (d *controllerRuntimeDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_controller_runtime"
}

func (d *controllerRuntimeDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Checks whether this controller can run playbooks on an execution target, without running anything. " +
			"`container` asks the Docker Engine for its version (and requires a Linux-containers engine); `local` needs a POSIX " +
			"controller with `ansible-runner` on PATH and is always invalid on native Windows; `receptor` is not supported yet and always reports `valid = false`.\n\n" +
			"An invalid runtime is reported through `valid` and `reason`. Set `require_valid = true` to turn it into an error.\n\n" +
			"With `execution_target = \"container\"` and `image` set, it also asks the engine whether it has that image (`image_present`) and, if not, " +
			"whether the engine can reach the image's registry (`registry_reachable`). Nothing is pulled and no credentials are sent.",
		Attributes: map[string]schema.Attribute{
			"execution_target": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "`container` or `local`. `receptor` is accepted but not supported yet.",
			},
			"engine_host": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Docker Engine endpoint for `container` (default: `DOCKER_HOST`, else the platform default). " +
					"Podman's Docker-compatible API socket was tested with Podman 4.9.3, rootful and rootless (experiment 04).",
			},
			"runner_path": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "ansible-runner executable for `local` (default: found on PATH).",
			},
			"image": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Image reference to check, for example `registry.example.com/team/ee:1`. Only used with the `container` target; ignored, with a warning, for the others. " +
					"The engine answers, through its distribution inspect call, so the result is the engine's own view and not this machine's. " +
					"If the registry host is `localhost`, in `127.0.0.0/8` or `::1` and the engine could not connect to it, `reason` ends with a hint. What the hint says depends on what the engine reports about itself: " +
					"on Docker Desktop it explains that the engine connects from a VM, where 127.0.0.1 is not your computer, and prints the fix (experiment 05); on Podman it says only what experiment 06 measured; " +
					"for any other engine it is one neutral paragraph; if the engine cannot be asked what it is, there is no hint.",
			},
			"require_valid": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Fail with an error diagnostic when the runtime is not valid. Default `false`.",
			},
			"os":                 schema.StringAttribute{Computed: true, MarkdownDescription: "Controller OS (`linux`, `darwin`, `windows`, ...)."},
			"arch":               schema.StringAttribute{Computed: true, MarkdownDescription: "Controller CPU architecture."},
			"valid":              schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether runs on this target can work from this controller."},
			"reason":             schema.StringAttribute{Computed: true, MarkdownDescription: "Why the runtime is invalid (empty when valid). When the runtime is valid, `image` is set, is not present and its registry is not reachable (or the engine cannot check, see `registry_reachable`), it holds that reason instead, and `valid` stays true."},
			"engine_version":     schema.StringAttribute{Computed: true, MarkdownDescription: "Docker Engine version (`container` only; null otherwise or when unreachable)."},
			"engine_api_version": schema.StringAttribute{Computed: true, MarkdownDescription: "Docker Engine API version (`container` only)."},
			"engine_os":          schema.StringAttribute{Computed: true, MarkdownDescription: "Engine OS type (`linux` or `windows`; `container` only)."},
			"image_present":      schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the engine already has `image` (`container` with `image` set; null otherwise or when the engine could not be asked)."},
			"registry_reachable": schema.BoolAttribute{
				Computed: true,
				MarkdownDescription: "Only when `image` is not present: whether the engine reached the image's registry. Any answer from the registry counts, including 401, 403 and 404 (the registry is there; you may just need credentials). " +
					"Null when the image is present, `image` is not set, or the target is not `container`. When false, `reason` says why. " +
					"Also null (unknown) when the engine does not support the check: Podman's Docker-compatible API answers that its distribution inspect call is not supported (every release before v6.2.0, from source; experiment 06), " +
					"and that answer is not a registry answering. `reason` then says the engine does not support the check; `image_present` is not affected.",
			},
			"lineage_plugin": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "`local` only: whether ansible-runner's Python has the lineage plugin. Null for other targets (the EE image decides).",
			},
		},
	}
}

func (d *controllerRuntimeDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var m controllerRuntimeModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || m.ExecutionTarget.IsNull() || m.ExecutionTarget.IsUnknown() {
		return
	}
	switch m.ExecutionTarget.ValueString() {
	case runTargetContainer, runTargetLocal, runTargetReceptor:
	default:
		resp.Diagnostics.AddAttributeError(tfpath.Root("execution_target"), "Invalid execution_target",
			fmt.Sprintf("execution_target must be container, local or receptor; got %q.", m.ExecutionTarget.ValueString()))
	}
}

func (d *controllerRuntimeDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m controllerRuntimeModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	goos := d.deps.goos
	m.OS = types.StringValue(goos)
	m.Arch = types.StringValue(runtime.GOARCH)
	m.EngineVersion, m.EngineAPIVersion, m.EngineOS = types.StringNull(), types.StringNull(), types.StringNull()
	m.LineagePlugin = types.BoolNull()
	m.ImagePresent, m.RegistryReachable = types.BoolNull(), types.BoolNull()

	valid, reason := true, ""
	switch m.ExecutionTarget.ValueString() {
	case runTargetContainer:
		pctx, cancel := context.WithTimeout(ctx, runProbeTimeout)
		info, err := d.deps.probeEngine(pctx, m.EngineHost.ValueString())
		cancel()
		switch {
		case err != nil:
			valid, reason = false, fmt.Sprintf("cannot reach the Docker Engine: %v", err)
		default:
			m.EngineVersion = types.StringValue(info.Version)
			m.EngineAPIVersion = types.StringValue(info.APIVersion)
			m.EngineOS = types.StringValue(info.OS)
			if info.OS != "" && info.OS != "linux" {
				valid, reason = false, fmt.Sprintf("the Docker Engine runs %s containers; execution environments are Linux images (switch Docker Desktop to Linux containers)", info.OS)
			}
		}
		if valid && m.Image.ValueString() != "" {
			reason = d.checkImage(ctx, &m)
		}
	case runTargetLocal:
		if goos == "windows" {
			valid, reason = false, "the local target is not supported on native Windows: ansible-runner and ansible-core are POSIX-only. Use the container target."
			break
		}
		runner := m.RunnerPath.ValueString()
		if runner == "" {
			runner = "ansible-runner"
		}
		if _, err := osexec.LookPath(runner); err != nil {
			valid, reason = false, fmt.Sprintf("%s not found: %v", runner, err)
			break
		}
		if ok, err := d.deps.localPlugin(ctx, m.RunnerPath.ValueString()); err == nil {
			m.LineagePlugin = types.BoolValue(ok)
		}
	case runTargetReceptor:
		valid, reason = false, receptor.NotSupportedMessage
	}
	if m.ExecutionTarget.ValueString() != runTargetContainer && m.Image.ValueString() != "" {
		resp.Diagnostics.AddAttributeWarning(tfpath.Root("image"), "image is ignored",
			fmt.Sprintf("image is only checked for the container target; execution_target is %q.", m.ExecutionTarget.ValueString()))
	}
	m.Valid = types.BoolValue(valid)
	m.Reason = types.StringValue(reason)
	if !valid && m.RequireValid.ValueBool() {
		resp.Diagnostics.AddAttributeError(tfpath.Root("execution_target"), "Execution target not usable on this controller", reason)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// checkImage asks the engine about m.Image, fills image_present and registry_reachable, and returns
// the reason to report ("" when the image is present or its registry answered).
func (d *controllerRuntimeDataSource) checkImage(ctx context.Context, m *controllerRuntimeModel) string {
	ictx, cancel := context.WithTimeout(ctx, runProbeTimeout)
	defer cancel()
	st, err := d.deps.inspectImage(ictx, m.EngineHost.ValueString(), m.Image.ValueString())
	if err != nil {
		return fmt.Sprintf("cannot ask the Docker Engine about image %s: %v", m.Image.ValueString(), err)
	}
	m.ImagePresent = types.BoolValue(st.Present)
	// An engine that cannot do the check leaves registry_reachable null (unknown), never true or false.
	if st.RegistryChecked && !st.RegistryUnsupported {
		m.RegistryReachable = types.BoolValue(st.RegistryReachable)
	}
	return st.Reason
}
