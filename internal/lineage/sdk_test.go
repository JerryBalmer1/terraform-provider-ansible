package lineage

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

var (
	rootLineage  = exec.Lineage{RunID: "root", RootRunID: "root", MaxDepth: 3, Budget: 4}
	childLineage = exec.Lineage{RunID: "kid", ParentRunID: "root", RootRunID: "root", Depth: 1, MaxDepth: 3, Budget: 2}
)

// runEnvelope builds an otherwise well-formed run envelope stamped from l.
func runEnvelope(t *testing.T, l exec.Lineage, p event.RunPayload, status event.Status) event.Envelope {
	t.Helper()
	e := event.Envelope{
		SchemaVersion: event.SchemaVersion,
		ID:            "ev-" + l.RunID,
		Seq:           1,
		NodeID:        l.RunID,
		ParentID:      "stage-1",
		Timestamp:     time.Date(2026, 11, 5, 2, 44, 17, 0, time.UTC),
		Status:        status,
	}
	if l.ParentRunID != "" {
		e.ParentID = SpawnNodeID(l.ParentRunID, l.RunID)
	}
	l.Stamp(&e)
	if err := e.SetPayload(p); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestExecLineageLabelsRoundTrip(t *testing.T) {
	for _, l := range []exec.Lineage{rootLineage, childLineage} {
		got, err := exec.LineageFromLabels(l.Labels())
		if err != nil {
			t.Fatal(err)
		}
		want := l
		want.MaxDepth, want.Budget = 0, 0 // not labels
		if got != want {
			t.Errorf("round trip %+v -> %+v", l, got)
		}
	}
	// A missing root_run_id and depth make a root run.
	got, err := exec.LineageFromLabels(map[string]string{exec.LabelRunID: "solo"})
	if err != nil || got != (exec.Lineage{RunID: "solo", RootRunID: "solo"}) {
		t.Errorf("solo = %+v, %v", got, err)
	}
}

func TestExecLineageFromLabelsErrors(t *testing.T) {
	for name, labels := range map[string]map[string]string{
		"missing run_id": {exec.LabelRootRunID: "r", exec.LabelDepth: "0"},
		"empty run_id":   {exec.LabelRunID: ""},
		"depth not int":  {exec.LabelRunID: "x", exec.LabelDepth: "one"},
		"negative depth": {exec.LabelRunID: "x", exec.LabelDepth: "-1"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := exec.LineageFromLabels(labels); err == nil {
				t.Fatal("no error")
			}
		})
	}
}

func TestExecLineageStampAndRunPayload(t *testing.T) {
	var e event.Envelope
	childLineage.Stamp(&e)
	if e.RunID != "kid" || e.ParentRunID != "root" || e.RootRunID != "root" {
		t.Errorf("stamp = %+v", e)
	}
	p := childLineage.RunPayload("child.yml", event.TargetContainer)
	want := event.RunPayload{Playbook: "child.yml", Target: event.TargetContainer, Depth: 1, MaxDepth: 3, Budget: 2}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("payload = %+v", p)
	}

	for _, l := range []exec.Lineage{rootLineage, childLineage} {
		e := runEnvelope(t, l, l.RunPayload("site.yml", event.TargetLocal), event.StatusRunning)
		if err := e.Validate(); err != nil {
			t.Errorf("%s: %v", l.RunID, err)
		}
	}
	// A child stamped with depth 0 is caught by Validate.
	bad := childLineage
	bad.Depth = 0
	if err := runEnvelope(t, bad, bad.RunPayload("x.yml", event.TargetLocal), event.StatusRunning).Validate(); err == nil {
		t.Error("child with depth 0 validated")
	}
}

func TestRunStatus(t *testing.T) {
	for in, want := range map[string]event.Status{
		"successful": event.StatusOK,
		"failed":     event.StatusFailed,
		"error":      event.StatusFailed,
		"timeout":    event.StatusTimeout,
		"canceled":   event.StatusCancelled,
		"starting":   event.StatusRunning,
		"running":    event.StatusRunning,
		"unstarted":  event.StatusPending,
		"":           event.StatusPending,
		"bogus":      event.StatusPending,
	} {
		if got := RunStatus(in); got != want {
			t.Errorf("RunStatus(%q) = %q, want %q", in, got, want)
		}
		if !RunStatus(in).Valid() {
			t.Errorf("RunStatus(%q) is not a valid sdk status", in)
		}
	}
}

func TestHostStats(t *testing.T) {
	got := HostStats(map[string]int{"ok": 1, "changed": 2, "failures": 3, "unreachable": 4, "skipped": 5, "rescued": 6, "ignored": 7})
	want := event.HostStats{OK: 1, Changed: 2, Failed: 3, Unreachable: 4, Skipped: 5, Rescued: 6, Ignored: 7}
	if got != want {
		t.Fatalf("got %+v", got)
	}
	// Every Counter lands in a distinct field.
	for _, k := range Counters {
		if HostStats(map[string]int{k: 1}) == (event.HostStats{}) {
			t.Errorf("counter %q is dropped", k)
		}
	}
}

func TestRunPayloadFromRecord(t *testing.T) {
	r, x, err := ReadExtra(filepath.Join("testdata", "failed"))
	if err != nil {
		t.Fatal(err)
	}
	p := RunPayload(r, x, event.TargetContainer)
	if p.RC == nil || *p.RC != 2 || p.Ident != "run1" || p.Playbook != "site.yml" || p.Target != event.TargetContainer {
		t.Fatalf("payload %+v", p)
	}
	if p.Stats["h2"].Failed != 1 || p.Stats["h1"].OK != 3 || p.Stats["h1"].Skipped != 1 {
		t.Fatalf("stats %+v", p.Stats)
	}
	if !slices.Equal(p.FailedHosts, []string{"h2"}) || !slices.Equal(p.ChangedHosts, []string{"h1", "h2"}) {
		t.Fatalf("hosts %v %v", p.FailedHosts, p.ChangedHosts)
	}

	r.Status = "running"
	if p := RunPayload(r, x, event.TargetLocal); p.RC != nil {
		t.Errorf("rc set on a running run: %d", *p.RC)
	}
}

func TestRunEnvelopeFromTestdata(t *testing.T) {
	root := filepath.Join("testdata", "tree", "spawned")
	for _, id := range []string{"root", "a"} {
		t.Run(id, func(t *testing.T) {
			r, x, err := ReadExtra(filepath.Join(root, id))
			if err != nil {
				t.Fatal(err)
			}
			l := LineageOf(r, x)
			e := runEnvelope(t, l, RunPayload(r, x, event.TargetReceptor), RunStatus(r.Status))
			if err := e.Validate(); err != nil {
				t.Fatal(err)
			}
			p, err := e.Run()
			if err != nil {
				t.Fatal(err)
			}
			if p.MaxDepth != 3 || p.Depth != r.Depth || p.Budget != r.Budget {
				t.Errorf("payload %+v", p)
			}
		})
	}

	// Each spawn record makes a valid spawn envelope under the spawning run.
	r, x, err := ReadExtra(filepath.Join(root, "root"))
	if err != nil {
		t.Fatal(err)
	}
	// A rejected record makes a failed one, which may break the rules an
	// accepted spawn must follow (that is why it was rejected).
	for _, sp := range x.Spawns {
		status := event.StatusOK
		if sp.Rejected() {
			status = event.StatusFailed
		}
		e := event.Envelope{
			SchemaVersion: event.SchemaVersion, ID: "ev-spawn-" + sp.ChildRunID, Seq: 2,
			NodeID: SpawnNodeID(r.RunID, sp.ChildRunID), ParentID: r.RunID,
			Timestamp: time.Now(), Status: status,
		}
		LineageOf(r, x).Stamp(&e)
		if err := e.SetPayload(sp.Payload()); err != nil {
			t.Fatal(err)
		}
		if err := e.Validate(); err != nil {
			t.Errorf("spawn %s: %v", sp.ChildRunID, err)
		}
	}
}

func TestReadSpawns(t *testing.T) {
	r, x, err := ReadExtra(filepath.Join("testdata", "tree", "spawned", "root"))
	if err != nil {
		t.Fatal(err)
	}
	play := "92ac0a5b-22cc-f06e-2338-000000000003"
	rejected := func(id, pb string, depth, budget int, msg, uuid string) SpawnRecord {
		return SpawnRecord{ChildRunID: id, Playbook: pb, Depth: depth, MaxDepth: 3, Budget: budget,
			Status: SpawnStatusFailed, Message: msg, Task: "spawn " + id, TaskUUID: uuid,
			TaskAction: "tfansible.harness.spawn", PlayUUID: play, Host: "h1"}
	}
	want := []SpawnRecord{
		{ChildRunID: "a", Playbook: "child.yml", Depth: 1, MaxDepth: 3, Budget: 2, Status: SpawnStatusOK,
			Request: &SpawnRequest{ChildRunID: "a", ParentRunID: "root", RootRunID: "root", Playbook: "child.yml", Limit: "web",
				ExtraVars: map[string]any{"wave": float64(1)}, Depth: 1, MaxDepth: 3, Budget: 2},
			Task: "spawn child", TaskUUID: "92ac0a5b-22cc-f06e-2338-000000000006", TaskAction: "tfansible.harness.spawn",
			PlayUUID: play, Host: "h1"},
		rejected("root", "again.yml", 1, 2, "rejected: child_run_id 'root' equals this run's tfansible_run_id",
			"92ac0a5b-22cc-f06e-2338-000000000008"),
		// An old-format record without status reads as accepted.
		{ChildRunID: "lost", Playbook: "lost.yml", Depth: 1, MaxDepth: 3, Budget: 1, Status: SpawnStatusOK, Task: "spawn lost",
			TaskUUID: "92ac0a5b-22cc-f06e-2338-000000000007", TaskAction: "tfansible.harness.spawn",
			PlayUUID: play, Host: "h1"},
		rejected("deep", "deep.yml", 4, 2, "rejected: child depth 4 exceeds tfansible_max_depth 3",
			"92ac0a5b-22cc-f06e-2338-000000000009"),
		rejected("broke", "broke.yml", 1, 0, "rejected: budget exhausted (tfansible_budget 0)",
			"92ac0a5b-22cc-f06e-2338-000000000010"),
	}
	if !reflect.DeepEqual(x.Spawns, want) {
		t.Fatalf("spawns %+v", x.Spawns)
	}
	for i, sp := range x.Spawns {
		if sp.Rejected() != (i == 1 || i >= 3) {
			t.Errorf("%s: Rejected() = %v", sp.ChildRunID, sp.Rejected())
		}
		if sp.Rejected() && !strings.HasPrefix(sp.Message, SpawnRejectedPrefix) {
			t.Errorf("%s: message %q", sp.ChildRunID, sp.Message)
		}
	}
	if x.MaxDepth != 3 || r.Budget != 4 || r.RootRunID != "root" || !slices.Equal(r.Children, []string{"a", "lost"}) {
		t.Fatalf("record %+v extra %+v", r, x)
	}
	if got := want[0].Payload(); got != (event.SpawnPayload{ChildRunID: "a", Playbook: "child.yml", Depth: 1, MaxDepth: 3, Budget: 2}) {
		t.Fatalf("payload %+v", got)
	}
	if got := want[4].Payload(); got != (event.SpawnPayload{ChildRunID: "broke", Playbook: "broke.yml", Depth: 1, MaxDepth: 3,
		Message: "rejected: budget exhausted (tfansible_budget 0)"}) {
		t.Fatalf("payload %+v", got)
	}

	// Older lineage.json files without spawns read as an empty list.
	_, x, err = ReadExtra(filepath.Join("testdata", "ok"))
	if err != nil || x.Spawns == nil || len(x.Spawns) != 0 || x.MaxDepth != 0 {
		t.Fatalf("ok: %+v %v", x.Spawns, err)
	}
}

// TestFallbackSpawns: without lineage.json the reader finds spawns in the
// runner_on_ok results, like the plugin (own result, looped items, dedupe).
func TestFallbackSpawns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.MkdirAll(filepath.Join(dir, "job_events"), 0o755); err != nil {
		t.Fatal(err)
	}
	spawn := func(id string, depth any) map[string]any {
		return map[string]any{"child_run_id": id, "playbook": id + ".yml", "depth": depth, "max_depth": 2, "budget": 1}
	}
	rejected := func(id string, depth, budget int, msg string) map[string]any {
		return map[string]any{"child_run_id": id, "playbook": id + ".yml", "depth": depth, "max_depth": 2, "budget": budget,
			"status": "failed", "message": msg}
	}
	evs := []map[string]any{
		{"event": "runner_on_ok", "event_data": map[string]any{"host": "h1", "task": "one", "task_uuid": "t1", "task_action": "tfansible.harness.spawn", "play_uuid": "p1",
			"res": map[string]any{SpawnResultKey: spawn("c1", 1)}}},
		{"event": "runner_on_ok", "event_data": map[string]any{"host": "h1", "task": "loop", "task_uuid": "t2", "play_uuid": "p1",
			"res": map[string]any{"results": []any{map[string]any{SpawnResultKey: spawn("c2", "1")}, map[string]any{SpawnResultKey: spawn("c1", 1)}, "junk"}}}},
		{"event": "runner_on_ok", "event_data": map[string]any{"host": "h2", "task": "bad",
			"res": map[string]any{SpawnResultKey: map[string]any{"child_run_id": ""}}}},
		{"event": "runner_on_ok", "event_data": map[string]any{"host": "h2", "task": "plain", "res": map[string]any{"changed": true}}},
		// A looped spawn task whose final event is runner_on_failed: its
		// accepted item still counts, its rejected item is recorded only.
		{"event": "runner_on_failed", "event_data": map[string]any{"host": "h1", "task": "mixed", "task_uuid": "t3", "play_uuid": "p1",
			"res": map[string]any{"failed": true, "results": []any{
				map[string]any{SpawnResultKey: map[string]any{"child_run_id": "c3", "playbook": "c3.yml", "depth": 1, "max_depth": 2, "budget": 1,
					"status": "ok", "request": map[string]any{"child_run_id": "c3", "playbook": "c3.yml", "limit": "", "extra_vars": map[string]any{}}}},
				map[string]any{SpawnResultKey: rejected("c4", 3, 1, "rejected: child depth 3 exceeds tfansible_max_depth 2")},
			}}}},
		{"event": "runner_on_failed", "event_data": map[string]any{"host": "h1", "task": "broke", "ignore_errors": true,
			"res": map[string]any{"failed": true, "msg": "rejected: budget exhausted (tfansible_budget 0)",
				SpawnResultKey: rejected("c5", 1, 0, "rejected: budget exhausted (tfansible_budget 0)")}}},
		{"event": "runner_on_unreachable", "event_data": map[string]any{"host": "h3", "task": "gone",
			"res": map[string]any{SpawnResultKey: spawn("c6", 1)}}},
	}
	for i, ev := range evs {
		ev["counter"] = i + 1
		b, _ := json.Marshal(ev)
		if err := os.WriteFile(filepath.Join(dir, "job_events", strings.Repeat("0", i)+"x.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "status"), []byte("successful"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, x, err := ReadExtra(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Children, []string{"c1", "c2", "c3"}) || len(x.Spawns) != 5 {
		t.Fatalf("children %v spawns %+v", r.Children, x.Spawns)
	}
	var got []string
	for _, sp := range x.Spawns {
		got = append(got, sp.ChildRunID+":"+sp.Status+":"+sp.Task)
	}
	if want := []string{"c1:ok:one", "c2:ok:loop", "c3:ok:mixed", "c4:failed:mixed", "c5:failed:broke"}; !slices.Equal(got, want) {
		t.Fatalf("spawns %v, want %v", got, want)
	}
	if rq := x.Spawns[2].Request; rq == nil || rq.Playbook != "c3.yml" || rq.ExtraVars == nil || x.Spawns[0].Request != nil {
		t.Fatalf("requests %+v %+v", x.Spawns[2].Request, x.Spawns[0].Request)
	}
	if x.Spawns[4].Message != "rejected: budget exhausted (tfansible_budget 0)" || x.Spawns[4].Budget != 0 {
		t.Fatalf("rejected %+v", x.Spawns[4])
	}
	// failed_tasks is unchanged: "mixed" (not ignored) and "gone" (unreachable).
	if len(x.FailedTasks) != 2 || x.FailedTasks[0].Task != "mixed" || x.FailedTasks[1].Task != "gone" {
		t.Fatalf("failed tasks %+v", x.FailedTasks)
	}
	if x.Spawns[0].Task != "one" || x.Spawns[0].TaskAction != "tfansible.harness.spawn" || x.Spawns[0].TaskUUID != "t1" ||
		x.Spawns[1].Task != "loop" || x.Spawns[1].Depth != 1 || x.Spawns[1].Playbook != "c2.yml" {
		t.Fatalf("spawns %+v", x.Spawns)
	}
}

func TestLineageOf(t *testing.T) {
	got := LineageOf(Record{RunID: "solo", Budget: 2}, Extra{MaxDepth: 1})
	if got != (exec.Lineage{RunID: "solo", RootRunID: "solo", MaxDepth: 1, Budget: 2}) {
		t.Fatalf("%+v", got)
	}
	got = LineageOf(Record{RunID: "k", ParentRunID: "p", RootRunID: "r", Depth: 2}, Extra{})
	if !maps.Equal(got.Labels(), exec.Lineage{RunID: "k", ParentRunID: "p", RootRunID: "r", Depth: 2}.Labels()) {
		t.Fatalf("%+v", got)
	}
}
