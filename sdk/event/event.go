// Package event defines the versioned event envelope that every producer in
// the run tree (orchestrator, provider, runner plugin) emits, and the typed
// payload for each event kind.
//
// One event describes one node of the run tree at a point in time. A node
// usually emits a "running" event when it starts and a terminal event (ok,
// failed, ...) when it ends; consumers fold them by NodeID (see sdk/lineage).
package event

import (
	"encoding/json"
	"time"
)

// SchemaVersion is the envelope version this package writes. Readers accept
// exactly the versions this package knows, 1.0.0 and 1.1.0 (see
// Envelope.Validate); 1.1.0 added the optional spawn message and allows spawn
// budget 0 on a rejected (failed) spawn.
const SchemaVersion = "1.1.0"

// Kind is the level of the run tree an event describes.
type Kind string

// Event kinds, from the top of the tree down. A spawn sits under the task (or
// run) that spawned a child run, and the child run sits under the spawn.
const (
	KindPlan  Kind = "plan"
	KindStage Kind = "stage"
	KindRun   Kind = "run"
	KindPlay  Kind = "play"
	KindTask  Kind = "task"
	KindSpawn Kind = "spawn"
)

// Kinds lists every kind in tree order.
func Kinds() []Kind {
	return []Kind{KindPlan, KindStage, KindRun, KindPlay, KindTask, KindSpawn}
}

// Enum lists the allowed values (used by the schema generator).
func (Kind) Enum() []string { return kindStrings(Kinds()) }

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool { return contains(Kinds(), k) }

// Status is a node's state.
type Status string

// Statuses. pending and running are open; the rest are terminal.
const (
	StatusPending   Status = "pending"
	StatusRunning   Status = "running"
	StatusOK        Status = "ok"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
	StatusTimeout   Status = "timeout"
	StatusSkipped   Status = "skipped"
)

// Statuses lists every status.
func Statuses() []Status {
	return []Status{StatusPending, StatusRunning, StatusOK, StatusFailed, StatusCancelled, StatusTimeout, StatusSkipped}
}

// Enum lists the allowed values (used by the schema generator).
func (Status) Enum() []string {
	out := make([]string, 0, 7)
	for _, s := range Statuses() {
		out = append(out, string(s))
	}
	return out
}

// Valid reports whether s is a known status.
func (s Status) Valid() bool { return contains(Statuses(), s) }

// Terminal reports whether s ends a node.
func (s Status) Terminal() bool { return s != StatusPending && s != StatusRunning }

// TargetKind is where a run executes.
type TargetKind string

// Execution targets.
const (
	TargetContainer TargetKind = "container"
	TargetLocal     TargetKind = "local"
	TargetReceptor  TargetKind = "receptor"
)

// TargetKinds lists every target kind.
func TargetKinds() []TargetKind {
	return []TargetKind{TargetContainer, TargetLocal, TargetReceptor}
}

// Enum lists the allowed values (used by the schema generator).
func (TargetKind) Enum() []string {
	out := make([]string, 0, 3)
	for _, t := range TargetKinds() {
		out = append(out, string(t))
	}
	return out
}

// Valid reports whether t is a known target kind.
func (t TargetKind) Valid() bool { return contains(TargetKinds(), t) }

// Envelope is one event. Payload holds the kind-specific body; decode it with
// DecodePayload or the typed helpers (Plan, Stage, Run, Play, Task, Spawn).
type Envelope struct {
	SchemaVersion string `json:"schema_version" jsonschema:"pattern=^1\\.[0-9]+\\.[0-9]+$"`
	// ID identifies this event (not the node).
	ID string `json:"id" jsonschema:"minLength=1"`
	// Seq orders events across all streams of one plan.
	Seq  int64 `json:"seq" jsonschema:"minimum=0"`
	Kind Kind  `json:"kind"`
	// NodeID identifies the node this event is about: the plan or stage id,
	// the run_id, or the play/task uuid. For a spawn it is the spawn's own id.
	NodeID string `json:"node_id" jsonschema:"minLength=1"`
	// ParentID is the NodeID of the parent node; empty only for a plan, or
	// for a root run with no plan above it (a provider run on its own).
	ParentID string `json:"parent_id,omitempty"`
	PlanID   string `json:"plan_id,omitempty"`
	// Run lineage, as in the tfansible.* labels: RunID is the run the node
	// belongs to (for a spawn, the spawning run).
	RunID       string     `json:"run_id,omitempty"`
	ParentRunID string     `json:"parent_run_id,omitempty"`
	RootRunID   string     `json:"root_run_id,omitempty"`
	Timestamp   time.Time  `json:"timestamp"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	Status      Status     `json:"status"`
	// Payload is the kind's payload object (see Payload implementations).
	Payload json.RawMessage `json:"payload"`
}

func contains[T comparable](list []T, v T) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func kindStrings(ks []Kind) []string {
	out := make([]string, 0, len(ks))
	for _, k := range ks {
		out = append(out, string(k))
	}
	return out
}
