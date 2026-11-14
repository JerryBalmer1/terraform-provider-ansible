package events

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/lineage"
)

// schemaBaseURL is the $id prefix of the committed schema/ files
// (sdk/internal/schemagen.BaseURL, which this module cannot import).
const schemaBaseURL = "https://raw.githubusercontent.com/JerryBalmer1/terraform-provider-ansible/main/schema/"

// envelopeSchema compiles schema/event.envelope.schema.json with every
// payload schema it references.
func envelopeSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "schema", "*.schema.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no schema files: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if err := c.AddResource(schemaBaseURL+filepath.Base(f), doc); err != nil {
			t.Fatal(err)
		}
	}
	s, err := c.Compile(schemaBaseURL + "event.envelope.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// checkEnvelope validates e with Envelope.Validate and, marshalled, against
// the JSON Schema.
func checkEnvelope(t *testing.T, s *jsonschema.Schema, e event.Envelope) {
	t.Helper()
	if err := e.Validate(); err != nil {
		t.Errorf("seq %d: %v", e.Seq, err)
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(inst); err != nil {
		t.Errorf("seq %d (%s): %v\n%s", e.Seq, e.Kind, err, b)
	}
}

// jobEventsDir reads artifacts/<ident>/job_events, sorted by counter.
func jobEventsDir(t *testing.T, dir string) []Event {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []Event
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var ev Event
		if err := json.Unmarshal(b, &ev); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		out = append(out, ev)
	}
	slices.SortFunc(out, func(a, b Event) int { return a.Counter - b.Counter })
	return out
}

func mapAll(t *testing.T, info RunInfo, evs []Event, final event.Status, rc int) []event.Envelope {
	t.Helper()
	m := NewMapper(info)
	m.Msg = func(res json.RawMessage) string {
		var r struct {
			Msg string `json:"msg"`
		}
		_ = json.Unmarshal(res, &r)
		return r.Msg
	}
	var out []event.Envelope
	for _, ev := range evs {
		got, err := m.Event(ev)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got...)
	}
	tail, err := m.Finish(final, &rc, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return append(out, tail...)
}

func rootInfo(id string) RunInfo {
	return RunInfo{RunID: id, RootRunID: id, Run: event.RunPayload{Playbook: "site.yml", Target: event.TargetContainer}}
}

// TestMapperFixtures maps every captured job_events fixture, validates each
// envelope against Envelope.Validate and schema/, and builds a tree rooted at
// the run.
func TestMapperFixtures(t *testing.T) {
	s := envelopeSchema(t)
	fixtures := map[string]func(*testing.T) []Event{
		"worker-basic":     func(t *testing.T) []Event { return goldenEvents(t, "basic") },
		"worker-secrets":   func(t *testing.T) []Event { return goldenEvents(t, "secrets") },
		"processed-basic":  func(t *testing.T) []Event { return jobEventsDir(t, "../testdata/basic/processed/job_events") },
		"lineage-ok":       func(t *testing.T) []Event { return jobEventsDir(t, "../../lineage/testdata/ok/job_events") },
		"lineage-failed":   func(t *testing.T) []Event { return jobEventsDir(t, "../../lineage/testdata/failed/job_events") },
		"processed-secret": func(t *testing.T) []Event { return jobEventsDir(t, "../testdata/secrets/processed/job_events") },
	}
	for name, load := range fixtures {
		t.Run(name, func(t *testing.T) {
			evs := load(t)
			if len(evs) == 0 {
				t.Fatal("no events")
			}
			envs := mapAll(t, rootInfo("r1"), evs, event.StatusOK, 0)
			for i, e := range envs {
				if e.Seq != int64(i) {
					t.Fatalf("seq %d at %d", e.Seq, i)
				}
				checkEnvelope(t, s, e)
			}
			root, err := lineage.Build(envs)
			if err != nil {
				t.Fatal(err)
			}
			if root.Kind != event.KindRun || root.ID != "r1" || root.Status != event.StatusOK {
				t.Fatalf("root %s %q %s", root.Kind, root.ID, root.Status)
			}
			if c := root.Count(); c[event.KindPlay] == 0 || c[event.KindTask] == 0 {
				t.Fatalf("counts %v", c)
			}
			_ = root.Walk(func(n *lineage.Node, _ int, _ []*lineage.Node) error {
				if !n.Status.Terminal() {
					t.Errorf("%s %q left %s", n.Kind, n.ID, n.Status)
				}
				return nil
			})
		})
	}
}

// TestMapperFailedRun checks the mapping in detail on the failed fixture:
// h1 skipped and h2 failed "fail on h2", and the recap lands in the run.
func TestMapperFailedRun(t *testing.T) {
	evs := jobEventsDir(t, "../../lineage/testdata/failed/job_events")
	envs := mapAll(t, rootInfo("r1"), evs, event.StatusFailed, 2)

	first := envs[0]
	if first.Kind != event.KindRun || first.Status != event.StatusRunning || first.ParentID != "" {
		t.Fatalf("first envelope %+v", first)
	}
	var failedTask *event.TaskPayload
	for _, e := range envs {
		if e.Kind != event.KindTask || !e.Status.Terminal() {
			continue
		}
		p, err := e.Task()
		if err != nil {
			t.Fatal(err)
		}
		if p.Name == "fail on h2" {
			if e.Status != event.StatusFailed {
				t.Fatalf("fail on h2: status %s", e.Status)
			}
			failedTask = &p
		}
		if p.Name == "change something" {
			for _, h := range p.Hosts {
				if !h.Changed || h.Status != event.StatusOK {
					t.Fatalf("change something: %+v", h)
				}
			}
		}
	}
	if failedTask == nil {
		t.Fatal("no terminal envelope for task 'fail on h2'")
	}
	want := map[string]event.Status{"h1": event.StatusSkipped, "h2": event.StatusFailed}
	for _, h := range failedTask.Hosts {
		if want[h.Host] != h.Status {
			t.Fatalf("host %s: %s", h.Host, h.Status)
		}
		if h.Host == "h2" && h.Msg == "" {
			t.Fatal("h2 has no failure message")
		}
	}

	last := envs[len(envs)-1]
	if last.Kind != event.KindRun || last.Status != event.StatusFailed || last.EndedAt == nil {
		t.Fatalf("last envelope %+v", last)
	}
	rp, err := last.Run()
	if err != nil {
		t.Fatal(err)
	}
	if rp.RC == nil || *rp.RC != 2 {
		t.Fatalf("rc %v", rp.RC)
	}
	if rp.Stats["h2"].Failed != 1 || !slices.Equal(rp.FailedHosts, []string{"h2"}) {
		t.Fatalf("stats %+v failed %v", rp.Stats, rp.FailedHosts)
	}
}

// TestMapperChildRunLineage: lineage fields reach every envelope, and a
// child run's envelopes stay valid.
func TestMapperChildRunLineage(t *testing.T) {
	s := envelopeSchema(t)
	info := RunInfo{
		RunID: "c1", ParentRunID: "r1", RootRunID: "r1", ParentID: "r1/spawn/c1",
		Run: event.RunPayload{Playbook: "child.yml", Target: event.TargetLocal, Depth: 1, MaxDepth: 2, Budget: 1},
	}
	envs := mapAll(t, info, jobEventsDir(t, "../../lineage/testdata/ok/job_events"), event.StatusOK, 0)
	for _, e := range envs {
		checkEnvelope(t, s, e)
		if e.RunID != "c1" || e.ParentRunID != "r1" || e.RootRunID != "r1" {
			t.Fatalf("lineage %q %q %q", e.RunID, e.ParentRunID, e.RootRunID)
		}
	}
}

// TestMapperCancelledMidTask: an open task and play end with the run's
// status.
func TestMapperCancelledMidTask(t *testing.T) {
	evs := jobEventsDir(t, "../../lineage/testdata/ok/job_events")
	cut := slices.IndexFunc(evs, func(e Event) bool { return e.Event == PlaybookOnTaskStart })
	envs := mapAll(t, rootInfo("r1"), evs[:cut+1], event.StatusCancelled, 1)
	root, err := lineage.Build(envs)
	if err != nil {
		t.Fatal(err)
	}
	_ = root.Walk(func(n *lineage.Node, _ int, _ []*lineage.Node) error {
		if n.Status != event.StatusCancelled {
			t.Errorf("%s %q: %s", n.Kind, n.ID, n.Status)
		}
		return nil
	})
}
