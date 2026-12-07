package provider

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"path/filepath"
	"regexp"
	"runtime"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec/container"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec/local"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec/receptor"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/stream"
)

// Lane E shared helpers for ansible_playbook_run, ansible_run and
// ansible_controller_runtime. Names are prefixed run* to stay clear of other
// lanes' files in this package.

// runDefaultArtifactsDir is where runs keep artifacts when artifacts_dir is
// not set: relative to Terraform's working directory (the root module), so
// it sits next to the .terraform directory and is per-workspace on disk.
const runDefaultArtifactsDir = ".terraform/ansible/runs"

// runIDPattern keeps run_id safe as a single path element and as a runner
// ident.
var runIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// runTargetKind names the execution targets.
const (
	runTargetContainer = "container"
	runTargetLocal     = "local"
	// runTargetReceptor is in the schema but not supported yet: validation
	// rejects it with receptor.NotSupportedMessage and receptor.NewTarget
	// always fails.
	runTargetReceptor = "receptor"
)

// runDeps are the seams the run types use. Tests swap runDependencies.
type runDeps struct {
	encode stream.EncodeFunc
	decode stream.DecodeFunc
	// newTarget builds the exec.Target for a resolved target config.
	newTarget func(t runTargetConfig) (exec.Target, error)
	// probeEngine pings a Docker Engine (ansible_controller_runtime).
	probeEngine func(ctx context.Context, host string) (container.EngineInfo, error)
	// localPlugin reports whether the local ansible-runner has the lineage
	// plugin.
	localPlugin func(ctx context.Context, runnerPath string) (bool, error)
	// inspectImage asks a Docker Engine whether it has an image and can reach
	// its registry (ansible_controller_runtime).
	inspectImage func(ctx context.Context, host, ref string) (container.ImageStatus, error)
	goos         string
}

var runDependencies = runDeps{
	encode:       stream.Encode,
	decode:       stream.Decode,
	newTarget:    runNewTarget,
	probeEngine:  container.Probe,
	inspectImage: container.InspectImage,
	localPlugin: func(ctx context.Context, runnerPath string) (bool, error) {
		return (&local.Target{RunnerPath: runnerPath}).LineagePluginInstalled(ctx)
	},
	goos: runtime.GOOS,
}

// runTargetConfig is the resolved `target` block of the action.
type runTargetConfig struct {
	Kind string
	// container
	Image, EngineHost, Network string
	// local
	RunnerPath string
	// receptor
	Endpoint, Node, WorkType                              string
	CACertFile, ClientCertFile, ClientKeyFile, ServerName string
	Sign                                                  bool
	SigningKey                                            []byte
	// Notify receives notes from the target (image pulls).
	Notify func(string)
}

func runNewTarget(t runTargetConfig) (exec.Target, error) {
	switch t.Kind {
	case runTargetContainer:
		return &container.Target{Network: t.Network, Notify: t.Notify}, nil
	case runTargetLocal:
		return &local.Target{RunnerPath: t.RunnerPath}, nil
	case runTargetReceptor:
		return receptor.NewTarget(receptor.Config{
			Endpoint: t.Endpoint, Node: t.Node, WorkType: t.WorkType,
			CACertFile: t.CACertFile, ClientCertFile: t.ClientCertFile, ClientKeyFile: t.ClientKeyFile, ServerName: t.ServerName,
			Sign: t.Sign,
		})
	}
	return nil, fmt.Errorf("unknown target %q", t.Kind)
}

// runDir returns <artifactsDir or default>/<runID>.
func runDir(artifactsDir, runID string) string {
	if artifactsDir == "" {
		artifactsDir = filepath.FromSlash(runDefaultArtifactsDir)
	}
	return filepath.Join(artifactsDir, runID)
}

// runSendProgress reports one progress line. The framework always sets
// SendProgress during Invoke; the nil check keeps direct calls in tests safe.
func runSendProgress(resp *action.InvokeResponse, msg string) {
	if resp.SendProgress != nil {
		resp.SendProgress(action.InvokeProgressEvent{Message: msg})
	}
}

// runAttrToGo converts a (dynamic) Terraform value to plain Go values for
// YAML/JSON: objects and maps become map[string]any, lists, sets and tuples
// []any, numbers int64 when integral else float64.
func runAttrToGo(ctx context.Context, v attr.Value) (any, error) {
	if v == nil || v.IsNull() {
		return nil, nil
	}
	if v.IsUnknown() {
		return nil, errors.New("value is unknown")
	}
	switch tv := v.(type) {
	case basetypes.DynamicValue:
		return runAttrToGo(ctx, tv.UnderlyingValue())
	case basetypes.StringValue:
		return tv.ValueString(), nil
	case basetypes.BoolValue:
		return tv.ValueBool(), nil
	case basetypes.Int64Value:
		return tv.ValueInt64(), nil
	case basetypes.Int32Value:
		return int64(tv.ValueInt32()), nil
	case basetypes.Float64Value:
		return tv.ValueFloat64(), nil
	case basetypes.Float32Value:
		return float64(tv.ValueFloat32()), nil
	case basetypes.NumberValue:
		return runNumber(tv.ValueBigFloat()), nil
	case basetypes.ObjectValue:
		return runMapToGo(ctx, tv.Attributes())
	case basetypes.MapValue:
		return runMapToGo(ctx, tv.Elements())
	case basetypes.ListValue:
		return runListToGo(ctx, tv.Elements())
	case basetypes.SetValue:
		return runListToGo(ctx, tv.Elements())
	case basetypes.TupleValue:
		return runListToGo(ctx, tv.Elements())
	}
	return nil, fmt.Errorf("unsupported value type %T", v)
}

func runNumber(f *big.Float) any {
	if f == nil {
		return nil
	}
	if f.IsInt() {
		if i, acc := f.Int64(); acc == big.Exact {
			return i
		}
	}
	x, _ := f.Float64()
	return x
}

func runMapToGo(ctx context.Context, in map[string]attr.Value) (map[string]any, error) {
	out := make(map[string]any, len(in))
	for k, e := range in {
		g, err := runAttrToGo(ctx, e)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		out[k] = g
	}
	return out, nil
}

func runListToGo(ctx context.Context, in []attr.Value) ([]any, error) {
	out := make([]any, 0, len(in))
	for i, e := range in {
		g, err := runAttrToGo(ctx, e)
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", i, err)
		}
		out = append(out, g)
	}
	return out, nil
}
