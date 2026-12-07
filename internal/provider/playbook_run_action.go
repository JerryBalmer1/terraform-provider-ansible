package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec/container"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec/receptor"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/lineage"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/datadir"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/stream"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

// playbookRunAction is ansible_playbook_run: one playbook run on an
// execution target through the transmit -> worker -> process stream.
type playbookRunAction struct {
	deps runDeps
}

var (
	_ action.Action                   = (*playbookRunAction)(nil)
	_ action.ActionWithValidateConfig = (*playbookRunAction)(nil)
)

// NewPlaybookRunAction returns the ansible_playbook_run action.
func NewPlaybookRunAction() action.Action { return &playbookRunAction{deps: runDependencies} }

// Prompt regexes runner answers from env/passwords (the AWX patterns).
const (
	runBecomePrompt = `^BECOME [pP]assword:\s*?$`
	runSSHPrompt    = `^SSH [pP]assword:\s*?$`
)

// runSecretVarsFile is the in-memory project file that carries
// secret_extra_vars; it is passed with `-e @<file>` (relative to project/,
// runner's working directory). Its content never touches env/extravars,
// the controller disk, or the returned artifacts.
const runSecretVarsFile = ".terraform-secret-extra-vars.json"

// Timeouts handed to the target are runner's own timeouts plus this grace,
// so runner normally stops ansible first and reports status "timeout".
const runTimeoutGrace = time.Minute

type playbookRunModel struct {
	Content            types.String  `tfsdk:"content"`
	Playbook           types.String  `tfsdk:"playbook"`
	Inventory          types.String  `tfsdk:"inventory"`
	Target             types.Object  `tfsdk:"target"`
	ExtraVars          types.Dynamic `tfsdk:"extra_vars"`
	Limit              types.String  `tfsdk:"limit"`
	Tags               types.List    `tfsdk:"tags"`
	SkipTags           types.List    `tfsdk:"skip_tags"`
	StartAtTask        types.String  `tfsdk:"start_at_task"`
	CheckMode          types.Bool    `tfsdk:"check_mode"`
	DiffMode           types.Bool    `tfsdk:"diff_mode"`
	ForceHandlers      types.Bool    `tfsdk:"force_handlers"`
	FlushCache         types.Bool    `tfsdk:"flush_cache"`
	Forks              types.Int64   `tfsdk:"forks"`
	Verbosity          types.Int32   `tfsdk:"verbosity"`
	HostKeyChecking    types.Bool    `tfsdk:"host_key_checking"`
	Timeouts           types.Object  `tfsdk:"timeouts"`
	RunID              types.String  `tfsdk:"run_id"`
	ArtifactsDir       types.String  `tfsdk:"artifacts_dir"`
	VaultID            types.String  `tfsdk:"vault_id"`
	VaultPassword      types.String  `tfsdk:"vault_password"`
	BecomePassword     types.String  `tfsdk:"become_password"`
	ConnectionPassword types.String  `tfsdk:"connection_password"`
	SSHPrivateKey      types.String  `tfsdk:"ssh_private_key"`
	SecretExtraVars    types.Dynamic `tfsdk:"secret_extra_vars"`
	HostSecrets        types.Map     `tfsdk:"host_secrets"`
	MaxDepth           types.Int64   `tfsdk:"max_depth"`
	Budget             types.Int64   `tfsdk:"budget"`
}

// Spawn limits for a root run when max_depth or budget is unset. Action
// schemas have no Default, so buildRun treats null as these values.
const (
	runDefaultMaxDepth = 3
	runDefaultBudget   = 10
)

// runLineageVarPrefix is reserved for the lineage extra vars the provider
// sets (exec.ExtraVar*); user extra_vars and secret_extra_vars may not use it.
const runLineageVarPrefix = "tfansible_"

type runTargetModel struct {
	Container types.Object `tfsdk:"container"`
	Receptor  types.Object `tfsdk:"receptor"`
	Local     types.Object `tfsdk:"local"`
}

type runContainerModel struct {
	Image      types.String `tfsdk:"image"`
	EngineHost types.String `tfsdk:"engine_host"`
	Network    types.String `tfsdk:"network"`
	// RegistryAuth is write-only: Terraform only passes it in the config.
	RegistryAuth types.Object `tfsdk:"registry_auth"`
}

type runRegistryAuthModel struct {
	ServerAddress types.String `tfsdk:"server_address"`
	Username      types.String `tfsdk:"username"`
	Password      types.String `tfsdk:"password"`
}

type runLocalModel struct {
	RunnerPath types.String `tfsdk:"runner_path"`
}

//nolint:unused // receptor target is a schema-only stub until build pass 2
type runReceptorModel struct {
	Endpoint   types.String `tfsdk:"endpoint"`
	Node       types.String `tfsdk:"node"`
	WorkType   types.String `tfsdk:"work_type"`
	TLS        types.Object `tfsdk:"tls"`
	Sign       types.Bool   `tfsdk:"sign"`
	SigningKey types.String `tfsdk:"signing_key"`
}

//nolint:unused // receptor target is a schema-only stub until build pass 2
type runReceptorTLSModel struct {
	CACertFile     types.String `tfsdk:"ca_cert_file"`
	ClientCertFile types.String `tfsdk:"client_cert_file"`
	ClientKeyFile  types.String `tfsdk:"client_key_file"`
	ServerName     types.String `tfsdk:"server_name"`
}

type runTimeoutsModel struct {
	Idle types.String `tfsdk:"idle"`
	Job  types.String `tfsdk:"job"`
}

func (a *playbookRunAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_playbook_run"
}

func (a *playbookRunAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Runs an Ansible playbook with `ansible-runner worker` on an execution target. " +
			"The provider builds the runner private data directory in memory, streams it to the worker " +
			"(a one-shot container from the execution environment image, or a POSIX host subprocess; the receptor target is not supported yet), " +
			"reports each play, task and host result as progress, and keeps the artifacts under " +
			"`<artifacts_dir>/<run_id>`. A failed run becomes an error diagnostic listing the failed and unreachable " +
			"hosts and the last failing task per host.\n\n" +
			"Actions return no values. Read the result on the next plan with the `ansible_run` data source " +
			"(same `run_id` and `artifacts_dir`).\n\n" +
			"Secrets go only into write-only attributes (`vault_password`, `become_password`, `connection_password`, " +
			"`ssh_private_key`, `secret_extra_vars`); Terraform never stores them in the plan, and the provider never " +
			"writes them to runner's `env/envvars` or `env/extravars`. Needs Terraform 1.16 or later.",
		Attributes: map[string]schema.Attribute{
			"content": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Local directory with the project content (playbooks, roles, collections). " +
					"It becomes runner's `project/` directory. Use `ansible_content.<name>.path`.",
			},
			"playbook": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Playbook path relative to `content`, with forward slashes (for example `site.yml`).",
			},
			"inventory": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Inventory content (YAML, INI or JSON), written to runner's `inventory/hosts`. " +
					"Use `ansible_inventory.<name>.rendered`. This is content, not a path. It is stored in the plan, so it must not hold secrets.",
			},
			"target": schema.SingleNestedAttribute{
				Required:            true,
				MarkdownDescription: "Where the worker runs. Set exactly one of `container` or `local`. `receptor` is not supported yet.",
				Attributes: map[string]schema.Attribute{
					"container": schema.SingleNestedAttribute{
						Optional: true,
						MarkdownDescription: "Run `ansible-runner worker` in a one-shot container through the Docker Engine API. " +
							"The provider pulls a missing image but never builds one. The container is always removed.",
						Attributes: map[string]schema.Attribute{
							"image": schema.StringAttribute{
								Required: true,
								MarkdownDescription: "Execution environment image. Pin it by digest (`repo@sha256:...`) or image ID " +
									"(`sha256:...`); a tag works but draws a warning. The image needs `ansible-runner` on PATH; " +
									"the provider's base EE also carries the lineage plugin.",
							},
							"engine_host": schema.StringAttribute{
								Optional: true,
								MarkdownDescription: "Docker Engine endpoint, for example `unix:///var/run/docker.sock`, " +
									"`npipe:////./pipe/docker_engine` or `tcp://host:2376`. Default: `DOCKER_HOST`, else the platform default. " +
									"Podman's Docker-compatible API socket was tested with Podman 4.9.3, rootful and rootless (experiment 04).",
							},
							"network": schema.StringAttribute{
								Optional:            true,
								MarkdownDescription: "Docker network for the worker container, for example the network the managed hosts' containers are on.",
							},
							"registry_auth": schema.SingleNestedAttribute{
								Optional: true,
								MarkdownDescription: "Credentials for pulling `image` from a registry that needs them. Sent only as the registry auth of the image pull, " +
									"and only when the engine does not already have the image. Without it the pull is anonymous. " +
									"Reading `~/.docker/config.json` or a credential helper is not supported: pass the credentials here, " +
									"or pull the image on the engine yourself beforehand.",
								Attributes: map[string]schema.Attribute{
									"server_address": schema.StringAttribute{
										Optional:            true,
										MarkdownDescription: "Registry host, for example `registry.example.com`. Default: derived from `image` by the engine.",
									},
									"username": schema.StringAttribute{
										Optional:            true,
										MarkdownDescription: "Registry user. Required together with `password`.",
									},
									"password": schema.StringAttribute{
										Optional: true, WriteOnly: true,
										MarkdownDescription: "Registry password or token (write-only). Required together with `username`. " +
											"Pass an ephemeral value (ephemeral variable or ephemeral resource output); a literal is stored in the saved plan file. " +
											"It is never written to state, progress notes, error text or runner's env files.",
									},
								},
							},
						},
					},
					"local": schema.SingleNestedAttribute{
						Optional: true,
						MarkdownDescription: "Run `ansible-runner worker` as a subprocess on this POSIX controller. " +
							"Rejected on native Windows. Without the lineage plugin in that Python environment the run still works " +
							"and the action warns; `ansible_run` then rebuilds the lineage from the artifacts.",
						Attributes: map[string]schema.Attribute{
							"runner_path": schema.StringAttribute{
								Optional:            true,
								MarkdownDescription: "Path to `ansible-runner` (default: found on PATH).",
							},
						},
					},
					"receptor": schema.SingleNestedAttribute{
						Optional:            true,
						MarkdownDescription: "**Not supported yet.** Reserved for submitting the run as receptor work; configuring it fails validation with \"receptor target is not supported yet\". Use `container` or `local`.",
						Attributes: map[string]schema.Attribute{
							"endpoint":  schema.StringAttribute{Required: true, MarkdownDescription: "Receptor control service (socket path or `tcp://host:port`)."},
							"node":      schema.StringAttribute{Optional: true, MarkdownDescription: "Node that runs the work."},
							"work_type": schema.StringAttribute{Optional: true, MarkdownDescription: "Receptor work type that runs `ansible-runner worker` (default `ansible-runner`)."},
							"tls": schema.SingleNestedAttribute{
								Optional:            true,
								MarkdownDescription: "TLS client settings (file paths).",
								Attributes: map[string]schema.Attribute{
									"ca_cert_file":     schema.StringAttribute{Optional: true, MarkdownDescription: "CA bundle."},
									"client_cert_file": schema.StringAttribute{Optional: true, MarkdownDescription: "Client certificate."},
									"client_key_file":  schema.StringAttribute{Optional: true, MarkdownDescription: "Client key."},
									"server_name":      schema.StringAttribute{Optional: true, MarkdownDescription: "Expected server name."},
								},
							},
							"sign":        schema.BoolAttribute{Optional: true, MarkdownDescription: "Sign the work unit."},
							"signing_key": schema.StringAttribute{Optional: true, WriteOnly: true, MarkdownDescription: "PEM work-signing key (write-only). Pass an ephemeral value (ephemeral variable or ephemeral resource output); a literal is stored in the saved plan file."},
						},
					},
				},
			},
			"extra_vars": schema.DynamicAttribute{
				Optional: true,
				MarkdownDescription: "Extra variables (an object or map), written to runner's `env/extravars`. " +
					"Stored in the plan: no secrets here; use `secret_extra_vars`.",
			},
			"limit": schema.StringAttribute{Optional: true, MarkdownDescription: "Limit the run to hosts matching this pattern (`--limit`)."},
			"tags": schema.ListAttribute{
				ElementType: types.StringType, Optional: true,
				MarkdownDescription: "Run only tasks with these tags (`--tags`).",
			},
			"skip_tags": schema.ListAttribute{
				ElementType: types.StringType, Optional: true,
				MarkdownDescription: "Skip tasks with these tags (`--skip-tags`).",
			},
			"start_at_task":  schema.StringAttribute{Optional: true, MarkdownDescription: "Start at the task with this name (`--start-at-task`)."},
			"check_mode":     schema.BoolAttribute{Optional: true, MarkdownDescription: "Run in check mode (`--check`)."},
			"diff_mode":      schema.BoolAttribute{Optional: true, MarkdownDescription: "Show diffs (`--diff`)."},
			"force_handlers": schema.BoolAttribute{Optional: true, MarkdownDescription: "Run handlers even if a task fails (`--force-handlers`)."},
			"flush_cache":    schema.BoolAttribute{Optional: true, MarkdownDescription: "Clear the fact cache for every host (`--flush-cache`)."},
			"forks":          schema.Int64Attribute{Optional: true, MarkdownDescription: "Parallel processes (`--forks`)."},
			"verbosity":      schema.Int32Attribute{Optional: true, MarkdownDescription: "Verbosity 0 to 6 (`-v` ... `-vvvvvv`). Verbose output goes to the artifacts, not to progress."},
			"host_key_checking": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Sets `ANSIBLE_HOST_KEY_CHECKING`. Unset keeps runner's behaviour (runner disables host key checking).",
			},
			"timeouts": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Run timeouts as Go durations (`90s`, `30m`, `2h`). Runner enforces them and reports status `timeout`; the provider kills the worker one minute later if it is still running.",
				Attributes: map[string]schema.Attribute{
					"idle": schema.StringAttribute{Optional: true, MarkdownDescription: "Abort when Ansible prints nothing for this long. Default: none."},
					"job":  schema.StringAttribute{Optional: true, MarkdownDescription: "Abort when the whole run takes longer than this. Default: none."},
				},
			},
			"run_id": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Run identifier: the runner ident, the artifacts sub-directory, and the key `ansible_run` reads, so " +
					"every run is addressable. Letters, digits, `.`, `_`, `-`; at most 128 characters. It must be a value the next plan " +
					"can compute again: `data \"ansible_run\"` reads the run on the *next* plan, so it needs the same ID. Use a value " +
					"stored in state, for example `\"${var.env}-${random_id.run.hex}\"` with `random_id` keepers tied to whatever " +
					"triggers the run, so each new trigger gets a new ID and older runs stay on disk. Do not use `timestamp()`: it " +
					"changes on every plan, so no later plan can name the run. Re-running with the same `run_id` replaces that run's artifacts.",
			},
			"artifacts_dir": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Directory that holds run artifacts, one sub-directory per `run_id`. Default: `.terraform/ansible/runs` under Terraform's working directory.",
			},
			"vault_id": schema.StringAttribute{Optional: true, MarkdownDescription: "Vault ID label for `vault_password` (default `default`)."},
			"vault_password": schema.StringAttribute{
				Optional: true, WriteOnly: true,
				MarkdownDescription: "Ansible Vault password (write-only). Written to a vault password file in the private data directory, never to `env/envvars`. Pass an ephemeral value (ephemeral variable or ephemeral resource output); a literal is stored in the saved plan file.",
			},
			"become_password": schema.StringAttribute{
				Optional: true, WriteOnly: true,
				MarkdownDescription: "Privilege escalation password (write-only). Answers the `BECOME password:` prompt through runner's `env/passwords`. Pass an ephemeral value (ephemeral variable or ephemeral resource output); a literal is stored in the saved plan file.",
			},
			"connection_password": schema.StringAttribute{
				Optional: true, WriteOnly: true,
				MarkdownDescription: "SSH connection password (write-only). Answers the `SSH password:` prompt through runner's `env/passwords`. Pass an ephemeral value (ephemeral variable or ephemeral resource output); a literal is stored in the saved plan file.",
			},
			"ssh_private_key": schema.StringAttribute{
				Optional: true, WriteOnly: true,
				MarkdownDescription: "SSH private key in PEM/OpenSSH format (write-only). Written to runner's `env/ssh_key`; runner loads it into an ssh-agent. Pass an ephemeral value (ephemeral variable or ephemeral resource output); a literal is stored in the saved plan file.",
			},
			"host_secrets": schema.MapAttribute{
				Optional: true, WriteOnly: true,
				ElementType: types.MapType{ElemType: types.StringType},
				MarkdownDescription: "Per-host secret variables (write-only): host name -> variable name -> value, for example " +
					"`{ web01 = { ansible_password = \"...\", ansible_become_password = \"...\" } }`. Rendered as an in-memory " +
					"`host_vars/<host>/zz-terraform-host-secrets.json` next to the playbook inside the streamed project; never " +
					"written to `env/`, the controller disk, or the returned artifacts. Values of 4 or more characters are masked in the " +
					"returned artifacts and messages. Pass ephemeral values (ephemeral variable or ephemeral resource output); a literal is stored in the saved plan file.",
			},
			"secret_extra_vars": schema.DynamicAttribute{
				Optional: true, WriteOnly: true,
				MarkdownDescription: "Extra variables holding secrets (an object or map; write-only). Sent as a file inside the " +
					"streamed project directory and passed with `-e @file`; never written to `env/extravars` or the controller disk. " +
					"Keys must not overlap `extra_vars`. String values of 4 or more characters are masked in the returned artifacts and messages. Pass an ephemeral value (ephemeral variable or ephemeral resource output); a literal is stored in the saved plan file.",
			},
			"max_depth": schema.Int64Attribute{
				Optional:   true,
				Validators: []validator.Int64{int64validator.AtLeast(0)},
				MarkdownDescription: fmt.Sprintf("The deepest a spawned child run may sit in the run tree (this root run is depth 0; `0` means unbounded). "+
					"Enforced by `tfansible.harness.spawn` and by the provider. Passed to every run as the `tfansible_max_depth` extra variable. "+
					"Unset means `%d` (action arguments cannot carry a schema default, so the provider applies it).", runDefaultMaxDepth),
			},
			"budget": schema.Int64Attribute{
				Optional:   true,
				Validators: []validator.Int64{int64validator.AtLeast(0)},
				MarkdownDescription: fmt.Sprintf("The most descendant runs the whole run tree may start: a running total the provider decrements "+
					"for each child it starts (`0` means no spawns). Passed to every run as the `tfansible_budget` extra variable. "+
					"Children start after this root run finishes. "+
					"Unset means `%d` (action arguments cannot carry a schema default, so the provider applies it).", runDefaultBudget),
			},
		},
	}
}

func (a *playbookRunAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var m playbookRunModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a.validate(ctx, &m, &resp.Diagnostics)
}

// validate checks everything that does not need the filesystem or a
// target. It runs at plan time (ValidateConfig) and again in Invoke.
func (a *playbookRunAction) validate(ctx context.Context, m *playbookRunModel, diags *diag.Diagnostics) {
	if s := m.Playbook; !s.IsNull() && !s.IsUnknown() {
		p := strings.ReplaceAll(s.ValueString(), `\`, "/")
		if p == "" || path.IsAbs(p) || filepath.IsAbs(s.ValueString()) || !fsValidPath(path.Clean(p)) {
			diags.AddAttributeError(tfpath.Root("playbook"), "Invalid playbook path",
				fmt.Sprintf("playbook must be a relative path inside content without \"..\"; got %q.", s.ValueString()))
		}
	}
	if s := m.RunID; !s.IsNull() && !s.IsUnknown() && !runIDPattern.MatchString(s.ValueString()) {
		diags.AddAttributeError(tfpath.Root("run_id"), "Invalid run_id",
			fmt.Sprintf("run_id must match %s; got %q.", runIDPattern, s.ValueString()))
	}
	if v := m.Verbosity; !v.IsNull() && !v.IsUnknown() && (v.ValueInt32() < 0 || v.ValueInt32() > 6) {
		diags.AddAttributeError(tfpath.Root("verbosity"), "Invalid verbosity", "verbosity must be between 0 and 6.")
	}
	if v := m.Forks; !v.IsNull() && !v.IsUnknown() && v.ValueInt64() < 1 {
		diags.AddAttributeError(tfpath.Root("forks"), "Invalid forks", "forks must be at least 1.")
	}
	if !m.Timeouts.IsNull() && !m.Timeouts.IsUnknown() {
		var t runTimeoutsModel
		diags.Append(m.Timeouts.As(ctx, &t, objectAsOpts)...)
		for name, v := range map[string]types.String{"idle": t.Idle, "job": t.Job} {
			if v.IsNull() || v.IsUnknown() {
				continue
			}
			if d, err := time.ParseDuration(v.ValueString()); err != nil || d < 0 {
				diags.AddAttributeError(tfpath.Root("timeouts").AtName(name), "Invalid timeout",
					fmt.Sprintf("%q is not a non-negative Go duration such as \"30m\".", v.ValueString()))
			}
		}
	}
	for _, name := range []string{"extra_vars", "secret_extra_vars"} {
		v := m.ExtraVars
		if name == "secret_extra_vars" {
			v = m.SecretExtraVars
		}
		if v.IsNull() || v.IsUnknown() || v.IsUnderlyingValueUnknown() || v.IsUnderlyingValueNull() {
			continue
		}
		var keys []string
		switch u := v.UnderlyingValue().(type) {
		case types.Object:
			for k := range u.Attributes() {
				keys = append(keys, k)
			}
		case types.Map:
			for k := range u.Elements() {
				keys = append(keys, k)
			}
		default:
			diags.AddAttributeError(tfpath.Root(name), "Invalid "+name,
				name+" must be an object or a map of variables.")
		}
		var reserved []string
		for _, k := range keys {
			if strings.HasPrefix(k, runLineageVarPrefix) {
				reserved = append(reserved, k)
			}
		}
		if len(reserved) > 0 {
			slices.Sort(reserved)
			diags.AddAttributeError(tfpath.Root(name), "Reserved variable name in "+name,
				fmt.Sprintf("Variable names starting with %q are reserved for the run lineage the provider passes to every run "+
					"(run ids, depth, max_depth, budget); found: %s. Rename them, and set max_depth or budget through the action arguments.",
					runLineageVarPrefix, strings.Join(reserved, ", ")))
		}
	}
	if !m.HostSecrets.IsNull() && !m.HostSecrets.IsUnknown() {
		for host := range m.HostSecrets.Elements() {
			if !runValidHostName(host) {
				diags.AddAttributeError(tfpath.Root("host_secrets"), "Invalid host name in host_secrets",
					fmt.Sprintf("%q cannot be a host_vars directory name.", host))
			}
		}
	}
	a.validateTarget(ctx, m, diags)
}

func runValidHostName(h string) bool {
	return h != "" && h != "." && h != ".." && !strings.ContainsAny(h, "/\\\x00")
}

func fsValidPath(p string) bool {
	return p != "." && p != ".." && !strings.HasPrefix(p, "../")
}

var objectAsOpts = basetypes.ObjectAsOptions{}

func (a *playbookRunAction) validateTarget(ctx context.Context, m *playbookRunModel, diags *diag.Diagnostics) {
	if m.Target.IsNull() || m.Target.IsUnknown() {
		return
	}
	var t runTargetModel
	diags.Append(m.Target.As(ctx, &t, objectAsOpts)...)
	if diags.HasError() {
		return
	}
	set := map[string]types.Object{runTargetContainer: t.Container, runTargetLocal: t.Local, runTargetReceptor: t.Receptor}
	var chosen []string
	unknown := false
	for name, o := range set {
		if o.IsUnknown() {
			unknown = true
		}
		if !o.IsNull() && !o.IsUnknown() {
			chosen = append(chosen, name)
		}
	}
	slices.Sort(chosen)
	if !unknown && len(chosen) != 1 {
		diags.AddAttributeError(tfpath.Root("target"), "Invalid target",
			fmt.Sprintf("Set exactly one of target.container or target.local (found %d: %s).", len(chosen), strings.Join(chosen, ", ")))
		return
	}
	if !t.Local.IsNull() && !t.Local.IsUnknown() && a.deps.goos == "windows" {
		diags.AddAttributeError(tfpath.Root("target").AtName("local"), "The local target is not supported on Windows",
			"ansible-runner and ansible-core do not run on native Windows, so this controller cannot run the worker as a subprocess. "+
				"Use target.container (Docker Desktop or a WSL2 engine) instead.")
	}
	if !t.Receptor.IsNull() && !t.Receptor.IsUnknown() {
		diags.AddAttributeError(tfpath.Root("target").AtName("receptor"), "The "+receptor.NotSupportedMessage,
			"target.receptor is reserved in the schema, but this provider release cannot run receptor work. Use target.container or target.local.")
	}
	if !t.Container.IsNull() && !t.Container.IsUnknown() {
		var c runContainerModel
		diags.Append(t.Container.As(ctx, &c, objectAsOpts)...)
		if img := c.Image; !img.IsNull() && !img.IsUnknown() {
			ref := img.ValueString()
			if ref == "" {
				diags.AddAttributeError(tfpath.Root("target").AtName("container").AtName("image"), "Empty image", "image must not be empty.")
			} else if !strings.Contains(ref, "@sha256:") && !strings.HasPrefix(ref, "sha256:") {
				diags.AddAttributeWarning(tfpath.Root("target").AtName("container").AtName("image"), "Image is not pinned by digest",
					fmt.Sprintf("%q can change between runs. Pin the EE image with repo@sha256:<digest> or an image ID (sha256:...).", ref))
			}
		}
		validateRegistryAuth(ctx, c.RegistryAuth, diags)
	}
}

var registryAuthPath = tfpath.Root("target").AtName("container").AtName("registry_auth")

// validateRegistryAuth checks target.container.registry_auth: username and
// password go together and neither may be empty. Unknown values are skipped.
// It never puts the password in a message.
func validateRegistryAuth(ctx context.Context, o types.Object, diags *diag.Diagnostics) {
	if o.IsNull() || o.IsUnknown() {
		return
	}
	var r runRegistryAuthModel
	diags.Append(o.As(ctx, &r, objectAsOpts)...)
	if diags.HasError() {
		return
	}
	for name, v := range map[string]types.String{"server_address": r.ServerAddress, "username": r.Username, "password": r.Password} {
		if !v.IsNull() && !v.IsUnknown() && v.ValueString() == "" {
			diags.AddAttributeError(registryAuthPath.AtName(name), "Empty registry_auth value", name+" must not be empty when set.")
		}
	}
	switch {
	case r.Username.IsNull() && r.Password.IsNull():
		diags.AddAttributeError(registryAuthPath, "Incomplete registry_auth", "registry_auth needs username and password; server_address alone, or an empty block, carries no credentials. Remove the block to pull anonymously.")
	case r.Username.IsNull():
		diags.AddAttributeError(registryAuthPath.AtName("username"), "Missing registry username", "registry_auth.password is set, so registry_auth.username is required.")
	case r.Password.IsNull():
		diags.AddAttributeError(registryAuthPath.AtName("password"), "Missing registry password", "registry_auth.username is set, so registry_auth.password is required.")
	}
}

// runRegistryAuth converts the validated block; nil when it is unset.
func runRegistryAuth(ctx context.Context, o types.Object, diags *diag.Diagnostics) *container.RegistryAuth {
	if o.IsNull() || o.IsUnknown() {
		return nil
	}
	var r runRegistryAuthModel
	diags.Append(o.As(ctx, &r, objectAsOpts)...)
	return &container.RegistryAuth{ServerAddress: r.ServerAddress.ValueString(), Username: r.Username.ValueString(), Password: r.Password.ValueString()}
}

func (a *playbookRunAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var m playbookRunModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a.validate(ctx, &m, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	plan, diags := a.buildRun(ctx, &m)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.target.Notify = func(msg string) { runSendProgress(resp, msg) }
	a.execute(ctx, plan, resp)
}

// runPlan is everything Invoke resolved before starting the worker.
type runPlan struct {
	runID   string
	dir     string
	dd      datadir.DataDir
	target  runTargetConfig
	opts    exec.RunOpts
	scrub   *runScrubber
	secrets bool
	// registryAuth is applied to a container target after newTarget builds
	// it. It lives here, not in runTargetConfig, so it is never logged with
	// the target; child runs copy the plan and share it.
	registryAuth *container.RegistryAuth
	// lineage places the run in its run tree. Its ExtraVars() are in
	// dd.ExtraVars and its Labels() in opts.Labels. A root run has
	// RootRunID == RunID, Depth 0 and the action's max_depth and budget.
	lineage exec.Lineage
}

func (a *playbookRunAction) buildRun(ctx context.Context, m *playbookRunModel) (*runPlan, diag.Diagnostics) {
	var diags diag.Diagnostics
	p := &runPlan{}

	// Target.
	var t runTargetModel
	diags.Append(m.Target.As(ctx, &t, objectAsOpts)...)
	if diags.HasError() {
		return nil, diags
	}
	switch {
	case !t.Container.IsNull():
		var c runContainerModel
		diags.Append(t.Container.As(ctx, &c, objectAsOpts)...)
		p.target = runTargetConfig{Kind: runTargetContainer, Image: c.Image.ValueString(), EngineHost: c.EngineHost.ValueString(), Network: c.Network.ValueString()}
		p.opts.Image = p.target.Image
		p.opts.EngineHost = p.target.EngineHost
		if ra := runRegistryAuth(ctx, c.RegistryAuth, &diags); ra != nil {
			p.registryAuth = ra
		}
	case !t.Local.IsNull():
		var l runLocalModel
		diags.Append(t.Local.As(ctx, &l, objectAsOpts)...)
		p.target = runTargetConfig{Kind: runTargetLocal, RunnerPath: l.RunnerPath.ValueString()}
	case !t.Receptor.IsNull():
		p.target = runTargetConfig{Kind: runTargetReceptor}
	}

	// Content and playbook.
	content := m.Content.ValueString()
	info, err := os.Stat(content)
	if err != nil || !info.IsDir() {
		diags.AddAttributeError(tfpath.Root("content"), "Content directory not found",
			fmt.Sprintf("content %q is not a readable directory: %v", content, err))
		return nil, diags
	}
	playbook := path.Clean(strings.ReplaceAll(m.Playbook.ValueString(), `\`, "/"))
	if st, err := os.Stat(filepath.Join(content, filepath.FromSlash(playbook))); err != nil || st.IsDir() {
		diags.AddAttributeError(tfpath.Root("playbook"), "Playbook not found",
			fmt.Sprintf("%q is not a file inside content %q.", playbook, content))
		return nil, diags
	}

	// Run ID and artifacts.
	p.runID = m.RunID.ValueString() // required; validated by runIDPattern
	p.dir = runDir(m.ArtifactsDir.ValueString(), p.runID)

	// Variables.
	extra := map[string]any{}
	if !m.ExtraVars.IsNull() {
		v, err := runAttrToGo(ctx, m.ExtraVars)
		if err != nil {
			diags.AddAttributeError(tfpath.Root("extra_vars"), "Invalid extra_vars", err.Error())
			return nil, diags
		}
		if mv, ok := v.(map[string]any); ok {
			extra = mv
		}
	}
	var secretVars map[string]any
	if !m.SecretExtraVars.IsNull() {
		v, err := runAttrToGo(ctx, m.SecretExtraVars)
		if err != nil {
			// Never echo the value.
			diags.AddAttributeError(tfpath.Root("secret_extra_vars"), "Invalid secret_extra_vars", "secret_extra_vars could not be converted.")
			return nil, diags
		}
		secretVars, _ = v.(map[string]any)
		var overlap []string
		for k := range secretVars {
			if _, ok := extra[k]; ok {
				overlap = append(overlap, k)
			}
		}
		if len(overlap) > 0 {
			slices.Sort(overlap)
			diags.AddAttributeError(tfpath.Root("secret_extra_vars"), "Overlapping extra vars",
				fmt.Sprintf("These keys are set in both extra_vars and secret_extra_vars: %s. Set each variable once.", strings.Join(overlap, ", ")))
			return nil, diags
		}
	}

	// Secrets for the scrubber.
	var secrets []string
	for _, s := range []types.String{m.VaultPassword, m.BecomePassword, m.ConnectionPassword, m.SSHPrivateKey} {
		if v := s.ValueString(); v != "" {
			secrets = append(secrets, v)
		}
	}
	if p.registryAuth != nil {
		secrets = append(secrets, p.registryAuth.Password)
	}
	secrets = runSecretStrings(secretVars, secrets)
	hostSecrets := map[string]map[string]string{}
	if !m.HostSecrets.IsNull() {
		diags.Append(m.HostSecrets.ElementsAs(ctx, &hostSecrets, false)...)
		if diags.HasError() {
			return nil, diags
		}
		for _, vars := range hostSecrets {
			for _, v := range vars {
				secrets = append(secrets, v)
			}
		}
	}
	p.scrub = newRunScrubber(secrets)
	p.secrets = len(secrets) > 0

	// Data dir.
	var cmdline []string
	if m.CheckMode.ValueBool() {
		cmdline = append(cmdline, "--check")
	}
	if m.DiffMode.ValueBool() {
		cmdline = append(cmdline, "--diff")
	}
	if m.ForceHandlers.ValueBool() {
		cmdline = append(cmdline, "--force-handlers")
	}
	if m.FlushCache.ValueBool() {
		cmdline = append(cmdline, "--flush-cache")
	}
	if s := m.StartAtTask.ValueString(); s != "" {
		cmdline = append(cmdline, "--start-at-task", s)
	}
	passwords := map[string]string{}
	if s := m.BecomePassword.ValueString(); s != "" {
		cmdline = append(cmdline, "--ask-become-pass")
		passwords[runBecomePrompt] = s
	}
	if s := m.ConnectionPassword.ValueString(); s != "" {
		cmdline = append(cmdline, "--ask-pass")
		passwords[runSSHPrompt] = s
	}
	extraFiles := map[string][]byte{}
	for host, vars := range hostSecrets {
		b, _ := json.Marshal(vars)
		extraFiles[runHostVarsPath(playbook, host)] = b
	}
	if len(secretVars) > 0 {
		b, err := json.Marshal(secretVars)
		if err != nil {
			diags.AddAttributeError(tfpath.Root("secret_extra_vars"), "Invalid secret_extra_vars", "secret_extra_vars could not be encoded.")
			return nil, diags
		}
		extraFiles[runSecretVarsFile] = b
		cmdline = append(cmdline, "-e", "@"+runSecretVarsFile)
	}

	kwargs := map[string]any{}
	if s := m.Limit.ValueString(); s != "" {
		kwargs["limit"] = s
	}
	for name, l := range map[string]types.List{"tags": m.Tags, "skip_tags": m.SkipTags} {
		if l.IsNull() {
			continue
		}
		var vals []string
		diags.Append(l.ElementsAs(ctx, &vals, false)...)
		if len(vals) > 0 {
			// runner takes a comma-separated string.
			kwargs[name] = strings.Join(vals, ",")
		}
	}
	if !m.Forks.IsNull() {
		kwargs["forks"] = m.Forks.ValueInt64()
	}
	if !m.Verbosity.IsNull() && m.Verbosity.ValueInt32() > 0 {
		kwargs["verbosity"] = int64(m.Verbosity.ValueInt32())
	}

	envVars := map[string]any{exec.RunIDEnv: p.runID}
	if !m.HostKeyChecking.IsNull() {
		envVars["ANSIBLE_HOST_KEY_CHECKING"] = fmt.Sprintf("%t", m.HostKeyChecking.ValueBool())
	}

	settings := datadir.Settings{SuppressAnsiOutput: true, SuppressEnvFiles: true}
	if !m.Timeouts.IsNull() {
		var tm runTimeoutsModel
		diags.Append(m.Timeouts.As(ctx, &tm, objectAsOpts)...)
		if d := runDuration(tm.Idle); d > 0 {
			settings.IdleTimeout = int(max(d/time.Second, 1))
			p.opts.IdleTimeout = d + runTimeoutGrace
		}
		if d := runDuration(tm.Job); d > 0 {
			settings.JobTimeout = int(max(d/time.Second, 1))
			p.opts.JobTimeout = d + runTimeoutGrace
		}
	}

	// Lineage: every run the action starts is a root run. Its tfansible_*
	// extra vars win over user keys (validate already rejects that prefix).
	maxDepth, budget := int64(runDefaultMaxDepth), int64(runDefaultBudget)
	if !m.MaxDepth.IsNull() && !m.MaxDepth.IsUnknown() {
		maxDepth = m.MaxDepth.ValueInt64()
	}
	if !m.Budget.IsNull() && !m.Budget.IsUnknown() {
		budget = m.Budget.ValueInt64()
	}
	p.lineage = exec.Lineage{RunID: p.runID, RootRunID: p.runID, Depth: 0, MaxDepth: int(maxDepth), Budget: int(budget)}
	maps.Copy(extra, p.lineage.ExtraVars())

	var inventory []byte
	if s := m.Inventory.ValueString(); s != "" {
		inventory = []byte(s)
	}
	p.dd = datadir.DataDir{
		Project:   newRunOverlayFS(os.DirFS(content), extraFiles),
		Inventory: inventory,
		EnvVars:   envVars,
		ExtraVars: extra,
		Passwords: passwords,
		Cmdline:   cmdline,
		Settings:  settings,
		Ident:     p.runID,
		Playbook:  playbook,
		Kwargs:    kwargs,
	}
	if s := m.SSHPrivateKey.ValueString(); s != "" {
		key := s
		if !strings.HasSuffix(key, "\n") {
			key += "\n" // OpenSSH rejects keys without the final newline.
		}
		p.dd.SSHKey = []byte(key)
	}
	if s := m.VaultPassword.ValueString(); s != "" {
		p.dd.VaultPassword = []byte(s)
		p.dd.VaultID = m.VaultID.ValueString()
	}
	p.opts.Env = map[string]string{exec.RunIDEnv: p.runID}
	// The labels let Cancel find the worker (and anything it spawns) by
	// LabelRootRunID.
	p.opts.Labels = p.lineage.Labels()
	return p, diags
}

func runDuration(s types.String) time.Duration {
	if s.IsNull() || s.IsUnknown() {
		return 0
	}
	d, _ := time.ParseDuration(s.ValueString())
	return d
}

// execute runs the root run, then every child run its tree spawned.
//
// Spawns: tfansible.harness.spawn only records a request (the EE has no
// Docker socket). Once the root run finished, the spawn executor
// (spawn_exec.go) starts the accepted requests breadth-first, one at a time,
// on the same target, under <artifacts_dir>/<root_run_id>/<child_run_id>/,
// holding the tree's running budget. A child is reported like the root: a
// failed child is an error diagnostic naming its run_id.
func (a *playbookRunAction) execute(ctx context.Context, p *runPlan, resp *action.InvokeResponse) {
	status := a.executeRun(ctx, p, resp)
	x := &spawnExecutor{
		run:      func(ctx context.Context, c *runPlan) string { return a.executeRun(ctx, c, resp) },
		progress: func(msg string) { runSendProgress(resp, msg) },
	}
	outs, warns, err := x.execute(ctx, p, status)
	for _, w := range warns {
		resp.Diagnostics.AddWarning("Spawn bookkeeping", p.scrub.String(w))
	}
	for _, o := range outs {
		if o.Rejected {
			resp.Diagnostics.AddWarning("Spawn rejected",
				fmt.Sprintf("Run %s did not start child run %s: %s", o.ParentRunID, o.RunID, p.scrub.String(o.Message)))
		}
	}
	if err != nil && !resp.Diagnostics.HasError() {
		resp.Diagnostics.AddError("Spawned runs cancelled", fmt.Sprintf("Run tree %s: %v", p.runID, err))
	}
}

// executeRun runs one plan (the root run or a spawned child) to completion,
// reports it into resp and returns its runner status ("successful", "failed",
// ...; "error" when the run could not start or its output was not understood).
func (a *playbookRunAction) executeRun(ctx context.Context, p *runPlan, resp *action.InvokeResponse) string {
	tflog.Info(ctx, "ansible_playbook_run starting", map[string]any{
		"run_id": p.runID, "target": p.target.Kind, "image": p.opts.Image, "artifacts": p.dir,
		"playbook": p.dd.Playbook,
	})
	target, err := a.deps.newTarget(p.target)
	if err != nil {
		resp.Diagnostics.AddError("Cannot create the execution target", err.Error())
		return "error"
	}
	if ct, ok := target.(*container.Target); ok {
		ct.RegistryAuth = p.registryAuth
	}

	// A re-run with the same run_id replaces the previous artifacts.
	if err := os.RemoveAll(p.dir); err != nil {
		resp.Diagnostics.AddError("Cannot clear the artifacts directory", err.Error())
		return "error"
	}
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		resp.Diagnostics.AddError("Cannot create the artifacts directory", err.Error())
		return "error"
	}

	in, err := a.deps.encode(ctx, p.dd)
	if err != nil {
		resp.Diagnostics.AddError("Cannot build the runner transmit stream", p.scrub.String(err.Error()))
		return "error"
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	pr, pw := io.Pipe()
	type runResult struct {
		code int
		err  error
	}
	done := make(chan runResult, 1)
	runSendProgress(resp, fmt.Sprintf("run %s: starting worker (%s target)", p.runID, p.target.Kind))
	go func() {
		code, err := target.Run(runCtx, in, pw, p.opts)
		var exitErr *exec.ExitError
		if err == nil || errors.As(err, &exitErr) {
			// The worker ran to completion (it exits with the playbook rc).
			_ = pw.Close()
		} else {
			_ = pw.CloseWithError(err)
		}
		done <- runResult{code, err}
	}()

	sink := &playbookRunSink{progress: func(s string) { runSendProgress(resp, s) }, scrub: p.scrub.String}
	if err := sink.startEnvelopes(p.dir, p.lineage, p.dd.Playbook, event.TargetKind(p.target.Kind)); err != nil {
		tflog.Warn(ctx, "not writing the run's event stream", map[string]any{"error": err.Error()})
	}
	res, decErr := a.deps.decode(runCtx, pr, sink, stream.WithArtifactsDir(p.dir))
	if decErr != nil {
		cancel() // stop the worker; its output is no longer understood
	}
	// Drain whatever follows the decoded stream so the target never blocks
	// on a full pipe, then wait for it to finish (and remove its container).
	go func() { _, _ = io.Copy(io.Discard, pr) }()
	rr := <-done
	_ = pr.Close()
	a.cancelOnAbort(ctx, target, p, rr.err, resp)
	a.finishEventStream(ctx, p, res, sink, resp)

	// runner's command file (and env.list in containerized runs) hold the
	// worker's full environment; never keep them.
	for _, name := range []string{"command", "env.list"} {
		_ = os.Remove(filepath.Join(p.dir, name))
	}
	if n, err := p.scrub.dir(p.dir); err != nil {
		resp.Diagnostics.AddWarning("Could not scrub secrets from the artifacts",
			fmt.Sprintf("Scrubbing %s failed: %v. The artifacts may contain secret values a playbook printed.", p.dir, err))
	} else if n > 0 {
		tflog.Info(ctx, "masked secret values in run artifacts", map[string]any{"files": n})
	}

	return a.report(ctx, p, res, decErr, rr.code, rr.err, sink, resp)
}

// finishEventStream ends the sdk event stream with the run's terminal status
// and rc. A stream error is a warning: the run itself is unaffected.
func (a *playbookRunAction) finishEventStream(ctx context.Context, p *runPlan, res stream.Result, sink *playbookRunSink, resp *action.InvokeResponse) {
	status := res.Status
	if status == "" {
		status = sink.status
	}
	if ctx.Err() != nil && !lineage.RunStatus(status).Terminal() {
		status = "canceled"
	}
	var rc *int
	if res.RC != stream.RCUnknown {
		rc = &res.RC
	}
	if err := sink.finishEnvelopes(status, rc); err != nil {
		resp.Diagnostics.AddWarning("Could not write the run's event stream",
			fmt.Sprintf("Run %s: writing %s failed: %v. The run's result is not affected.", p.runID, filepath.Join(p.dir, runEventStreamFile), err))
	}
}

// runCancelTimeout bounds the clean-up Cancel after an aborted run.
const runCancelTimeout = 30 * time.Second

// cancelOnAbort calls target.Cancel for the run's root id when the run hit a
// target timeout or the caller's context was cancelled, so nothing labelled
// with the run (the worker, anything it spawned) outlives it. The original
// context is already done in the cancellation case, so Cancel gets a fresh,
// bounded one. A failed Cancel is a warning; report keeps the timeout or
// cancellation as the error. Normal completions (success or failure) never
// call Cancel.
func (a *playbookRunAction) cancelOnAbort(ctx context.Context, target exec.Target, p *runPlan, runErr error, resp *action.InvokeResponse) {
	var tErr *exec.TimeoutError
	if !errors.As(runErr, &tErr) && ctx.Err() == nil {
		return
	}
	root := p.opts.Labels[exec.LabelRootRunID]
	if root == "" {
		root = p.runID
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runCancelTimeout)
	defer cancel()
	err := target.Cancel(cctx, root)
	switch {
	case err == nil:
		tflog.Info(ctx, "cancelled the run's workers", map[string]any{"run_id": p.runID, "root_run_id": root})
	case errors.Is(err, exec.ErrNotImplemented):
		tflog.Debug(ctx, "target cannot cancel runs", map[string]any{"target": p.target.Kind})
	default:
		resp.Diagnostics.AddWarning("Could not cancel the aborted run",
			fmt.Sprintf("Run %s: cancelling workers labelled %s=%s on the %s target failed: %s. A worker may still be running.",
				p.runID, exec.LabelRootRunID, root, p.target.Kind, p.scrub.String(err.Error())))
	}
}

func (a *playbookRunAction) report(ctx context.Context, p *runPlan, res stream.Result, decErr error, code int, runErr error, sink *playbookRunSink, resp *action.InvokeResponse) string {
	where := fmt.Sprintf("Artifacts: %s. Read the result with data \"ansible_run\" (run_id = %q).", p.dir, p.runID)
	if p.lineage.ParentRunID != "" {
		where = fmt.Sprintf("Artifacts: %s. Read the result with data \"ansible_run\" (run_id = %q, root_run_id = %q).", p.dir, p.runID, p.lineage.RootRunID)
	}
	var exitErr *exec.ExitError
	stderr := ""
	if errors.As(runErr, &exitErr) && exitErr.Stderr != "" {
		stderr = "\n\nWorker stderr (tail):\n" + p.scrub.String(exitErr.Stderr)
	}
	var tErr *exec.TimeoutError
	switch {
	case errors.As(runErr, &tErr):
		resp.Diagnostics.AddError("Playbook run timed out", fmt.Sprintf("Run %s: %v.\n\n%s%s", p.runID, tErr, sink.failureDetail(), where))
		return "timeout"
	case ctx.Err() != nil:
		resp.Diagnostics.AddError("Playbook run cancelled", fmt.Sprintf("Run %s was cancelled: %v. %s", p.runID, ctx.Err(), where))
		return "canceled"
	case decErr != nil && hintedTargetError(runErr, exitErr, decErr, p.scrub):
		// The decoder only passed the target's error on (the pipe was closed with it), and that
		// error carries a hint after a blank line. Show it once, paragraphs apart, with the
		// artifacts line after the last command.
		head, hint, _ := strings.Cut(p.scrub.String(runErr.Error()), "\n\n")
		resp.Diagnostics.AddError("Cannot read the worker output stream",
			fmt.Sprintf("Run %s (worker exit code %d): %s.\n\n%s\n\n%s", p.runID, code, head, hint, where))
		return "error"
	case decErr != nil:
		cause := ""
		if runErr != nil && exitErr == nil && !errors.Is(runErr, context.Canceled) {
			cause = "\n\nTarget error: " + p.scrub.String(runErr.Error())
		}
		resp.Diagnostics.AddError("Cannot read the worker output stream",
			fmt.Sprintf("Run %s (worker exit code %d): %s.%s%s\n\n%s", p.runID, code, p.scrub.String(decErr.Error()), cause, stderr, where))
		return "error"
	case runErr != nil && exitErr == nil:
		msg := p.scrub.String(runErr.Error())
		// A target error can carry a hint after a blank line (the container target's loopback
		// registry hint, with indented command lines). Keep the paragraphs apart and put the
		// artifacts line after them, so a command never ends in ". Artifacts: ...".
		if head, hint, ok := strings.Cut(msg, "\n\n"); ok {
			resp.Diagnostics.AddError("Playbook run failed to execute", fmt.Sprintf("Run %s on the %s target: %s.\n\n%s\n\n%s", p.runID, p.target.Kind, head, hint, where))
			return "error"
		}
		resp.Diagnostics.AddError("Playbook run failed to execute", fmt.Sprintf("Run %s on the %s target: %s. %s", p.runID, p.target.Kind, msg, where))
		return "error"
	}

	status := res.Status
	if status == "" {
		status = sink.status
	}
	dir := p.dir
	if res.ArtifactsDir != "" {
		dir = res.ArtifactsDir
	}
	l, x, lerr := lineage.ReadExtra(dir)
	if lerr == nil {
		if status == "" {
			status = l.Status
		}
		a.lineageWarning(ctx, p, x, resp)
	}

	summary := runSummary(l, lerr == nil)
	switch status {
	case "successful":
		runSendProgress(resp, fmt.Sprintf("run %s successful%s", p.runID, summary))
	case "failed":
		resp.Diagnostics.AddError("Playbook run failed",
			fmt.Sprintf("Run %s finished with status failed (rc %d)%s.\n\n%s%s", p.runID, res.RC, summary, sink.failureDetail(), where))
	case "timeout":
		resp.Diagnostics.AddError("Playbook run timed out",
			fmt.Sprintf("Run %s hit runner's idle or job timeout.\n\n%s%s", p.runID, sink.failureDetail(), where))
	case "canceled":
		resp.Diagnostics.AddError("Playbook run cancelled", fmt.Sprintf("Run %s was cancelled. %s", p.runID, where))
	case "error":
		expl := sink.explanation
		if expl == "" {
			expl = "no explanation"
		}
		resp.Diagnostics.AddError("Runner reported an error",
			fmt.Sprintf("Run %s: %s.%s\n\n%s", p.runID, p.scrub.String(expl), stderr, where))
	default:
		resp.Diagnostics.AddError("Playbook run ended without a final status",
			fmt.Sprintf("Run %s: the worker stream ended without a terminal status (got %q, worker exit code %d).%s\n\n%s", p.runID, status, code, stderr, where))
	}
	return status
}

func runSummary(l lineage.Record, ok bool) string {
	if !ok || len(l.Stats) == 0 {
		return ""
	}
	return fmt.Sprintf(": %d host(s), changed: [%s], failed: [%s]", len(l.Stats), strings.Join(l.ChangedHosts, ", "), strings.Join(l.FailedHosts, ", "))
}

func (a *playbookRunAction) lineageWarning(ctx context.Context, p *runPlan, x lineage.Extra, resp *action.InvokeResponse) {
	if x.Source == lineage.SourcePlugin {
		return
	}
	detail := "The worker did not write lineage.json, so the lineage plugin is not installed where the worker ran. " +
		"The run itself is unaffected; data \"ansible_run\" rebuilds status, rc and per-host stats from the artifacts, " +
		"but the run_id and start time come from the artifacts directory instead."
	switch p.target.Kind {
	case runTargetLocal:
		installed, err := a.deps.localPlugin(ctx, p.target.RunnerPath)
		if err == nil && !installed {
			detail += " Install it into ansible-runner's Python environment: pip install the plugin package " +
				"(the provider's lineage plugin, entry point ansible_runner.plugins/terraform_lineage)."
		}
	case runTargetContainer:
		detail += " Build the EE with ansible_execution_environment include_lineage_plugin = true."
	}
	resp.Diagnostics.AddWarning("Run lineage unavailable", detail)
}

// hintedTargetError reports whether runErr is a target error (not the worker's exit) whose text
// has a hint after a blank line and which the decode error decErr merely carries.
func hintedTargetError(runErr error, exitErr *exec.ExitError, decErr error, scrub *runScrubber) bool {
	if runErr == nil || exitErr != nil || errors.Is(runErr, context.Canceled) {
		return false
	}
	runText := scrub.String(runErr.Error())
	return strings.Contains(runText, "\n\n") && strings.Contains(scrub.String(decErr.Error()), runText)
}
