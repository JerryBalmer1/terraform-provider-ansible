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
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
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
// RootRunID == RunID, Depth 0. The spawn rules are enforced twice: by the
// tfansible.harness.spawn module in the EE when the spawn task runs, and by
// the provider's spawn executor (internal/provider/spawn_exec.go) again
// before it starts the child. A child gets Depth+1 and is refused when
// MaxDepth > 0 and Depth+1 > MaxDepth (0 means no limit). Budget is a running
// total per root run tree, not per parent: each started child uses one unit
// of the root's budget, shared by all descendants, and a spawn is refused when
// none is left. A child's Budget is what the tree has left after its own start.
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

// LineageFromLabels is the inverse of Lineage.Labels. MaxDepth and Budget are
// not labels and stay 0. A missing run_id, or a depth that is not a
// non-negative integer, is an error; a missing root_run_id defaults to run_id
// (a root run).
func LineageFromLabels(labels map[string]string) (Lineage, error) {
	l := Lineage{
		RunID:       labels[LabelRunID],
		ParentRunID: labels[LabelParentRunID],
		RootRunID:   labels[LabelRootRunID],
	}
	if l.RunID == "" {
		return Lineage{}, fmt.Errorf("exec: label %s is missing", LabelRunID)
	}
	if l.RootRunID == "" {
		l.RootRunID = l.RunID
	}
	if s, ok := labels[LabelDepth]; ok && s != "" {
		d, err := strconv.Atoi(s)
		if err != nil || d < 0 {
			return Lineage{}, fmt.Errorf("exec: label %s=%q is not a non-negative integer", LabelDepth, s)
		}
		l.Depth = d
	}
	return l, nil
}

// Stamp copies l's run lineage onto an sdk event envelope: RunID, ParentRunID
// and RootRunID map 1:1 onto the envelope fields of the same name.
func (l Lineage) Stamp(e *event.Envelope) {
	e.RunID = l.RunID
	e.ParentRunID = l.ParentRunID
	e.RootRunID = l.RootRunID
}

// RunPayload returns the sdk run payload for l: Depth, MaxDepth and Budget map
// 1:1 onto the payload fields of the same name.
func (l Lineage) RunPayload(playbook string, target event.TargetKind) event.RunPayload {
	return event.RunPayload{Playbook: playbook, Target: target, Depth: l.Depth, MaxDepth: l.MaxDepth, Budget: l.Budget}
}
