// Package exec runs `ansible-runner worker` on an execution target, feeding it
// a transmit stream on stdin and copying its output stream to stdout.
//
// CONTRACT FILE (owned by Lane A). Lane E implements container and local in
// sub-packages; receptor is a stub returning ErrNotImplemented.
package exec

import (
	"context"
	"errors"
	"io"
	"time"
)

// ErrNotImplemented is returned by targets not built yet (receptor).
var ErrNotImplemented = errors.New("exec: target not implemented")

// RunOpts configures one worker run.
type RunOpts struct {
	// Image is the EE image reference (digest-pinned) for container targets.
	Image string
	// EngineHost is the Docker Engine endpoint (empty = DOCKER_HOST / default).
	EngineHost string
	// Args overrides the worker argv (default: ansible-runner worker --private-data-dir=/runner).
	Args []string
	// Env is non-secret environment for the worker process.
	Env map[string]string
	// IdleTimeout aborts if no output arrives for this long (0 = none).
	IdleTimeout time.Duration
	// JobTimeout aborts the whole run after this long (0 = none).
	JobTimeout time.Duration
}

// Target runs one worker and returns the worker's exit code.
type Target interface {
	Run(ctx context.Context, stdin io.Reader, stdout io.Writer, opts RunOpts) (int, error)
}
