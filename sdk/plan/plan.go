// Package plan is the structured plan a consumer hands to the provider for
// execution: ordered stages, each with runs, and dependencies between them.
// It holds types and validation only; nothing here executes anything.
package plan

import (
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

// SchemaVersion is the plan document version this package writes. Validate
// accepts any 1.x version.
const SchemaVersion = "1.0.0"

// Plan is an ordered list of stages. Stages run in slice order; a stage starts
// once every stage before it (and every stage in DependsOn) has finished.
type Plan struct {
	SchemaVersion string  `json:"schema_version" jsonschema:"pattern=^1\\.[0-9]+\\.[0-9]+$"`
	ID            string  `json:"id" jsonschema:"minLength=1"`
	Name          string  `json:"name" jsonschema:"minLength=1"`
	Stages        []Stage `json:"stages" jsonschema:"minItems=1"`
}

// Stage is a group of runs.
type Stage struct {
	ID   string `json:"id" jsonschema:"minLength=1"`
	Name string `json:"name,omitempty"`
	// DependsOn names earlier stages this one waits for, beyond slice order
	// (useful once stages may run in parallel).
	DependsOn []string  `json:"depends_on,omitempty"`
	Runs      []RunSpec `json:"runs" jsonschema:"minItems=1"`
}

// RunSpec is one playbook run, as the ansible_playbook_run action takes it.
type RunSpec struct {
	// RunID must be unique across the plan; it becomes the run's
	// tfansible.run_id and root_run_id.
	RunID     string       `json:"run_id" jsonschema:"minLength=1"`
	Playbook  string       `json:"playbook" jsonschema:"minLength=1"`
	Inventory InventoryRef `json:"inventory"`
	// ExtraVars are plain (non-secret) extra variables. Secrets never go in a
	// plan document; they reach a run through write-only arguments.
	ExtraVars map[string]any `json:"extra_vars,omitempty"`
	Target    Target         `json:"target"`
	Timeouts  *Timeouts      `json:"timeouts,omitempty"`
	// DependsOn names runs (in this stage or an earlier one) that must finish
	// first.
	DependsOn []string `json:"depends_on,omitempty"`
}

// InventoryRef names the inventory: exactly one of Path or Inline.
type InventoryRef struct {
	// Path is an inventory file or directory, relative to the content root.
	Path string `json:"path,omitempty"`
	// Inline is a rendered YAML inventory (ansible_inventory.rendered).
	Inline string `json:"inline,omitempty"`
}

// Target is where the run executes. Image applies to container, Endpoint
// and Node to receptor.
type Target struct {
	Kind       event.TargetKind `json:"kind"`
	Image      string           `json:"image,omitempty"`
	Network    string           `json:"network,omitempty"`
	EngineHost string           `json:"engine_host,omitempty"`
	Endpoint   string           `json:"endpoint,omitempty"`
	Node       string           `json:"node,omitempty"`
}

// Timeouts are Go durations ("10m", "1h"). Idle is the longest gap between
// events; Job is the whole run.
type Timeouts struct {
	Idle string `json:"idle,omitempty"`
	Job  string `json:"job,omitempty"`
}
