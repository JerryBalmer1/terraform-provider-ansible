package exec

import (
	"errors"
	"fmt"
	"time"
)

// Default worker argv, as AWX runs it for container groups.
var DefaultWorkerArgs = []string{"ansible-runner", "worker", "--private-data-dir=/runner"}

// RunIDEnv is the worker environment variable that carries the provider's
// run_id to the lineage plugin. It is not a secret.
const RunIDEnv = "ANSIBLE_TF_RUN_ID"

// ErrUnsupported is returned by a target that cannot run on this platform
// (the local target on native Windows).
var ErrUnsupported = errors.New("exec: target not supported on this platform")

// Timeout kinds reported by TimeoutError.
const (
	TimeoutIdle = "idle"
	TimeoutJob  = "job"
)

// TimeoutError reports that a target killed the worker because a timeout
// expired. errors.Is(err, ErrTimeout) matches it.
type TimeoutError struct {
	// Kind is TimeoutIdle (no worker output for After) or TimeoutJob (the
	// whole run took longer than After).
	Kind  string
	After time.Duration
}

// ErrTimeout matches every *TimeoutError through errors.Is.
var ErrTimeout = errors.New("exec: timeout")

func (e *TimeoutError) Error() string {
	if e.Kind == TimeoutIdle {
		return fmt.Sprintf("worker produced no output for %s (idle timeout); it was killed", e.After)
	}
	return fmt.Sprintf("worker ran longer than %s (job timeout); it was killed", e.After)
}

func (e *TimeoutError) Is(target error) bool { return target == ErrTimeout }

// ExitError reports a worker that exited non-zero. `ansible-runner worker`
// exits 0 even when the playbook fails (the failure is in the stream), so a
// non-zero exit means the worker itself broke. Stderr is the bounded tail of
// the worker's stderr; it can contain a Python traceback but never the
// transmit stream.
type ExitError struct {
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	if e.Stderr == "" {
		return fmt.Sprintf("worker exited with code %d", e.Code)
	}
	return fmt.Sprintf("worker exited with code %d: %s", e.Code, e.Stderr)
}
