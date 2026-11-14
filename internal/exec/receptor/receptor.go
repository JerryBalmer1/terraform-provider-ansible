package receptor

import (
	"context"
	"io"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

// STUB (build pass 2 contract roll-out). Lane B replaces this file.

// NewClient STUB.
func NewClient(context.Context, Config) (Client, error) { return nil, exec.ErrNotImplemented }

// NewTarget STUB.
func NewTarget(cfg Config) (exec.Target, error) { return &Target{Config: cfg}, nil }

// Target is the receptor execution target.
type Target struct {
	Config Config
}

var _ exec.Target = (*Target)(nil)

// Run STUB.
func (t *Target) Run(context.Context, io.Reader, io.Writer, exec.RunOpts) (int, error) {
	return -1, exec.ErrNotImplemented
}

// Cancel STUB.
func (t *Target) Cancel(context.Context, string) error { return exec.ErrNotImplemented }
