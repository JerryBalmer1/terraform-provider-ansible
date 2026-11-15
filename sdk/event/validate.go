package event

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// supportedSchemaVersions lists every envelope schema_version Validate
// accepts, oldest first; the last one is SchemaVersion. A version is added
// here when the envelope or a payload schema changes.
var supportedSchemaVersions = []string{"1.0.0", SchemaVersion}

// Validate checks e beyond what the JSON Schema can express: a known
// schema_version (see supportedSchemaVersions), the lineage fields each kind
// needs, timestamps, and a strictly decodable payload. It returns every problem found, joined.
func (e Envelope) Validate() error {
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("event %q: "+format, append([]any{e.ID}, args...)...))
	}

	if !slices.Contains(supportedSchemaVersions, e.SchemaVersion) {
		bad("schema_version %q is not supported (want one of %s)", e.SchemaVersion, strings.Join(supportedSchemaVersions, ", "))
	}
	if e.ID == "" {
		bad("id is empty")
	}
	if e.Seq < 0 {
		bad("seq %d is negative", e.Seq)
	}
	if !e.Kind.Valid() {
		bad("unknown kind %q", e.Kind)
	}
	if !e.Status.Valid() {
		bad("unknown status %q", e.Status)
	}
	if e.NodeID == "" {
		bad("node_id is empty")
	}
	if e.Timestamp.IsZero() {
		bad("timestamp is missing")
	}
	if e.StartedAt != nil && e.EndedAt != nil && e.EndedAt.Before(*e.StartedAt) {
		bad("ended_at is before started_at")
	}

	runScoped := e.Kind == KindRun || e.Kind == KindPlay || e.Kind == KindTask || e.Kind == KindSpawn
	switch {
	case e.Kind == KindPlan:
		if e.ParentID != "" {
			bad("a plan has no parent_id")
		}
		if e.PlanID != "" && e.PlanID != e.NodeID {
			bad("plan_id %q differs from node_id %q", e.PlanID, e.NodeID)
		}
	case e.Kind == KindRun && e.ParentID == "" && e.ParentRunID == "":
		// A root run with no orchestrator above it (a provider run on its
		// own) may be the root of its tree.
	case e.Kind.Valid() && e.ParentID == "":
		bad("parent_id is required for kind %q", e.Kind)
	}
	if e.Kind == KindPlan || e.Kind == KindStage {
		if e.RunID != "" || e.ParentRunID != "" || e.RootRunID != "" {
			bad("kind %q carries no run lineage", e.Kind)
		}
	}
	if runScoped {
		if e.RunID == "" {
			bad("run_id is required for kind %q", e.Kind)
		}
		if e.RootRunID == "" {
			bad("root_run_id is required for kind %q", e.Kind)
		}
		if e.ParentRunID == "" && e.RootRunID != "" && e.RootRunID != e.RunID {
			bad("a root run (no parent_run_id) must have root_run_id == run_id")
		}
		if e.ParentRunID != "" && e.ParentRunID == e.RunID {
			bad("parent_run_id equals run_id")
		}
	}
	if e.Kind == KindRun && e.RunID != "" && e.RunID != e.NodeID {
		bad("a run's node_id %q must equal its run_id %q", e.NodeID, e.RunID)
	}

	if e.Kind.Valid() {
		p, err := e.DecodePayload()
		if err != nil {
			errs = append(errs, err)
		} else if sp, ok := p.(*SpawnPayload); ok {
			// A failed spawn records a rejection (self-spawn, too deep,
			// budget exhausted): the very conditions checked here are why
			// it failed, so they are only enforced on other statuses.
			if e.Status != StatusFailed {
				if sp.ChildRunID == e.RunID {
					bad("spawn child_run_id equals the spawning run_id")
				}
				if sp.MaxDepth > 0 && sp.Depth > sp.MaxDepth {
					bad("spawn depth %d exceeds max_depth %d", sp.Depth, sp.MaxDepth)
				}
				// The schema allows budget 0 for a rejected spawn only.
				if sp.Budget < 1 {
					bad("spawn budget %d is below 1 (only a failed spawn may have budget 0)", sp.Budget)
				}
			}
		} else if rp, ok := p.(*RunPayload); ok {
			if !rp.Target.Valid() {
				bad("unknown target %q", rp.Target)
			}
			if (rp.Depth == 0) != (e.ParentRunID == "") {
				bad("run depth %d does not match parent_run_id %q", rp.Depth, e.ParentRunID)
			}
		} else if tp, ok := p.(*TaskPayload); ok {
			for _, h := range tp.Hosts {
				if !h.Status.Valid() {
					bad("host %q has unknown status %q", h.Host, h.Status)
				}
			}
		}
	}
	return errors.Join(errs...)
}
