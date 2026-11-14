//go:build windows

package local

import (
	"context"
	"fmt"
	"io"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

const supported = false

// Run always fails on Windows: ansible-runner does not run natively there.
func (t *Target) Run(context.Context, io.Reader, io.Writer, exec.RunOpts) (int, error) {
	return -1, fmt.Errorf("local target on Windows: %w (ansible-runner is POSIX-only; use the container target)", exec.ErrUnsupported)
}

// LineagePluginInstalled always fails on Windows.
func (t *Target) LineagePluginInstalled(context.Context) (bool, error) {
	return false, exec.ErrUnsupported
}

// The local target never starts a worker on Windows, so nothing is ever
// registered for Cancel and these are never called.
func terminateGroup(int) error { return exec.ErrUnsupported }

func killGroup(int) error { return exec.ErrUnsupported }
