package events_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/lineage"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/events"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
	sdklineage "github.com/JerryBalmer1/terraform-provider-ansible/sdk/lineage"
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

// workerEvents returns the job events of a captured worker stream (lines
// with an "event" key, keepalives excluded). Same as goldenEvents in
// eventdata_test.go, which this external test package cannot reach.
func workerEvents(t *testing.T, scenario string) []events.Event {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", scenario, "worker.bin"))
	if err != nil {
		t.Fatal(err)
	}
	var out []events.Event
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var probe map[string]json.RawMessage
		if json.Unmarshal(sc.Bytes(), &probe) != nil {
			continue // base64 payload
		}
		if _, ok := probe["event"]; !ok {
			continue
		}
		var ev events.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// jobEventsDir reads artifacts/<ident>/job_events, sorted by counter.
func jobEventsDir(t *testing.T, dir string) []events.Event {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []events.Event
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var ev events.Event
		if err := json.Unmarshal(b, &ev); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		out = append(out, ev)
	}
	slices.SortFunc(out, func(a, b events.Event) int { return a.Counter - b.Counter })
	return out
}

func mapAll(t *testing.T, info events.RunInfo, evs []events.Event, final event.Status, rc int) []event.Envelope {
	t.Helper()
	m := events.NewMapper(info)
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

func rootInfo(id string) events.RunInfo {
	return events.RunInfo{RunID: id, RootRunID: id, Run: event.RunPayload{Playbook: "site.yml", Target: event.TargetContainer}}
}

// TestMapperFixtures maps every captured job_events fixture, validates each
// envelope against Envelope.Validate and schema/, and builds a tree rooted at
// the run.
func TestMapperFixtures(t *testing.T) {
	s := envelopeSchema(t)
	fixtures := map[string]func(*testing.T) []events.Event{
		"worker-basic":     func(t *testing.T) []events.Event { return workerEvents(t, "basic") },
		"worker-secrets":   func(t *testing.T) []events.Event { return workerEvents(t, "secrets") },
		"processed-basic":  func(t *testing.T) []events.Event { return jobEventsDir(t, "../testdata/basic/processed/job_events") },
		"lineage-ok":       func(t *testing.T) []events.Event { return jobEventsDir(t, "../../lineage/testdata/ok/job_events") },
		"lineage-failed":   func(t *testing.T) []events.Event { return jobEventsDir(t, "../../lineage/testdata/failed/job_events") },
		"processed-secret": func(t *testing.T) []events.Event { return jobEventsDir(t, "../testdata/secrets/processed/job_events") },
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
			root, err := sdklineage.Build(envs)
			if err != nil {
				t.Fatal(err)
			}
			if root.Kind != event.KindRun || root.ID != "r1" || root.Status != event.StatusOK {
				t.Fatalf("root %s %q %s", root.Kind, root.ID, root.Status)
			}
			if c := root.Count(); c[event.KindPlay] == 0 || c[event.KindTask] == 0 {
				t.Fatalf("counts %v", c)
			}
			_ = root.Walk(func(n *sdklineage.Node, _ int, _ []*sdklineage.Node) error {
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
	info := events.RunInfo{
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
	cut := slices.IndexFunc(evs, func(e events.Event) bool { return e.Event == events.PlaybookOnTaskStart })
	envs := mapAll(t, rootInfo("r1"), evs[:cut+1], event.StatusCancelled, 1)
	root, err := sdklineage.Build(envs)
	if err != nil {
		t.Fatal(err)
	}
	_ = root.Walk(func(n *sdklineage.Node, _ int, _ []*sdklineage.Node) error {
		if n.Status != event.StatusCancelled {
			t.Errorf("%s %q: %s", n.Kind, n.ID, n.Status)
		}
		return nil
	})
}

// spawnEvents synthesizes the job events a run that spawned recs would
// produce: one play, one task per spawn record (its task_uuid, name and
// action), and a runner_on_ok whose res carries the record's
// tfansible_spawn, as tfansible.harness.spawn returns it.
func spawnEvents(t *testing.T, recs []lineage.SpawnRecord) []events.Event {
	t.Helper()
	counter := 0
	mk := func(name string, data map[string]any) events.Event {
		counter++
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		created := time.Date(2026, 11, 5, 2, 44, 17+counter, 0, time.UTC).Format("2006-01-02T15:04:05.999999")
		return events.Event{Counter: counter, Event: name, Created: created, EventData: b}
	}
	play := recs[0].PlayUUID
	evs := []events.Event{
		mk(events.PlaybookOnStart, map[string]any{"playbook": "site.yml"}),
		mk(events.PlaybookOnPlayStart, map[string]any{"play": "all", "play_uuid": play, "play_pattern": "all", "name": "all", "pattern": "all", "uuid": play}),
	}
	for _, r := range recs {
		ctx := map[string]any{"play_uuid": play, "task": r.Task, "task_uuid": r.TaskUUID, "task_action": r.TaskAction}
		start := map[string]any{"name": r.Task, "uuid": r.TaskUUID}
		ok := map[string]any{"host": r.Host, "res": map[string]any{"changed": true, events.SpawnResultKey: r.Payload()}}
		for k, v := range ctx {
			start[k], ok[k] = v, v
		}
		evs = append(evs, mk(events.PlaybookOnTaskStart, start), mk(events.RunnerOnOK, ok))
	}
	return append(evs, mk(events.PlaybookOnStats, map[string]any{"ok": map[string]int{"h1": len(recs)}}))
}

type spawnKey struct {
	ID, Name, RunID string
	Status          event.Status
}

func spawnNodes(root *sdklineage.Node) map[string]spawnKey {
	out := map[string]spawnKey{}
	_ = root.Walk(func(n *sdklineage.Node, _ int, _ []*sdklineage.Node) error {
		if n.Kind == event.KindSpawn {
			out[n.ID] = spawnKey{n.ID, n.Name, n.RunID, n.Status}
		}
		return nil
	})
	return out
}

// TestLiveSpawnsMatchRunTree builds the live tree (job events -> Mapper ->
// sdk/lineage.Build) and the after-the-fact tree (lineage.json ->
// lineage.ReadTree -> RunTree.Node) from the same fixture and checks that
// every spawn has the same node id, name, run id and status in both, that
// the live spawn hangs under its spawning task, and that its payload equals
// SpawnRecord.Payload.
func TestLiveSpawnsMatchRunTree(t *testing.T) {
	tree, extras, err := lineage.ReadTree(filepath.Join("..", "..", "lineage", "testdata", "tree", "spawned"), "root")
	if err != nil {
		t.Fatal(err)
	}
	recs := extras["root"].Spawns
	if len(recs) < 2 {
		t.Fatalf("fixture has %d spawn records", len(recs))
	}
	after := tree.Node(extras)

	m := events.NewMapper(events.RunInfo{RunID: "root", RootRunID: "root", Run: event.RunPayload{
		Playbook: "site.yml", Target: event.TargetContainer, MaxDepth: 3, Budget: 4,
	}})
	m.SpawnNodeID = lineage.SpawnNodeID
	var envs []event.Envelope
	for _, ev := range spawnEvents(t, recs) {
		got, err := m.Event(ev)
		if err != nil {
			t.Fatal(err)
		}
		envs = append(envs, got...)
	}
	tail, err := m.Finish(event.StatusOK, nil, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	envs = append(envs, tail...)
	s := envelopeSchema(t)
	for _, e := range envs {
		checkEnvelope(t, s, e)
	}
	live, err := sdklineage.Build(envs)
	if err != nil {
		t.Fatal(err)
	}

	liveSpawns, afterSpawns := spawnNodes(live), spawnNodes(after)
	if len(liveSpawns) != len(recs) || !reflect.DeepEqual(liveSpawns, afterSpawns) {
		t.Fatalf("spawn nodes differ:\nlive  %v\nafter %v", liveSpawns, afterSpawns)
	}
	for _, r := range recs {
		id := lineage.SpawnNodeID("root", r.ChildRunID)
		if id != events.DefaultSpawnNodeID("root", r.ChildRunID) {
			t.Fatalf("id formulas differ: %q", id)
		}
		path := live.Path(id)
		if len(path) < 2 || path[len(path)-2].Kind != event.KindTask || path[len(path)-2].ID != r.TaskUUID {
			t.Fatalf("live spawn %s is not under task %s: %v", id, r.TaskUUID, path)
		}
		if p := after.Path(id); len(p) < 2 || p[len(p)-2].Kind != event.KindRun || p[len(p)-2].ID != "root" {
			t.Fatalf("after-the-fact spawn %s is not under run root", id)
		}
		var env *event.Envelope
		for i := range envs {
			if envs[i].NodeID == id {
				env = &envs[i]
			}
		}
		if env == nil {
			t.Fatalf("no envelope for %s", id)
		}
		got, err := env.Spawn()
		if err != nil {
			t.Fatal(err)
		}
		if got != r.Payload() {
			t.Fatalf("payload %+v, want %+v", got, r.Payload())
		}
	}
}

// TestMapperSpawnResults covers the result shapes the plugin accepts (looped
// results, ints as strings, repeats) and the ones that cannot make a valid
// envelope.
func TestMapperSpawnResults(t *testing.T) {
	sp := func(id string, depth, maxDepth, budget any) map[string]any {
		return map[string]any{events.SpawnResultKey: map[string]any{
			"child_run_id": id, "playbook": id + ".yml", "depth": depth, "max_depth": maxDepth, "budget": budget,
		}}
	}
	res := map[string]any{
		"changed": true,
		"results": []any{
			sp("c1", 1, 2, 1),
			sp("c2", "1", "2", "2"), // templated ints arrive as strings
			sp("c1", 1, 2, 1),       // repeat: one spawn per child
			sp("c3", 1, 2, 0),       // budget 0: invalid
			sp("r1", 1, 2, 1),       // the run itself: invalid
			sp("c4", 3, 2, 1),       // deeper than max_depth: invalid
			map[string]any{"msg": "no spawn here"},
			sp("", 1, 2, 1), // no child id: not a spawn
		},
	}
	resB, _ := json.Marshal(res)
	ctx := `"play_uuid":"p1","task_uuid":"t1","task":"spawn","task_action":"tfansible.harness.spawn"`
	evs := []events.Event{
		{Counter: 1, Event: events.PlaybookOnPlayStart, EventData: json.RawMessage(`{"play_uuid":"p1","name":"all","pattern":"all"}`)},
		{Counter: 2, Event: events.PlaybookOnTaskStart, EventData: json.RawMessage(`{` + ctx + `,"name":"spawn"}`)},
		{Counter: 3, Event: events.RunnerOnOK, EventData: json.RawMessage(`{` + ctx + `,"host":"h1","res":` + string(resB) + `}`)},
		// A second host reporting the same spawn adds nothing.
		{Counter: 4, Event: events.RunnerOnOK, EventData: json.RawMessage(`{` + ctx + `,"host":"h2","res":` + string(resB) + `}`)},
	}
	m := events.NewMapper(rootInfo("r1"))
	var envs []event.Envelope
	for _, ev := range evs {
		got, err := m.Event(ev)
		if err != nil {
			t.Fatal(err)
		}
		envs = append(envs, got...)
	}
	tail, err := m.Finish(event.StatusOK, nil, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	envs = append(envs, tail...)
	s := envelopeSchema(t)
	var spawned []string
	for i, e := range envs {
		if e.Seq != int64(i) {
			t.Fatalf("seq %d at %d", e.Seq, i)
		}
		checkEnvelope(t, s, e)
		if e.Kind == event.KindSpawn {
			if e.ParentID != "t1" || e.RunID != "r1" {
				t.Fatalf("spawn %s parent %q run %q", e.NodeID, e.ParentID, e.RunID)
			}
			spawned = append(spawned, e.NodeID)
		}
	}
	if want := []string{"r1/spawn/c1", "r1/spawn/c2"}; !slices.Equal(spawned, want) {
		t.Fatalf("spawned %v, want %v", spawned, want)
	}
	if m.Dropped != 6 { // c3, r1, c4 on each of the two hosts
		t.Fatalf("dropped %d, want 6", m.Dropped)
	}
	if _, err := sdklineage.Build(envs); err != nil {
		t.Fatal(err)
	}
}
