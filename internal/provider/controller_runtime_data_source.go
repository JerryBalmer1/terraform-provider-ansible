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
	ExecutionTarget  types.String `tfsdk:"execution_target"`
	EngineHost       types.String `tfsdk:"engine_host"`
	RunnerPath       types.String `tfsdk:"runner_path"`
	RequireValid     types.Bool   `tfsdk:"require_valid"`
	OS               types.String `tfsdk:"os"`
	Arch             types.String `tfsdk:"arch"`
	Valid            types.Bool   `tfsdk:"valid"`
	Reason           types.String `tfsdk:"reason"`
	EngineVersion    types.String `tfsdk:"engine_version"`
	EngineAPIVersion types.String `tfsdk:"engine_api_version"`
	EngineOS         types.String `tfsdk:"engine_os"`
	LineagePlugin    types.Bool   `tfsdk:"lineage_plugin"`
}

func (d *controllerRuntimeDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_controller_runtime"
}

func (d *controllerRuntimeDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Checks whether this controller can run playbooks on an execution target, without running anything. " +
			"`container` asks the Docker Engine for its version (and requires a Linux-containers engine); `local` needs a POSIX " +
			"controller with `ansible-runner` on PATH and is always invalid on native Windows; `receptor` is not supported yet and always reports `valid = false`.\n\n" +
			"An invalid runtime is reported through `valid` and `reason`. Set `require_valid = true` to turn it into an error.",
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
			"require_valid": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Fail with an error diagnostic when the runtime is not valid. Default `false`.",
			},
			"os":                 schema.StringAttribute{Computed: true, MarkdownDescription: "Controller OS (`linux`, `darwin`, `windows`, ...)."},
			"arch":               schema.StringAttribute{Computed: true, MarkdownDescription: "Controller CPU architecture."},
			"valid":              schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether runs on this target can work from this controller."},
			"reason":             schema.StringAttribute{Computed: true, MarkdownDescription: "Why the runtime is invalid (empty when valid)."},
			"engine_version":     schema.StringAttribute{Computed: true, MarkdownDescription: "Docker Engine version (`container` only; null otherwise or when unreachable)."},
			"engine_api_version": schema.StringAttribute{Computed: true, MarkdownDescription: "Docker Engine API version (`container` only)."},
			"engine_os":          schema.StringAttribute{Computed: true, MarkdownDescription: "Engine OS type (`linux` or `windows`; `container` only)."},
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
	m.Valid = types.BoolValue(valid)
	m.Reason = types.StringValue(reason)
	if !valid && m.RequireValid.ValueBool() {
		resp.Diagnostics.AddAttributeError(tfpath.Root("execution_target"), "Execution target not usable on this controller", reason)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
