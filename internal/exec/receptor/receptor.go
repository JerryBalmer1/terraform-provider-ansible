package receptor

import (
	"context"
	"fmt"
	"io"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

// The receptor target is not supported yet. Every entry point returns
// ErrNotSupported, so a receptor config can never reach a run by accident:
// ansible_playbook_run rejects target.receptor at validation time, and
// NewTarget refuses to build a Target if a caller gets past that.

// NotSupportedMessage is the user-facing text of ErrNotSupported. The
// provider uses it in its validation diagnostics so both say the same thing.
const NotSupportedMessage = "receptor target is not supported yet"

// ErrNotSupported is returned by every function in this package.
// errors.Is(err, exec.ErrNotImplemented) also matches it.
var ErrNotSupported = fmt.Errorf("%s: %w", NotSupportedMessage, exec.ErrNotImplemented)

// NewClient always fails with ErrNotSupported.
func NewClient(context.Context, Config) (Client, error) { return nil, ErrNotSupported }

// NewTarget always fails with ErrNotSupported.
func NewTarget(Config) (exec.Target, error) { return nil, ErrNotSupported }

// Target is the receptor execution target. NewTarget never returns one; a
// zero Target built by hand fails every call with ErrNotSupported.
type Target struct {
	Config Config
}

var _ exec.Target = (*Target)(nil)

// Run always fails with ErrNotSupported.
func (t *Target) Run(context.Context, io.Reader, io.Writer, exec.RunOpts) (int, error) {
	return -1, ErrNotSupported
}

// Cancel always fails with ErrNotSupported.
func (t *Target) Cancel(context.Context, string) error { return ErrNotSupported }
