// Package local runs `ansible-runner worker` as a host subprocess on a POSIX
// controller. On native Windows ansible-runner cannot run (it imports fcntl,
// pwd and termios), so Run returns exec.ErrUnsupported there.
//
// The lineage plugin lives in the provider's EE image. A host Python only has
// it if the user installed it, so LineagePluginInstalled lets the caller warn
// (never fail) when it is missing.
package local

import (
	"context"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

// PluginEntryPoint is the lineage plugin's entry-point name in the
// ansible_runner.plugins group (see internal/lineage/plugin/pyproject.toml).
const PluginEntryPoint = "terraform_lineage"

// Target is the local execution target.
type Target struct {
	// RunnerPath is the ansible-runner executable (empty = "ansible-runner"
	// from PATH).
	RunnerPath string
}

var _ exec.Target = (*Target)(nil)

// Supported reports whether the local target can run on this OS.
func Supported() bool { return supported }

//nolint:unused // used by local_posix.go (!windows); lint also runs on Windows
func (t *Target) runner() string {
	if t.RunnerPath != "" {
		return t.RunnerPath
	}
	return "ansible-runner"
}

// Cancel is not supported for the local target in build pass 2: local runs
// are a single host subprocess that the action's context already stops.
func (t *Target) Cancel(context.Context, string) error { return exec.ErrNotImplemented }
