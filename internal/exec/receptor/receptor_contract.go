// Package receptor runs `ansible-runner worker` as receptor work units through
// a receptor control service (the receptorctl protocol over a unix socket or
// TCP/TLS). Receptor 1.6.x.
//
// CONTRACT FILE (owned by Lane A, build pass 2). Lane B implements Client and
// Target in other files of this package.
package receptor

import (
	"context"
	"io"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

// SubmitOpts configures one work submission.
type SubmitOpts struct {
	// Params are work-unit params. The receptor target puts the
	// exec.Label* lineage keys here so Cancel can find a root's units.
	Params map[string]string
	// TTL is the time-to-live for a unit that has not started (0 = none).
	TTL time.Duration
	// Signed asks the control service to sign the work (work_signing).
	Signed bool
}

// Status is a work unit's status as the control service reports it.
type Status struct {
	State      int    // receptor numeric state
	StateName  string // Pending, Running, Succeeded, Failed, Canceled
	Detail     string
	StdoutSize int64
	WorkType   string
	ExtraData  map[string]any
}

// Unit is one entry of `work list`.
type Unit struct {
	ID       string
	Node     string
	WorkType string
	Status   Status
	Params   map[string]string
}

// Client talks to one receptor control service.
type Client interface {
	Submit(ctx context.Context, node, workType string, stdin io.Reader, opts SubmitOpts) (unitID string, err error)
	Results(ctx context.Context, unitID string) (io.ReadCloser, error)
	Status(ctx context.Context, unitID string) (Status, error)
	Cancel(ctx context.Context, unitID string) error
	Release(ctx context.Context, unitID string) error
	List(ctx context.Context) ([]Unit, error)
}

// Config is what ansible_playbook_run's target.receptor block carries. Lane C
// builds a Target from it with NewTarget.
type Config struct {
	// Endpoint is unix:///path/to/receptor.sock or tcp://host:port (tls via
	// the TLS fields).
	Endpoint string
	// Node runs the work (empty = the control node itself).
	Node string
	// WorkType is the receptor work type (default "ansible-runner").
	WorkType string
	// TLS client settings: file paths only, never PEM content.
	CACertFile, ClientCertFile, ClientKeyFile, ServerName string
	// Sign the work with the control node's work_signing key.
	Sign bool
}

// Signatures every implementation must keep.
type (
	NewClientFunc func(ctx context.Context, cfg Config) (Client, error)
	NewTargetFunc func(cfg Config) (exec.Target, error)
)

var (
	_ NewClientFunc = NewClient
	_ NewTargetFunc = NewTarget
)
