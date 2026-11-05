// Package receptor will submit `ansible-runner worker` work units to a
// receptor mesh through its control service. Build pass 1 ships only the
// type so the action schema and wiring are in place; Run returns
// exec.ErrNotImplemented.
package receptor

import (
	"context"
	"io"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

// Target is the receptor execution target.
type Target struct {
	// Endpoint is the receptor control service address (unix socket path or
	// tcp://host:port).
	Endpoint string
	// Node is the receptor node that runs the work (empty = any).
	Node string
	// WorkType is the receptor work type that runs `ansible-runner worker`.
	WorkType string
	// TLS client settings (file paths).
	CACertFile, ClientCertFile, ClientKeyFile, ServerName string
	// Sign asks receptor to sign the work unit; SigningKey is the PEM key.
	Sign       bool
	SigningKey []byte
}

var _ exec.Target = (*Target)(nil)

// Run is not implemented yet.
func (t *Target) Run(context.Context, io.Reader, io.Writer, exec.RunOpts) (int, error) {
	return -1, exec.ErrNotImplemented
}
