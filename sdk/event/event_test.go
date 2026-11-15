package event_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/lineage"
)

// loadStreams reads the canonical current-version streams. The 1.0.0 stream
// in testdata/events/v1.0.0 is a separate tree and is not included.
func loadStreams(t *testing.T) []event.Envelope {
	t.Helper()
	return loadGlob(t, filepath.Join("..", "testdata", "events", "*.jsonl"))
}

func loadGlob(t *testing.T, pattern string) []event.Envelope {
	t.Helper()
	files, err := filepath.Glob(pattern)
	if err != nil || len(files) == 0 {
		t.Fatalf("no testdata streams: %v", err)
	}
	var out []event.Envelope
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(fh)
		for sc.Scan() {
			var e event.Envelope
			if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			out = append(out, e)
		}
		_ = fh.Close()
		if err := sc.Err(); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func ts(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t
}

func tp(s string) *time.Time { t := ts(s); return &t }

func intp(i int) *int { return &i }

// roundTrip marshals v, unmarshals into a fresh value of the same type, and
// checks both deep equality and byte-identical re-marshalling.
func roundTrip[T any](t *testing.T, v T) {
	t.Helper()
	b1, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var got T
	if err := json.Unmarshal(b1, &got); err != nil {
		t.Fatal(err)
	}
	b2, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("round trip changed JSON:\n%s\n%s", b1, b2)
	}
	if !reflect.DeepEqual(v, got) {
		t.Fatalf("round trip changed value:\n%#v\n%#v", v, got)
	}
}

func TestPayloadRoundTrip(t *testing.T) {
	roundTrip(t, event.PlanPayload{Name: "p", Stages: []string{"a", "b"}})
	roundTrip(t, event.StagePayload{Name: "s", Index: 1, Runs: []string{"r1"}})
	roundTrip(t, event.RunPayload{
		Playbook: "site.yml", Target: event.TargetContainer, Ident: "r1", Depth: 1, MaxDepth: 2, Budget: 3,
		RC:           intp(0),
		Stats:        map[string]event.HostStats{"h1": {OK: 2, Changed: 1, Failed: 0, Skipped: 1, Unreachable: 0, Rescued: 0, Ignored: 1}},
		ChangedHosts: []string{"h1"}, FailedHosts: []string{"h2"},
	})
	roundTrip(t, event.PlayPayload{Name: "all", Pattern: "all", Playbook: "site.yml"})
	roundTrip(t, event.TaskPayload{Name: "t", Action: "ansible.builtin.ping", Role: "r",
		Hosts: []event.HostResult{{Host: "h1", Status: event.StatusOK, Changed: true, Msg: "m"}}})
	roundTrip(t, event.SpawnPayload{ChildRunID: "c", Playbook: "c.yml", Depth: 1, MaxDepth: 2, Budget: 1})
	roundTrip(t, event.HostStats{OK: 1})
	roundTrip(t, event.HostResult{Host: "h", Status: event.StatusSkipped})
}

func TestEnvelopeRoundTrip(t *testing.T) {
	e := event.Envelope{
		SchemaVersion: event.SchemaVersion, ID: "e1", Seq: 7, NodeID: "r1", ParentID: "st1", PlanID: "p1",
		RunID: "r1", RootRunID: "r1", Timestamp: ts("2026-11-14T09:00:01.250Z"),
		StartedAt: tp("2026-11-14T09:00:00Z"), EndedAt: tp("2026-11-14T09:00:01.250Z"), Status: event.StatusOK,
	}
	if err := e.SetPayload(event.RunPayload{Playbook: "site.yml", Target: event.TargetLocal, RC: intp(0)}); err != nil {
		t.Fatal(err)
	}
	roundTrip(t, e)
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	// Every testdata line survives a round trip byte for byte (fields are in
	// struct order in the files only after one pass, so compare pass 1 and 2).
	for _, ev := range loadStreams(t) {
		roundTrip(t, ev)
	}
}

func TestTestdataValidates(t *testing.T) {
	evs := loadStreams(t)
	if len(evs) != 50 {
		t.Fatalf("got %d events, want 50", len(evs))
	}
	kinds := map[event.Kind]int{}
	for _, e := range evs {
		if err := e.Validate(); err != nil {
			t.Errorf("%v", err)
		}
		kinds[e.Kind]++
	}
	for _, k := range event.Kinds() {
		if kinds[k] == 0 {
			t.Errorf("no %s events in testdata", k)
		}
	}
}

// The canonical streams are written at the current version.
func TestTestdataCurrentVersion(t *testing.T) {
	for _, e := range loadStreams(t) {
		if e.SchemaVersion != "1.1.0" {
			t.Errorf("%s: schema_version %q, want 1.1.0", e.ID, e.SchemaVersion)
		}
	}
}

// A stream written at 1.0.0 (before the spawn message field) still validates
// and still builds into a tree.
func TestTestdataV100Stream(t *testing.T) {
	evs := loadGlob(t, filepath.Join("..", "testdata", "events", "v1.0.0", "*.jsonl"))
	if len(evs) != 14 {
		t.Fatalf("got %d events, want 14", len(evs))
	}
	spawns := 0
	for _, e := range evs {
		if e.SchemaVersion != "1.0.0" {
			t.Errorf("%s: schema_version %q, want 1.0.0", e.ID, e.SchemaVersion)
		}
		if err := e.Validate(); err != nil {
			t.Errorf("%v", err)
		}
		if e.Kind == event.KindSpawn {
			spawns++
			if bytes.Contains(e.Payload, []byte(`"message"`)) {
				t.Errorf("%s: a 1.0.0 spawn payload has no message", e.ID)
			}
		}
	}
	if spawns == 0 {
		t.Fatal("no spawn events in the 1.0.0 stream")
	}
	root, err := lineage.Build(evs)
	if err != nil {
		t.Fatal(err)
	}
	if root.Kind != event.KindRun || root.ID != "r-solo" || root.Status != event.StatusOK {
		t.Fatalf("root = %+v", root)
	}
	want := map[event.Kind]int{event.KindRun: 2, event.KindPlay: 2, event.KindTask: 2, event.KindSpawn: 1}
	if got := root.Count(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Count = %v, want %v", got, want)
	}
	// run > play > task > spawn > run > play > task
	if d := root.Depth(); d != 6 {
		t.Fatalf("Depth = %d, want 6", d)
	}
}

func TestTypedDecoders(t *testing.T) {
	for _, e := range loadStreams(t) {
		var err error
		switch e.Kind {
		case event.KindPlan:
			_, err = e.Plan()
		case event.KindStage:
			_, err = e.Stage()
		case event.KindRun:
			_, err = e.Run()
		case event.KindPlay:
			_, err = e.Play()
		case event.KindTask:
			_, err = e.Task()
		case event.KindSpawn:
			var sp event.SpawnPayload
			sp, err = e.Spawn()
			if err == nil && sp.ChildRunID == "" {
				t.Errorf("%s: empty child_run_id", e.ID)
			}
		}
		if err != nil {
			t.Errorf("%s: %v", e.ID, err)
		}
		// The wrong decoder refuses.
		if e.Kind != event.KindPlan {
			if _, err := e.Plan(); err == nil {
				t.Errorf("%s: Plan() accepted a %s event", e.ID, e.Kind)
			}
		}
	}
}

func validRun() event.Envelope {
	e := event.Envelope{
		SchemaVersion: "1.0.0", ID: "e1", Seq: 1, NodeID: "r1", ParentID: "st1",
		RunID: "r1", RootRunID: "r1", Timestamp: ts("2026-11-14T09:00:00Z"), Status: event.StatusRunning,
	}
	if err := e.SetPayload(event.RunPayload{Playbook: "site.yml", Target: event.TargetContainer}); err != nil {
		panic(err)
	}
	return e
}

// A root run started outside an orchestrator (a provider run on its own)
// has no parent_id.
func TestValidateRootRunWithoutParent(t *testing.T) {
	e := validRun()
	e.ParentID = ""
	if err := e.Validate(); err != nil {
		t.Fatalf("root run without parent_id: %v", err)
	}
}

// Validate accepts exactly the envelope versions this package knows: 1.0.0
// streams written before the spawn message existed, and 1.1.0.
func TestValidateSchemaVersion(t *testing.T) {
	if event.SchemaVersion != "1.1.0" {
		t.Fatalf("SchemaVersion = %q, want 1.1.0", event.SchemaVersion)
	}
	cases := []struct {
		version string
		ok      bool
	}{
		{"1.0.0", true},
		{"1.1.0", true},
		{"1.2.0", false},
		{"1.0.1", false},
		{"2.0.0", false},
		{"0.9.0", false},
		{"", false},
		{"1.1", false},
		{"1", false},
		{"v1.1.0", false},
		{" 1.1.0", false},
	}
	for _, c := range cases {
		t.Run("v="+c.version, func(t *testing.T) {
			e := validRun()
			e.SchemaVersion = c.version
			err := e.Validate()
			switch {
			case c.ok && err != nil:
				t.Fatalf("rejected %q: %v", c.version, err)
			case !c.ok && err == nil:
				t.Fatalf("accepted %q", c.version)
			case !c.ok:
				msg := err.Error()
				want := "schema_version " + strconv.Quote(c.version) + " is not supported (want one of 1.0.0, 1.1.0)"
				if !strings.Contains(msg, want) {
					t.Fatalf("error %q does not contain %q", msg, want)
				}
			}
		})
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*event.Envelope)
		want string
	}{
		{"version 2", func(e *event.Envelope) { e.SchemaVersion = "2.0.0" }, "not supported"},
		{"no id", func(e *event.Envelope) { e.ID = "" }, "id is empty"},
		{"unknown kind", func(e *event.Envelope) { e.Kind = "job" }, "unknown kind"},
		{"unknown status", func(e *event.Envelope) { e.Status = "done" }, "unknown status"},
		{"no node", func(e *event.Envelope) { e.NodeID = "" }, "node_id is empty"},
		{"no timestamp", func(e *event.Envelope) { e.Timestamp = time.Time{} }, "timestamp is missing"},
		{"ended before started", func(e *event.Envelope) {
			e.StartedAt, e.EndedAt = tp("2026-11-14T09:00:02Z"), tp("2026-11-14T09:00:01Z")
		}, "ended_at is before"},
		{"play without parent", func(e *event.Envelope) {
			e.NodeID, e.ParentID = "pl1", ""
			_ = e.SetPayload(event.PlayPayload{Name: "p", Pattern: "all"})
		}, "parent_id is required"},
		{"child run without parent", func(e *event.Envelope) {
			e.ParentID, e.ParentRunID = "", "r0"
			e.RootRunID = "r0"
			_ = e.SetPayload(event.RunPayload{Playbook: "c.yml", Target: event.TargetLocal, Depth: 1})
		}, "parent_id is required"},
		{"no run id", func(e *event.Envelope) { e.RunID = "" }, "run_id is required"},
		{"root mismatch", func(e *event.Envelope) { e.RootRunID = "other" }, "root_run_id == run_id"},
		{"node not run id", func(e *event.Envelope) { e.NodeID = "x" }, "must equal its run_id"},
		{"unknown payload field", func(e *event.Envelope) {
			e.Payload = json.RawMessage(`{"playbook":"a.yml","target":"local","depth":0,"bogus":1}`)
		}, "unknown field"},
		{"bad target", func(e *event.Envelope) {
			e.Payload = json.RawMessage(`{"playbook":"a.yml","target":"k8s","depth":0}`)
		}, "unknown target"},
		{"depth without parent run", func(e *event.Envelope) {
			e.Payload = json.RawMessage(`{"playbook":"a.yml","target":"local","depth":1}`)
		}, "does not match parent_run_id"},
		{"empty payload", func(e *event.Envelope) { e.Payload = nil }, "empty payload"},
		{"stage with run lineage", func(e *event.Envelope) {
			e.NodeID = "st2"
			_ = e.SetPayload(event.StagePayload{Name: "s", Runs: []string{}})
		}, "carries no run lineage"},
		{"plan with parent", func(e *event.Envelope) {
			e.RunID, e.RootRunID = "", ""
			_ = e.SetPayload(event.PlanPayload{Name: "p", Stages: []string{}})
		}, "a plan has no parent_id"},
		{"spawn of itself", func(e *event.Envelope) {
			e.NodeID = "sp1"
			_ = e.SetPayload(event.SpawnPayload{ChildRunID: "r1", Playbook: "c.yml", Depth: 1, Budget: 1})
		}, "equals the spawning run_id"},
		{"spawn too deep", func(e *event.Envelope) {
			e.NodeID = "sp1"
			_ = e.SetPayload(event.SpawnPayload{ChildRunID: "c1", Playbook: "c.yml", Depth: 3, MaxDepth: 2, Budget: 1})
		}, "exceeds max_depth"},
		{"ok spawn with budget 0", func(e *event.Envelope) {
			e.NodeID, e.Status = "sp1", event.StatusOK
			_ = e.SetPayload(event.SpawnPayload{ChildRunID: "c1", Playbook: "c.yml", Depth: 1, Budget: 0})
		}, "budget 0 is below 1"},
		{"pending spawn of itself", func(e *event.Envelope) {
			e.NodeID, e.Status = "sp1", event.StatusPending
			_ = e.SetPayload(event.SpawnPayload{ChildRunID: "r1", Playbook: "c.yml", Depth: 1, Budget: 1})
		}, "equals the spawning run_id"},
		{"bad host status", func(e *event.Envelope) {
			e.NodeID = "t1"
			_ = e.SetPayload(event.TaskPayload{Name: "t", Action: "a", Hosts: []event.HostResult{{Host: "h", Status: "meh"}}})
		}, "unknown status"},
	}
	if err := validRun().Validate(); err != nil {
		t.Fatalf("baseline invalid: %v", err)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := validRun()
			c.mut(&e)
			err := e.Validate()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error containing %q", err, c.want)
			}
		})
	}
}

func TestEnums(t *testing.T) {
	if !event.StatusFailed.Terminal() || event.StatusRunning.Terminal() || event.StatusPending.Terminal() {
		t.Error("Terminal")
	}
	if len(event.Kind("").Enum()) != 6 || len(event.Status("").Enum()) != 7 || len(event.TargetKind("").Enum()) != 3 {
		t.Error("Enum sizes")
	}
	for _, k := range event.Kinds() {
		if p := event.NewPayload(k); p == nil || p.Kind() != k {
			t.Errorf("NewPayload(%s)", k)
		}
	}
	if event.NewPayload("nope") != nil {
		t.Error("NewPayload(unknown)")
	}
}

// A failed spawn records a rejection, so the conditions that caused it
// (self-spawn, too deep, budget exhausted) are allowed on it.
func TestValidateRejectedSpawn(t *testing.T) {
	cases := []struct {
		name string
		p    event.SpawnPayload
	}{
		{"self-spawn", event.SpawnPayload{ChildRunID: "r1", Playbook: "c.yml", Depth: 1, Budget: 1,
			Message: "rejected: child_run_id 'r1' equals this run's tfansible_run_id"}},
		{"too deep", event.SpawnPayload{ChildRunID: "c1", Playbook: "c.yml", Depth: 3, MaxDepth: 2, Budget: 1,
			Message: "rejected: child depth 3 exceeds tfansible_max_depth 2"}},
		{"budget exhausted", event.SpawnPayload{ChildRunID: "c1", Playbook: "c.yml", Depth: 1, MaxDepth: 3, Budget: 0,
			Message: "rejected: budget exhausted (tfansible_budget 0)"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := validRun()
			e.NodeID, e.ParentID, e.Status = "r1/spawn/"+c.p.ChildRunID, "t1", event.StatusFailed
			if err := e.SetPayload(c.p); err != nil {
				t.Fatal(err)
			}
			if err := e.Validate(); err != nil {
				t.Fatalf("rejected spawn: %v", err)
			}
			got, err := e.Spawn()
			if err != nil || got != c.p {
				t.Fatalf("Spawn() = %+v, %v; want %+v", got, err, c.p)
			}
		})
	}
}
