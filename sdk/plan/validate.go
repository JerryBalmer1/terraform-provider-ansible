package plan

import (
	"fmt"
	"strings"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

// Problem is one validation finding. Path is a JSON-pointer-like location,
// for example "stages[1].runs[0].target.image".
type Problem struct {
	Path string
	Msg  string
}

func (p Problem) String() string { return p.Path + ": " + p.Msg }

// Error is every Problem Validate found.
type Error []Problem

func (e Error) Error() string {
	parts := make([]string, 0, len(e))
	for _, p := range e {
		parts = append(parts, p.String())
	}
	return "plan: " + strings.Join(parts, "; ")
}

// Validate checks required fields, unique stage and run ids, known references
// in depends_on, dependencies that point backwards (a run may wait for a run
// in its own or an earlier stage, a stage for an earlier stage), no cycles,
// targets, and timeouts. It returns nil or an Error.
func (p Plan) Validate() error {
	var out Error
	add := func(path, format string, args ...any) {
		out = append(out, Problem{Path: path, Msg: fmt.Sprintf(format, args...)})
	}

	if !strings.HasPrefix(p.SchemaVersion, "1.") {
		add("schema_version", "%q is not 1.x", p.SchemaVersion)
	}
	if p.ID == "" {
		add("id", "is required")
	}
	if p.Name == "" {
		add("name", "is required")
	}
	if len(p.Stages) == 0 {
		add("stages", "at least one stage is required")
	}

	stageIdx := map[string]int{}
	runStage := map[string]int{} // run id -> stage index
	for si, st := range p.Stages {
		sp := fmt.Sprintf("stages[%d]", si)
		switch {
		case st.ID == "":
			add(sp+".id", "is required")
		case hasKey(stageIdx, st.ID):
			add(sp+".id", "duplicate stage id %q", st.ID)
		default:
			stageIdx[st.ID] = si
		}
		if len(st.Runs) == 0 {
			add(sp+".runs", "at least one run is required")
		}
		for ri, r := range st.Runs {
			rp := fmt.Sprintf("%s.runs[%d]", sp, ri)
			switch {
			case r.RunID == "":
				add(rp+".run_id", "is required")
			case hasKey(runStage, r.RunID):
				add(rp+".run_id", "duplicate run id %q", r.RunID)
			default:
				runStage[r.RunID] = si
			}
			validateRun(r, rp, add)
		}
	}

	// References: stages may only wait for earlier stages; runs for runs in
	// the same or an earlier stage.
	for si, st := range p.Stages {
		for _, d := range st.DependsOn {
			di, ok := stageIdx[d]
			path := fmt.Sprintf("stages[%d].depends_on", si)
			switch {
			case !ok:
				add(path, "unknown stage %q", d)
			case di >= si:
				add(path, "stage %q is not earlier than %q", d, st.ID)
			}
		}
		for ri, r := range st.Runs {
			path := fmt.Sprintf("stages[%d].runs[%d].depends_on", si, ri)
			for _, d := range r.DependsOn {
				ds, ok := runStage[d]
				switch {
				case !ok:
					add(path, "unknown run %q", d)
				case d == r.RunID:
					add(path, "run %q depends on itself", d)
				case ds > si:
					add(path, "run %q is in a later stage", d)
				}
			}
		}
	}

	// Cycles among runs (only same-stage edges can form one, since edges to
	// later stages were rejected above).
	if cyc := findCycle(p); cyc != nil {
		add("stages", "dependency cycle: %s", strings.Join(cyc, " -> "))
	}

	if len(out) == 0 {
		return nil
	}
	return out
}

func validateRun(r RunSpec, rp string, add func(path, format string, args ...any)) {
	if r.Playbook == "" {
		add(rp+".playbook", "is required")
	}
	if (r.Inventory.Path == "") == (r.Inventory.Inline == "") {
		add(rp+".inventory", "set exactly one of path or inline")
	}
	t := r.Target
	switch t.Kind {
	case event.TargetContainer:
		if t.Image == "" {
			add(rp+".target.image", "is required for a container target")
		}
	case event.TargetReceptor:
		if t.Endpoint == "" {
			add(rp+".target.endpoint", "is required for a receptor target")
		}
	case event.TargetLocal:
		if t.Image != "" || t.Endpoint != "" {
			add(rp+".target", "a local target takes no image or endpoint")
		}
	default:
		add(rp+".target.kind", "unknown target kind %q", t.Kind)
	}
	if r.Timeouts != nil {
		for _, tv := range [...]struct{ name, v string }{{"idle", r.Timeouts.Idle}, {"job", r.Timeouts.Job}} {
			if tv.v == "" {
				continue
			}
			d, err := time.ParseDuration(tv.v)
			if err != nil || d <= 0 {
				add(rp+".timeouts."+tv.name, "%q is not a positive duration", tv.v)
			}
		}
	}
}

// findCycle returns one dependency cycle among runs, or nil.
func findCycle(p Plan) []string {
	deps := map[string][]string{}
	var ids []string
	for _, st := range p.Stages {
		for _, r := range st.Runs {
			if r.RunID == "" {
				continue
			}
			if _, dup := deps[r.RunID]; !dup {
				ids = append(ids, r.RunID)
			}
			deps[r.RunID] = append(deps[r.RunID], r.DependsOn...)
		}
	}
	const (
		unvisited = iota
		active
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(id string) []string
	visit = func(id string) []string {
		state[id] = active
		stack = append(stack, id)
		for _, d := range deps[id] {
			if _, known := deps[d]; !known || d == id {
				continue // reported elsewhere
			}
			switch state[d] {
			case active:
				for i, s := range stack {
					if s == d {
						return append(append([]string{}, stack[i:]...), d)
					}
				}
			case unvisited:
				if c := visit(d); c != nil {
					return c
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = done
		return nil
	}
	for _, id := range ids {
		if state[id] == unvisited {
			if c := visit(id); c != nil {
				return c
			}
		}
	}
	return nil
}

func hasKey[V any](m map[string]V, k string) bool {
	_, ok := m[k]
	return ok
}
