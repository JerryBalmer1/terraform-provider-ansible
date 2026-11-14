// Package exec runs `ansible-runner worker` on an execution target, feeding it
// a transmit stream on stdin and copying its output stream to stdout.
//
// CONTRACT FILE (owned by Lane A). Implementations: container (Docker Engine
// API, run-only), local (POSIX subprocess), receptor (control service).
//
// Build pass 2 added Cancel, RunOpts.Labels and the lineage vocabulary
// (Lineage, Label*, ExtraVar*) shared by the action, the container and
// receptor targets, the lineage plugin and the tfansible.harness collection.
package exec

import (
	"context"
	"errors"
	"io"
	"strconv"
	"time"
)

// ErrNotImplemented is returned by targets or operations not built yet.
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
	// Labels are attached to whatever the target creates for this run: the
	// worker container's labels, or the receptor work unit's params. The
	// action always sets Lineage.Labels(); Cancel finds runs by
	// LabelRootRunID.
	Labels map[string]string
}

// Target runs one worker and returns the worker's exit code.
type Target interface {
	Run(ctx context.Context, stdin io.Reader, stdout io.Writer, opts RunOpts) (int, error)
	// Cancel stops every run this target started (or can see) whose
	// LabelRootRunID equals rootRunID: kill-by-label for containers, cancel
	// plus release of matching work units for receptor. It is idempotent and
	// returns nil when nothing matches. Targets that cannot cancel return
	// ErrNotImplemented.
	Cancel(ctx context.Context, rootRunID string) error
}

// Labels on every worker container (and params on every receptor work unit).
const (
	LabelRunID       = "tfansible.run_id"
	LabelParentRunID = "tfansible.parent_run_id"
	LabelRootRunID   = "tfansible.root_run_id"
	LabelDepth       = "tfansible.depth"
)

// Extra variables that carry lineage into a run. The lineage plugin and the
// tfansible.harness modules read these (never environment variables, which
// runner leaks into the starting status and artifacts/<ident>/command).
const (
	ExtraVarRunID       = "tfansible_run_id"
	ExtraVarParentRunID = "tfansible_parent_run_id"
	ExtraVarRootRunID   = "tfansible_root_run_id"
	ExtraVarDepth       = "tfansible_depth"
	ExtraVarMaxDepth    = "tfansible_max_depth"
	ExtraVarBudget      = "tfansible_budget"
)

// Lineage places a run in its run tree. A root run has ParentRunID == "" and
// RootRunID == RunID, Depth 0. Rules enforced in the EE by
// tfansible.harness.spawn, never by Terraform: a child gets Depth+1 and is
// refused when Depth+1 > MaxDepth; its budget is carved out of the parent's
// and a spawn with Budget == 0 is refused.
type Lineage struct {
	RunID       string
	ParentRunID string
	RootRunID   string
	Depth       int
	MaxDepth    int
	Budget      int
}

// Labels returns the four tfansible.* labels for l.
func (l Lineage) Labels() map[string]string {
	return map[string]string{
		LabelRunID:       l.RunID,
		LabelParentRunID: l.ParentRunID,
		LabelRootRunID:   l.RootRunID,
		LabelDepth:       strconv.Itoa(l.Depth),
	}
}

// ExtraVars returns the tfansible_* extra variables for l.
func (l Lineage) ExtraVars() map[string]any {
	return map[string]any{
		ExtraVarRunID:       l.RunID,
		ExtraVarParentRunID: l.ParentRunID,
		ExtraVarRootRunID:   l.RootRunID,
		ExtraVarDepth:       l.Depth,
		ExtraVarMaxDepth:    l.MaxDepth,
		ExtraVarBudget:      l.Budget,
	}
}
