package event

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Payload is implemented by every kind's payload type.
type Payload interface {
	Kind() Kind
}

// PlanPayload describes a plan.
type PlanPayload struct {
	Name string `json:"name" jsonschema:"minLength=1"`
	// Stages lists the stage ids in execution order.
	Stages []string `json:"stages"`
}

// StagePayload describes one stage of a plan.
type StagePayload struct {
	Name  string `json:"name" jsonschema:"minLength=1"`
	Index int    `json:"index" jsonschema:"minimum=0"`
	// Runs lists the run ids of the stage in plan order.
	Runs []string `json:"runs"`
}

// HostStats is one host's play recap (ansible's playbook_on_stats).
type HostStats struct {
	OK          int `json:"ok" jsonschema:"minimum=0"`
	Changed     int `json:"changed" jsonschema:"minimum=0"`
	Failed      int `json:"failed" jsonschema:"minimum=0"`
	Skipped     int `json:"skipped" jsonschema:"minimum=0"`
	Unreachable int `json:"unreachable" jsonschema:"minimum=0"`
	Rescued     int `json:"rescued" jsonschema:"minimum=0"`
	Ignored     int `json:"ignored" jsonschema:"minimum=0"`
}

// RunPayload describes one ansible-runner run.
type RunPayload struct {
	Playbook string     `json:"playbook" jsonschema:"minLength=1"`
	Target   TargetKind `json:"target"`
	// Ident is ansible-runner's ident (the artifacts/<ident> directory).
	Ident    string `json:"ident,omitempty"`
	Depth    int    `json:"depth" jsonschema:"minimum=0"`
	MaxDepth int    `json:"max_depth,omitempty" jsonschema:"minimum=0"`
	Budget   int    `json:"budget,omitempty" jsonschema:"minimum=0"`
	// RC is the runner's return code, set on the terminal event.
	RC           *int                 `json:"rc,omitempty"`
	Stats        map[string]HostStats `json:"stats,omitempty"`
	ChangedHosts []string             `json:"changed_hosts,omitempty"`
	FailedHosts  []string             `json:"failed_hosts,omitempty"`
}

// PlayPayload describes a play (playbook_on_play_start).
type PlayPayload struct {
	Name     string `json:"name" jsonschema:"minLength=1"`
	Pattern  string `json:"pattern" jsonschema:"minLength=1"`
	Playbook string `json:"playbook,omitempty"`
}

// HostResult is one host's outcome for a task.
type HostResult struct {
	Host    string `json:"host" jsonschema:"minLength=1"`
	Status  Status `json:"status"`
	Changed bool   `json:"changed,omitempty"`
	Msg     string `json:"msg,omitempty"`
}

// TaskPayload describes a task (playbook_on_task_start plus its results).
type TaskPayload struct {
	Name   string       `json:"name" jsonschema:"minLength=1"`
	Action string       `json:"action" jsonschema:"minLength=1"`
	Role   string       `json:"role,omitempty"`
	Hosts  []HostResult `json:"hosts,omitempty"`
}

// SpawnPayload describes a child run spawned from a task or run.
type SpawnPayload struct {
	ChildRunID string `json:"child_run_id" jsonschema:"minLength=1"`
	Playbook   string `json:"playbook" jsonschema:"minLength=1"`
	// Depth is the child's depth (parent depth + 1).
	Depth    int `json:"depth" jsonschema:"minimum=1"`
	MaxDepth int `json:"max_depth,omitempty" jsonschema:"minimum=0"`
	// Budget is the tfansible_budget the spawn was checked against. It is
	// at least 1 unless the spawn failed (a budget rejection records 0);
	// Envelope.Validate enforces that, the schema only the minimum 0.
	Budget int `json:"budget" jsonschema:"minimum=0"`
	// Message is "rejected: <reason>" on a spawn with status failed (the
	// spawn was rejected and no child run started); empty otherwise.
	Message string `json:"message,omitempty"`
}

// Kind implementations.
func (PlanPayload) Kind() Kind  { return KindPlan }
func (StagePayload) Kind() Kind { return KindStage }
func (RunPayload) Kind() Kind   { return KindRun }
func (PlayPayload) Kind() Kind  { return KindPlay }
func (TaskPayload) Kind() Kind  { return KindTask }
func (SpawnPayload) Kind() Kind { return KindSpawn }

// NewPayload returns a pointer to a zero payload for k, or nil for an unknown
// kind.
func NewPayload(k Kind) Payload {
	switch k {
	case KindPlan:
		return &PlanPayload{}
	case KindStage:
		return &StagePayload{}
	case KindRun:
		return &RunPayload{}
	case KindPlay:
		return &PlayPayload{}
	case KindTask:
		return &TaskPayload{}
	case KindSpawn:
		return &SpawnPayload{}
	}
	return nil
}

// SetPayload marshals p into e.Payload and sets e.Kind to p's kind.
func (e *Envelope) SetPayload(p Payload) error {
	b, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("event: marshal %s payload: %w", p.Kind(), err)
	}
	e.Kind = p.Kind()
	e.Payload = b
	return nil
}

// DecodePayload decodes e.Payload strictly (unknown fields are an error) into
// the payload type for e.Kind and returns a pointer to it.
func (e Envelope) DecodePayload() (Payload, error) {
	p := NewPayload(e.Kind)
	if p == nil {
		return nil, fmt.Errorf("event %s: unknown kind %q", e.ID, e.Kind)
	}
	if len(e.Payload) == 0 {
		return nil, fmt.Errorf("event %s: empty payload", e.ID)
	}
	dec := json.NewDecoder(bytes.NewReader(e.Payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(p); err != nil {
		return nil, fmt.Errorf("event %s: decode %s payload: %w", e.ID, e.Kind, err)
	}
	return p, nil
}

func decodeAs[T Payload](e Envelope) (T, error) {
	var zero T
	if want := zero.Kind(); e.Kind != want {
		return zero, fmt.Errorf("event %s: kind is %q, not %q", e.ID, e.Kind, want)
	}
	p, err := e.DecodePayload()
	if err != nil {
		return zero, err
	}
	return *any(p).(*T), nil
}

// Plan decodes a plan event's payload.
func (e Envelope) Plan() (PlanPayload, error) { return decodeAs[PlanPayload](e) }

// Stage decodes a stage event's payload.
func (e Envelope) Stage() (StagePayload, error) { return decodeAs[StagePayload](e) }

// Run decodes a run event's payload.
func (e Envelope) Run() (RunPayload, error) { return decodeAs[RunPayload](e) }

// Play decodes a play event's payload.
func (e Envelope) Play() (PlayPayload, error) { return decodeAs[PlayPayload](e) }

// Task decodes a task event's payload.
func (e Envelope) Task() (TaskPayload, error) { return decodeAs[TaskPayload](e) }

// Spawn decodes a spawn event's payload.
func (e Envelope) Spawn() (SpawnPayload, error) { return decodeAs[SpawnPayload](e) }
