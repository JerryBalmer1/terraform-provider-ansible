package lineage

import (
	"encoding/json"
	"math"
	"strconv"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

// SpawnResultKey is the key a tfansible.harness.spawn task result carries.
// The record's shape is the contract in
// collections/ansible_collections/tfansible/harness/README.md ("Contract: the
// tfansible_spawn result"): {"child_run_id", "playbook", "depth",
// "max_depth", "budget", "status", "message", "request"}.
const SpawnResultKey = "tfansible_spawn"

// Spawn record statuses (SpawnRecord.Status). An empty status, as written
// before rejected spawns were recorded, reads as SpawnStatusOK.
const (
	SpawnStatusOK     = "ok"
	SpawnStatusFailed = "failed"
)

// SpawnRejectedPrefix starts every SpawnRecord.Message of a rejected spawn.
const SpawnRejectedPrefix = "rejected: "

// SpawnRequest is what the provider needs to start an accepted spawn's child
// run (the record's "request" object). Limit "" keeps the spawning run's
// limit; ExtraVars is merged over the spawning run's extra vars.
type SpawnRequest struct {
	ChildRunID  string         `json:"child_run_id"`
	ParentRunID string         `json:"parent_run_id"`
	RootRunID   string         `json:"root_run_id"`
	Playbook    string         `json:"playbook"`
	Limit       string         `json:"limit"`
	ExtraVars   map[string]any `json:"extra_vars"`
	Depth       int            `json:"depth"`
	MaxDepth    int            `json:"max_depth"`
	Budget      int            `json:"budget"`
}

// SpawnRecord is one entry of lineage.json "spawns": a spawn this run asked
// for, accepted or rejected, as returned by the spawn module (ChildRunID ..
// Request) plus the task that spawned it (Task .. Host, from the job event).
type SpawnRecord struct {
	ChildRunID string `json:"child_run_id"`
	Playbook   string `json:"playbook"`
	// Depth is the child's depth (the spawning run's depth + 1).
	Depth    int `json:"depth"`
	MaxDepth int `json:"max_depth"`
	// Budget is the tfansible_budget the spawn was checked against.
	Budget int `json:"budget"`
	// Status is SpawnStatusOK (accepted) or SpawnStatusFailed (rejected).
	Status string `json:"status,omitempty"`
	// Message is "rejected: <reason>" for a rejected spawn, else empty.
	Message string `json:"message,omitempty"`
	// Request is set on an accepted spawn only.
	Request    *SpawnRequest `json:"request,omitempty"`
	Task       string        `json:"task"`
	TaskUUID   string        `json:"task_uuid"`
	TaskAction string        `json:"task_action"`
	PlayUUID   string        `json:"play_uuid"`
	Host       string        `json:"host"`
}

// Rejected reports whether the spawn was rejected (by the module or, after
// the fact, by the provider's spawn executor).
func (s SpawnRecord) Rejected() bool { return s.Status == SpawnStatusFailed }

// Payload maps s onto the sdk spawn payload (the field names match 1:1).
func (s SpawnRecord) Payload() event.SpawnPayload {
	return event.SpawnPayload{
		ChildRunID: s.ChildRunID,
		Playbook:   s.Playbook,
		Depth:      s.Depth,
		MaxDepth:   s.MaxDepth,
		Budget:     s.Budget,
		Message:    s.Message,
	}
}

// RunStatus maps an ansible-runner status (the status artifact file and
// Record.Status) onto the sdk status. Every runner 2.x status is covered:
//
//	successful -> ok
//	failed     -> failed
//	error      -> failed     (runner could not run the playbook; there is no
//	                          separate sdk status and the run did not succeed)
//	timeout    -> timeout
//	canceled   -> cancelled  (runner spells it with one l)
//	starting   -> running    (the worker process is up; sdk has no "starting")
//	running    -> running
//	unstarted, "" and anything unknown -> pending (nothing known to have run)
//
// event.StatusSkipped is never produced: runner has no skipped run.
func RunStatus(runnerStatus string) event.Status {
	switch runnerStatus {
	case "successful":
		return event.StatusOK
	case "failed", "error":
		return event.StatusFailed
	case "timeout":
		return event.StatusTimeout
	case "canceled":
		return event.StatusCancelled
	case "starting", "running":
		return event.StatusRunning
	default:
		return event.StatusPending
	}
}

// HostStats maps one host's Record.Stats counters onto the sdk recap.
// "failures" becomes Failed; the plugin already writes ansible's "dark" as
// "unreachable".
func HostStats(c map[string]int) event.HostStats {
	return event.HostStats{
		OK:          c["ok"],
		Changed:     c["changed"],
		Failed:      c["failures"],
		Skipped:     c["skipped"],
		Unreachable: c["unreachable"],
		Rescued:     c["rescued"],
		Ignored:     c["ignored"],
	}
}

// RunPayload maps a run's lineage onto the sdk run payload. RC is set only
// when the mapped status is terminal (RunPayload.RC is "set on the terminal
// event"); the host lists are copied as is (normalise recomputes them from the
// stats on every read).
func RunPayload(r Record, x Extra, target event.TargetKind) event.RunPayload {
	p := event.RunPayload{
		Playbook:     r.Playbook,
		Target:       target,
		Ident:        r.Ident,
		Depth:        r.Depth,
		MaxDepth:     x.MaxDepth,
		Budget:       r.Budget,
		ChangedHosts: r.ChangedHosts,
		FailedHosts:  r.FailedHosts,
	}
	if RunStatus(r.Status).Terminal() {
		rc := r.RC
		p.RC = &rc
	}
	if len(r.Stats) > 0 {
		p.Stats = make(map[string]event.HostStats, len(r.Stats))
		for host, c := range r.Stats {
			p.Stats[host] = HostStats(c)
		}
	}
	return p
}

// LineageOf returns the exec.Lineage a run was started with, as recorded in
// its lineage.json (MaxDepth from Extra). Use it to stamp envelopes:
// LineageOf(r, x).Stamp(&e).
func LineageOf(r Record, x Extra) exec.Lineage {
	root := r.RootRunID
	if root == "" && r.ParentRunID == "" {
		root = r.RunID
	}
	return exec.Lineage{
		RunID:       r.RunID,
		ParentRunID: r.ParentRunID,
		RootRunID:   root,
		Depth:       r.Depth,
		MaxDepth:    x.MaxDepth,
		Budget:      r.Budget,
	}
}

// spawnsFromResult returns the spawn records a runner_on_ok or
// runner_on_failed res carries: its own tfansible_spawn, then one per looped
// item in res.results. Records without a child_run_id are dropped. This
// mirrors the plugin's _spawns_from_result so the artifact fallback finds the
// same spawns.
func spawnsFromResult(res json.RawMessage) []SpawnRecord {
	var top map[string]any
	if len(res) == 0 || json.Unmarshal(res, &top) != nil {
		return nil
	}
	var out []SpawnRecord
	add := func(m map[string]any) {
		if sp, ok := spawnFromMap(m[SpawnResultKey]); ok {
			out = append(out, sp)
		}
	}
	add(top)
	if items, ok := top["results"].([]any); ok {
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				add(m)
			}
		}
	}
	return out
}

func spawnFromMap(v any) (SpawnRecord, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return SpawnRecord{}, false
	}
	id, _ := m["child_run_id"].(string)
	if id == "" {
		return SpawnRecord{}, false
	}
	pb, _ := m["playbook"].(string)
	status, _ := m["status"].(string)
	if status == "" {
		status = SpawnStatusOK
	}
	msg, _ := m["message"].(string)
	sp := SpawnRecord{
		ChildRunID: id,
		Playbook:   pb,
		Depth:      toInt(m["depth"]),
		MaxDepth:   toInt(m["max_depth"]),
		Budget:     toInt(m["budget"]),
		Status:     status,
		Message:    msg,
	}
	if rq, ok := m["request"].(map[string]any); ok {
		// Round-trip through JSON so the request decodes exactly as it does
		// from lineage.json.
		if b, err := json.Marshal(rq); err == nil {
			var req SpawnRequest
			if json.Unmarshal(b, &req) == nil {
				sp.Request = &req
			}
		}
	}
	return sp, true
}

// toInt accepts a JSON number or a decimal string (Ansible may template an
// int into a string); anything else is 0.
func toInt(v any) int {
	switch n := v.(type) {
	case float64:
		if n == math.Trunc(n) && math.Abs(n) < math.MaxInt32 {
			return int(n)
		}
	case string:
		if i, err := strconv.Atoi(n); err == nil {
			return i
		}
	}
	return 0
}

// addSpawn appends sp to x.Spawns once per child run ID (the first record
// wins), keeping spawn order, and an accepted spawn's child to l.Children.
func addSpawn(l *Record, x *Extra, sp SpawnRecord) {
	for _, have := range x.Spawns {
		if have.ChildRunID == sp.ChildRunID {
			return
		}
	}
	x.Spawns = append(x.Spawns, sp)
	if sp.Rejected() {
		return
	}
	for _, c := range l.Children {
		if c == sp.ChildRunID {
			return
		}
	}
	l.Children = append(l.Children, sp.ChildRunID)
}
