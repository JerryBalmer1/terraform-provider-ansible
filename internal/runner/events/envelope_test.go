package events_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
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
// action), and the result tfansible.harness.spawn returns for it: a
// runner_on_ok carrying {..., status ok, request} for an accepted record, a
// runner_on_failed carrying {failed, msg, tfansible_spawn{..., status
// failed, message}} (with ignore_errors) for a rejected one.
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
	record := func(r lineage.SpawnRecord) map[string]any {
		sp := map[string]any{
			"child_run_id": r.ChildRunID, "playbook": r.Playbook, "depth": r.Depth, "max_depth": r.MaxDepth, "budget": r.Budget,
		}
		if r.Rejected() {
			sp["status"], sp["message"] = lineage.SpawnStatusFailed, r.Message
			return map[string]any{"failed": true, "changed": false, "msg": r.Message, events.SpawnResultKey: sp}
		}
		sp["status"] = lineage.SpawnStatusOK
		sp["request"] = map[string]any{"child_run_id": r.ChildRunID, "parent_run_id": "root", "root_run_id": "root",
			"playbook": r.Playbook, "limit": "", "extra_vars": map[string]any{}, "depth": r.Depth, "max_depth": r.MaxDepth, "budget": r.Budget}
		return map[string]any{"changed": true, events.SpawnResultKey: sp}
	}
	play := recs[0].PlayUUID
	evs := []events.Event{
		mk(events.PlaybookOnStart, map[string]any{"playbook": "site.yml"}),
		mk(events.PlaybookOnPlayStart, map[string]any{"play": "all", "play_uuid": play, "play_pattern": "all", "name": "all", "pattern": "all", "uuid": play}),
	}
	for _, r := range recs {
		ctx := map[string]any{"play_uuid": play, "task": r.Task, "task_uuid": r.TaskUUID, "task_action": r.TaskAction}
		start := map[string]any{"name": r.Task, "uuid": r.TaskUUID}
		res := map[string]any{"host": r.Host, "res": record(r)}
		name := events.RunnerOnOK
		if r.Rejected() {
			name = events.RunnerOnFailed
			res["ignore_errors"] = true
		}
		for k, v := range ctx {
			start[k], res[k] = v, v
		}
		evs = append(evs, mk(events.PlaybookOnTaskStart, start), mk(name, res))
	}
	return append(evs, mk(events.PlaybookOnStats, map[string]any{"ok": map[string]int{"h1": len(recs)}}))
}

// loopedSpawnEvents is one looped spawn task holding every record as an
// item. Ansible ends a loop with runner_on_failed when any item failed, so
// the accepted items arrive in a failed event too.
func loopedSpawnEvents(t *testing.T, recs []lineage.SpawnRecord) []events.Event {
	t.Helper()
	items := make([]any, 0, len(recs))
	failed := false
	for _, r := range recs {
		sp := map[string]any{
			"child_run_id": r.ChildRunID, "playbook": r.Playbook, "depth": r.Depth, "max_depth": r.MaxDepth, "budget": r.Budget,
			"status": lineage.SpawnStatusOK,
		}
		item := map[string]any{"changed": true, events.SpawnResultKey: sp}
		if r.Rejected() {
			sp["status"], sp["message"] = lineage.SpawnStatusFailed, r.Message
			item = map[string]any{"failed": true, "msg": r.Message, events.SpawnResultKey: sp}
			failed = true
		}
		items = append(items, item)
	}
	name := events.RunnerOnOK
	if failed {
		name = events.RunnerOnFailed
	}
	ctx := `"play_uuid":"p1","task_uuid":"loop","task":"spawn loop","task_action":"tfansible.harness.spawn"`
	res, _ := json.Marshal(map[string]any{"failed": failed, "results": items})
	return []events.Event{
		{Counter: 1, Event: events.PlaybookOnStart, EventData: json.RawMessage(`{"playbook":"site.yml"}`)},
		{Counter: 2, Event: events.PlaybookOnPlayStart, EventData: json.RawMessage(`{"play_uuid":"p1","name":"all","pattern":"all"}`)},
		{Counter: 3, Event: events.PlaybookOnTaskStart, EventData: json.RawMessage(`{` + ctx + `,"name":"spawn loop"}`)},
		{Counter: 4, Event: name, EventData: json.RawMessage(`{` + ctx + `,"host":"h1","res":` + string(res) + `}`)},
	}
}

type spawnKey struct {
	ID, Name, RunID string
	Status          event.Status
}

// spawnNodes lists the spawn nodes of a tree in walk order.
func spawnNodes(root *sdklineage.Node) []spawnKey {
	var out []spawnKey
	_ = root.Walk(func(n *sdklineage.Node, _ int, _ []*sdklineage.Node) error {
		if n.Kind == event.KindSpawn {
			out = append(out, spawnKey{n.ID, n.Name, n.RunID, n.Status})
		}
		return nil
	})
	return out
}

// mapSpawnRun maps evs for the root run of the spawned fixture, checks every
// envelope against Validate and the JSON Schema, and returns them.
func mapSpawnRun(t *testing.T, evs []events.Event) []event.Envelope {
	t.Helper()
	m := events.NewMapper(events.RunInfo{RunID: "root", RootRunID: "root", Run: event.RunPayload{
		Playbook: "site.yml", Target: event.TargetContainer, MaxDepth: 3, Budget: 4,
	}})
	m.SpawnNodeID = lineage.SpawnNodeID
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
	if m.Dropped != 0 {
		t.Fatalf("mapper dropped %d spawn records", m.Dropped)
	}
	s := envelopeSchema(t)
	for _, e := range envs {
		checkEnvelope(t, s, e)
	}
	return envs
}

// lastSpawnEnvelope is the highest-seq envelope for node id.
func lastSpawnEnvelope(t *testing.T, envs []event.Envelope, id string) event.Envelope {
	t.Helper()
	var env *event.Envelope
	for i := range envs {
		if envs[i].NodeID == id && (env == nil || envs[i].Seq > env.Seq) {
			env = &envs[i]
		}
	}
	if env == nil {
		t.Fatalf("no envelope for %s", id)
	}
	return *env
}

// matchSpawnTrees checks that the live tree (envs -> sdk/lineage.Build) and
// the after-the-fact tree (ReadTree -> RunTree.Node over artifactsRoot) list
// the same spawn nodes in the same order (id, name, run id, status), that
// every record of the root run has one, hung under its task live and under
// the run after the fact, and that its latest envelope's payload equals
// SpawnRecord.Payload.
func matchSpawnTrees(t *testing.T, artifactsRoot string, envs []event.Envelope, underTask bool) {
	t.Helper()
	tree, extras, err := lineage.ReadTree(artifactsRoot, "root")
	if err != nil {
		t.Fatal(err)
	}
	recs := extras["root"].Spawns
	after := tree.Node(extras)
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
		if len(path) < 2 || path[len(path)-2].Kind != event.KindTask || (underTask && path[len(path)-2].ID != r.TaskUUID) {
			t.Fatalf("live spawn %s is not under task %s: %v", id, r.TaskUUID, path)
		}
		ap := after.Path(id)
		if len(ap) < 2 || ap[len(ap)-2].Kind != event.KindRun || ap[len(ap)-2].ID != "root" {
			t.Fatalf("after-the-fact spawn %s is not under run root", id)
		}
		if n := ap[len(ap)-1]; r.Rejected() && len(n.Children) != 0 {
			t.Fatalf("rejected spawn %s has a child run", id)
		}
		got, err := lastSpawnEnvelope(t, envs, id).Spawn()
		if err != nil {
			t.Fatal(err)
		}
		if got != r.Payload() {
			t.Fatalf("payload %+v, want %+v", got, r.Payload())
		}
	}
}

// spawnedFixture is internal/lineage/testdata/tree/spawned: root spawned a
// and lost (accepted) and had a self-spawn, a too-deep spawn and a
// budget-exhausted spawn rejected.
var spawnedFixture = filepath.Join("..", "..", "lineage", "testdata", "tree", "spawned")

// TestLiveSpawnsMatchRunTree builds the live tree (job events -> Mapper ->
// sdk/lineage.Build) and the after-the-fact tree (lineage.json ->
// lineage.ReadTree -> RunTree.Node) from the same fixture and checks that
// both list the same spawns, rejected ones included, in the same order with
// the same node id, name, run id and status; that the live spawn hangs under
// its spawning task; and that its payload (message included) equals
// SpawnRecord.Payload.
func TestLiveSpawnsMatchRunTree(t *testing.T) {
	_, extras, err := lineage.ReadTree(spawnedFixture, "root")
	if err != nil {
		t.Fatal(err)
	}
	recs := extras["root"].Spawns
	var rejected int
	for _, r := range recs {
		if r.Rejected() {
			rejected++
		}
	}
	if len(recs) < 5 || rejected < 3 {
		t.Fatalf("fixture has %d spawn records, %d rejected", len(recs), rejected)
	}

	t.Run("task per spawn", func(t *testing.T) {
		matchSpawnTrees(t, spawnedFixture, mapSpawnRun(t, spawnEvents(t, recs)), true)
	})
	t.Run("looped, final event runner_on_failed", func(t *testing.T) {
		matchSpawnTrees(t, spawnedFixture, mapSpawnRun(t, loopedSpawnEvents(t, recs)), false)
	})
}

// TestLiveSpawnsMatchRunTreeAfterRejection: the spawn executor rejects an
// accepted spawn after the run finished. It sets the record to failed in
// lineage.json, drops the child from children, and appends a failed spawn
// envelope with the same node_id (and parent_id) at a higher seq to the run's
// events.jsonl. Both trees still match.
func TestLiveSpawnsMatchRunTreeAfterRejection(t *testing.T) {
	_, extras, err := lineage.ReadTree(spawnedFixture, "root")
	if err != nil {
		t.Fatal(err)
	}
	recs := extras["root"].Spawns
	envs := mapSpawnRun(t, spawnEvents(t, recs))

	// The amended lineage: "a" rejected after the fact, and no run a.
	const msg = "rejected: budget exhausted (root run root has no budget left)"
	raw, err := os.ReadFile(filepath.Join(spawnedFixture, "root", lineage.FileName))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var amended lineage.SpawnRecord
	for i, sp := range doc["spawns"].([]any) {
		if m := sp.(map[string]any); m["child_run_id"] == "a" {
			m["status"], m["message"] = lineage.SpawnStatusFailed, msg
			amended = recs[i]
			amended.Status, amended.Message = lineage.SpawnStatusFailed, msg
		}
	}
	doc["children"] = []string{"lost"}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "root"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(root, "root", lineage.FileName), b, 0o600); err != nil {
		t.Fatal(err)
	}

	// The appended envelope.
	id := lineage.SpawnNodeID("root", "a")
	e := lastSpawnEnvelope(t, envs, id)
	last := envs[len(envs)-1]
	e.Seq = last.Seq + 1
	e.ID = "root:" + strconv.FormatInt(e.Seq, 10)
	e.Status = event.StatusFailed
	e.Timestamp = last.Timestamp.Add(time.Second)
	e.StartedAt, e.EndedAt = &e.Timestamp, &e.Timestamp
	if err := e.SetPayload(amended.Payload()); err != nil {
		t.Fatal(err)
	}
	checkEnvelope(t, envelopeSchema(t), e)
	envs = append(envs, e)

	matchSpawnTrees(t, root, envs, true)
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

// TestMapperRejectedSpawns: a looped spawn task ending runner_on_failed
// still reports its host as failed, emits the accepted item as an ok spawn
// and each rejected item as a failed spawn with its message, and drops a
// record that cannot validate even as a failed spawn.
func TestMapperRejectedSpawns(t *testing.T) {
	rec := func(id, pb string, depth, budget int, status, msg string) map[string]any {
		sp := map[string]any{"child_run_id": id, "playbook": pb, "depth": depth, "max_depth": 2, "budget": budget, "status": status}
		if msg != "" {
			sp["message"] = msg
		}
		return map[string]any{events.SpawnResultKey: sp}
	}
	res, _ := json.Marshal(map[string]any{"failed": true, "msg": "One or more items failed", "results": []any{
		rec("c1", "c1.yml", 1, 2, "ok", ""),
		rec("r1", "again.yml", 1, 2, "failed", "rejected: child_run_id 'r1' equals this run's tfansible_run_id"),
		rec("c2", "c2.yml", 3, 2, "failed", "rejected: child depth 3 exceeds tfansible_max_depth 2"),
		rec("c3", "c3.yml", 1, 0, "failed", "rejected: budget exhausted (tfansible_budget 0)"),
		rec("c4", "", 1, 0, "failed", "rejected: budget exhausted (tfansible_budget 0)"), // no playbook: dropped
		rec("c5", "c5.yml", 1, -1, "failed", "rejected: nonsense"),                       // negative budget: dropped
	}})
	ctx := `"play_uuid":"p1","task_uuid":"t1","task":"spawn","task_action":"tfansible.harness.spawn"`
	evs := []events.Event{
		{Counter: 1, Event: events.PlaybookOnPlayStart, EventData: json.RawMessage(`{"play_uuid":"p1","name":"all","pattern":"all"}`)},
		{Counter: 2, Event: events.PlaybookOnTaskStart, EventData: json.RawMessage(`{` + ctx + `,"name":"spawn"}`)},
		{Counter: 3, Event: events.RunnerOnFailed, EventData: json.RawMessage(`{` + ctx + `,"host":"h1","res":` + string(res) + `}`)},
	}
	m := events.NewMapper(rootInfo("r1"))
	m.Msg = func(json.RawMessage) string { return "boom" }
	var envs []event.Envelope
	for _, ev := range evs {
		got, err := m.Event(ev)
		if err != nil {
			t.Fatal(err)
		}
		envs = append(envs, got...)
	}
	tail, err := m.Finish(event.StatusFailed, nil, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	envs = append(envs, tail...)
	s := envelopeSchema(t)
	var spawns []string
	var task *event.TaskPayload
	for _, e := range envs {
		checkEnvelope(t, s, e)
		switch e.Kind {
		case event.KindSpawn:
			p, err := e.Spawn()
			if err != nil {
				t.Fatal(err)
			}
			spawns = append(spawns, e.NodeID+":"+string(e.Status)+":"+p.Message)
		case event.KindTask:
			if e.Status.Terminal() {
				p, err := e.Task()
				if err != nil {
					t.Fatal(err)
				}
				if e.Status != event.StatusFailed {
					t.Fatalf("task status %s", e.Status)
				}
				task = &p
			}
		}
	}
	want := []string{
		"r1/spawn/c1:ok:",
		"r1/spawn/r1:failed:rejected: child_run_id 'r1' equals this run's tfansible_run_id",
		"r1/spawn/c2:failed:rejected: child depth 3 exceeds tfansible_max_depth 2",
		"r1/spawn/c3:failed:rejected: budget exhausted (tfansible_budget 0)",
	}
	if !slices.Equal(spawns, want) {
		t.Fatalf("spawns\n got %q\nwant %q", spawns, want)
	}
	if m.Dropped != 2 {
		t.Fatalf("dropped %d, want 2", m.Dropped)
	}
	if task == nil || len(task.Hosts) != 1 || task.Hosts[0].Status != event.StatusFailed || task.Hosts[0].Msg != "boom" {
		t.Fatalf("task hosts %+v", task)
	}
	if _, err := sdklineage.Build(envs); err != nil {
		t.Fatal(err)
	}
}

// TestMapperSchemaVersion pins the envelope version the mapper writes: every
// envelope (run start, play, task, accepted and rejected spawn, final run)
// carries schema_version 1.1.0. The literal is deliberate, so a bump of
// event.SchemaVersion has to touch this test.
func TestMapperSchemaVersion(t *testing.T) {
	recs := []lineage.SpawnRecord{
		{ChildRunID: "c1", Playbook: "c1.yml", Depth: 1, MaxDepth: 3, Budget: 4, Status: lineage.SpawnStatusOK,
			Task: "spawn c1", TaskUUID: "t1", TaskAction: "tfansible.harness.spawn", PlayUUID: "p1", Host: "h1"},
		{ChildRunID: "c2", Playbook: "c2.yml", Depth: 1, MaxDepth: 3, Budget: 0, Status: lineage.SpawnStatusFailed,
			Message: "rejected: budget exhausted (tfansible_budget 0)",
			Task:    "spawn c2", TaskUUID: "t2", TaskAction: "tfansible.harness.spawn", PlayUUID: "p1", Host: "h1"},
	}
	envs := mapSpawnRun(t, spawnEvents(t, recs))
	seen := map[string]int{}
	for i, e := range envs {
		if e.SchemaVersion != "1.1.0" {
			t.Errorf("envelope %d (%s %s %s): schema_version %q, want 1.1.0", i, e.Kind, e.NodeID, e.Status, e.SchemaVersion)
		}
		key := string(e.Kind)
		switch {
		case e.Kind == event.KindRun && i == 0:
			key = "run start"
		case e.Kind == event.KindRun && i == len(envs)-1 && e.Status.Terminal():
			key = "run final"
		case e.Kind == event.KindSpawn:
			key = "spawn " + string(e.Status)
		}
		seen[key]++
	}
	for _, k := range []string{"run start", "play", "task", "spawn ok", "spawn failed", "run final"} {
		if seen[k] == 0 {
			t.Errorf("no %s envelope among %v", k, seen)
		}
	}
}

// --- Host results ---------------------------------------------------------------------------
//
// Every task envelope carries TaskPayload.Hosts: one entry per host with its status, whether it
// changed, and a message for a failure. These tests pin that for every fixture, against both
// literal expectations and an independent reading of the raw runner_on_* events, so a mapper
// that drops or mislabels host results fails here directly.

type hostWant struct {
	Host    string
	Status  event.Status
	Changed bool
	Msg     string
}

type taskWant struct {
	Status event.Status
	Hosts  []hostWant // compared sorted by host
}

func okHosts(hosts ...string) []hostWant {
	var out []hostWant
	for _, h := range hosts {
		out = append(out, hostWant{Host: h, Status: event.StatusOK})
	}
	return out
}

func changedHosts(hosts ...string) []hostWant {
	out := okHosts(hosts...)
	for i := range out {
		out[i].Changed = true
	}
	return out
}

// fixtureEvents are the job-event fixtures TestMapperFixtures maps.
func fixtureEvents(t *testing.T) map[string][]events.Event {
	t.Helper()
	return map[string][]events.Event{
		"worker-basic":     workerEvents(t, "basic"),
		"worker-secrets":   workerEvents(t, "secrets"),
		"processed-basic":  jobEventsDir(t, "../testdata/basic/processed/job_events"),
		"lineage-ok":       jobEventsDir(t, "../../lineage/testdata/ok/job_events"),
		"lineage-failed":   jobEventsDir(t, "../../lineage/testdata/failed/job_events"),
		"processed-secret": jobEventsDir(t, "../testdata/secrets/processed/job_events"),
	}
}

var (
	basicHostWant = map[string]taskWant{
		"say hello":  {event.StatusOK, okHosts("localhost", "unreachable")}, // a host that is merely named "unreachable"
		"set a fact": {event.StatusOK, okHosts("localhost", "unreachable")},
		"set stats":  {event.StatusOK, okHosts("localhost", "unreachable")},
		"changed command": {event.StatusFailed, []hostWant{
			{"unreachable", event.StatusFailed, false, "unreachable: Task failed: Failed to connect to the host via ssh: ssh: connect to host 127.0.0.1 port 1: Connection refused"},
			{"localhost", event.StatusOK, true, ""},
		}},
		// ignore_errors: the host is recorded failed, the task is not.
		"ignored failure": {event.StatusOK, []hostWant{
			{"localhost", event.StatusFailed, true, "ignored: The command exited with a non-zero return code."},
		}},
		"skipped task":     {event.StatusSkipped, []hostWant{{"localhost", event.StatusSkipped, false, ""}}},
		"loop items":       {event.StatusOK, okHosts("localhost")},
		"notify a handler": {event.StatusOK, changedHosts("localhost")},
		"tpa handler":      {event.StatusOK, okHosts("localhost")},
	}
	secretsHostWant = map[string]taskWant{
		"vault password reached ansible": {event.StatusOK, okHosts("localhost")},
		"extravar reached ansible":       {event.StatusOK, okHosts("localhost")},
	}
	lineageOKHostWant = map[string]taskWant{
		"say hi":           {event.StatusOK, okHosts("h1", "h2")},
		"change something": {event.StatusOK, changedHosts("h1", "h2")},
		"stats":            {event.StatusOK, okHosts("h1", "h2")},
	}
	lineageFailedHostWant = map[string]taskWant{
		"say hi":           {event.StatusOK, okHosts("h1", "h2")},
		"change something": {event.StatusOK, changedHosts("h1", "h2")},
		"stats":            {event.StatusOK, okHosts("h1", "h2")},
		"fail on h2": {event.StatusFailed, []hostWant{
			{"h1", event.StatusSkipped, false, ""},
			{"h2", event.StatusFailed, false, "boom on h2"},
		}},
	}
)

// terminalTasks maps task name to its terminal envelope and payload, failing on a second
// terminal envelope for one name.
func terminalTasks(t *testing.T, envs []event.Envelope) (map[string]event.Envelope, map[string]event.TaskPayload) {
	t.Helper()
	byName := map[string]event.Envelope{}
	payloads := map[string]event.TaskPayload{}
	for _, e := range envs {
		if e.Kind != event.KindTask || !e.Status.Terminal() {
			continue
		}
		p, err := e.Task()
		if err != nil {
			t.Fatal(err)
		}
		if _, dup := byName[p.Name]; dup {
			t.Fatalf("two terminal envelopes for task %q", p.Name)
		}
		byName[p.Name], payloads[p.Name] = e, p
	}
	return byName, payloads
}

func wantFromPayload(hosts []event.HostResult) []hostWant {
	var out []hostWant
	for _, h := range hosts {
		out = append(out, hostWant{h.Host, h.Status, h.Changed, h.Msg})
	}
	sortHostWants(out)
	return out
}

func sortHostWants(hs []hostWant) {
	slices.SortFunc(hs, func(a, b hostWant) int { return strings.Compare(a.Host, b.Host) })
}

// TestMapperFixtureHostResults asserts TaskPayload.Hosts for every task of every fixture:
// the host names, each host's status and changed flag, and the message of a failed host. A
// failed or unreachable host must be recorded as failed, a skipped one as skipped.
func TestMapperFixtureHostResults(t *testing.T) {
	want := map[string]map[string]taskWant{
		"worker-basic":     basicHostWant,
		"processed-basic":  basicHostWant,
		"worker-secrets":   secretsHostWant,
		"processed-secret": secretsHostWant,
		"lineage-ok":       lineageOKHostWant,
		"lineage-failed":   lineageFailedHostWant,
	}
	fixtures := fixtureEvents(t)
	if len(want) != len(fixtures) {
		t.Fatalf("%d fixtures but %d expectations", len(fixtures), len(want))
	}
	for name, evs := range fixtures {
		t.Run(name, func(t *testing.T) {
			envs := mapAll(t, rootInfo("r1"), evs, event.StatusOK, 0)
			tasks, payloads := terminalTasks(t, envs)
			if len(tasks) != len(want[name]) {
				t.Fatalf("%d terminal tasks, want %d: %v", len(tasks), len(want[name]), slices.Sorted(maps.Keys(tasks)))
			}
			for task, w := range want[name] {
				env, ok := tasks[task]
				if !ok {
					t.Errorf("no terminal envelope for task %q", task)
					continue
				}
				if env.Status != w.Status {
					t.Errorf("task %q: status %s, want %s", task, env.Status, w.Status)
				}
				got := wantFromPayload(payloads[task].Hosts)
				wantHosts := slices.Clone(w.Hosts)
				sortHostWants(wantHosts)
				if !slices.Equal(got, wantHosts) {
					t.Errorf("task %q hosts\n got %+v\nwant %+v", task, got, wantHosts)
				}
			}
		})
	}
}

// TestMapperHostResultsMatchRawEvents derives the expected hosts of every task from the raw
// runner_on_ok/failed/skipped/unreachable events (the last report of a host wins; failed and
// unreachable are both "failed") and compares them with what the mapper put in the envelope.
func TestMapperHostResultsMatchRawEvents(t *testing.T) {
	for name, evs := range fixtureEvents(t) {
		t.Run(name, func(t *testing.T) {
			type raw struct {
				TaskUUID string `json:"task_uuid"`
				Host     string `json:"host"`
			}
			expect := map[string]map[string]event.Status{} // task uuid -> host -> status
			total := 0
			for _, ev := range evs {
				var st event.Status
				switch ev.Event {
				case events.RunnerOnOK:
					st = event.StatusOK
				case events.RunnerOnSkipped:
					st = event.StatusSkipped
				case events.RunnerOnFailed, events.RunnerOnUnreachable:
					st = event.StatusFailed
				default:
					continue
				}
				var r raw
				if err := json.Unmarshal(ev.EventData, &r); err != nil {
					t.Fatal(err)
				}
				if expect[r.TaskUUID] == nil {
					expect[r.TaskUUID] = map[string]event.Status{}
				}
				expect[r.TaskUUID][r.Host] = st
				total++
			}
			if total == 0 {
				t.Fatal("fixture has no host results; the test would be vacuous")
			}
			envs := mapAll(t, rootInfo("r1"), evs, event.StatusOK, 0)
			seen := 0
			for _, e := range envs {
				if e.Kind != event.KindTask || !e.Status.Terminal() {
					continue
				}
				p, err := e.Task()
				if err != nil {
					t.Fatal(err)
				}
				got := map[string]event.Status{}
				for _, h := range p.Hosts {
					if _, dup := got[h.Host]; dup {
						t.Errorf("task %q lists host %s twice", p.Name, h.Host)
					}
					got[h.Host] = h.Status
				}
				if !maps.Equal(got, expect[e.NodeID]) {
					t.Errorf("task %q (%s): hosts %v, raw events say %v", p.Name, e.NodeID, got, expect[e.NodeID])
				}
				seen += len(got)
			}
			if seen == 0 {
				t.Fatal("no task carries any host result")
			}
		})
	}
}

// TestMapperPlayStatusFollowsItsTasks: a play ends failed when one of its tasks failed and ok
// otherwise, in every fixture.
func TestMapperPlayStatusFollowsItsTasks(t *testing.T) {
	var sawFailed, sawOK bool
	for name, evs := range fixtureEvents(t) {
		t.Run(name, func(t *testing.T) {
			worst := event.StatusOK
			for _, e := range mapAll(t, rootInfo("r1"), evs, event.StatusOK, 0) {
				switch {
				case e.Kind == event.KindTask && e.Status.Terminal():
					if e.Status == event.StatusFailed {
						worst = event.StatusFailed
					}
				case e.Kind == event.KindPlay && e.Status.Terminal():
					if e.Status != worst {
						t.Errorf("play %s ended %s, want %s", e.NodeID, e.Status, worst)
					}
					sawFailed = sawFailed || worst == event.StatusFailed
					sawOK = sawOK || worst == event.StatusOK
					worst = event.StatusOK
				}
			}
		})
	}
	if !sawFailed || !sawOK {
		t.Fatalf("fixtures exercised failed=%v ok=%v plays; want both", sawFailed, sawOK)
	}
}

// TestMapperRunRecapFromFixtures pins RunPayload.Stats, ChangedHosts and FailedHosts.
func TestMapperRunRecapFromFixtures(t *testing.T) {
	cases := map[string]struct {
		stats   map[string]event.HostStats
		changed []string
		failed  []string
	}{
		"processed-basic": {
			map[string]event.HostStats{
				"localhost":   {OK: 8, Changed: 3, Skipped: 1, Ignored: 1},
				"unreachable": {OK: 3, Unreachable: 1},
			}, []string{"localhost"}, nil,
		},
		"lineage-ok": {
			map[string]event.HostStats{"h1": {OK: 3, Changed: 1}, "h2": {OK: 3, Changed: 1}},
			[]string{"h1", "h2"}, nil,
		},
		"lineage-failed": {
			map[string]event.HostStats{"h1": {OK: 3, Changed: 1, Skipped: 1}, "h2": {OK: 3, Changed: 1, Failed: 1}},
			[]string{"h1", "h2"}, []string{"h2"},
		},
		"processed-secret": {
			map[string]event.HostStats{"localhost": {OK: 2}}, nil, nil,
		},
	}
	fixtures := fixtureEvents(t)
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			envs := mapAll(t, rootInfo("r1"), fixtures[name], event.StatusOK, 0)
			p, err := envs[len(envs)-1].Run()
			if err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(p.Stats, c.stats) {
				t.Errorf("stats %+v, want %+v", p.Stats, c.stats)
			}
			if !slices.Equal(p.ChangedHosts, c.changed) || !slices.Equal(p.FailedHosts, c.failed) {
				t.Errorf("changed %v failed %v, want %v and %v", p.ChangedHosts, p.FailedHosts, c.changed, c.failed)
			}
		})
	}
}

// hostEv is one runner_on_* report in a synthetic task.
type hostEv struct {
	Event   string
	Host    string
	Ignore  bool // event_data.ignore_errors
	Changed bool // res.changed
}

// runOneTask maps a play with one task "t" (uuid t1) in which hostEvs report, and returns the
// task's terminal envelope and payload and the play's terminal envelope. noMsg leaves
// Mapper.Msg unset.
func runOneTask(t *testing.T, noMsg bool, hostEvs ...hostEv) (event.Envelope, event.TaskPayload, event.Envelope) {
	t.Helper()
	m := events.NewMapper(rootInfo("r1"))
	if !noMsg {
		m.Msg = func(res json.RawMessage) string {
			var r struct {
				Msg string `json:"msg"`
			}
			_ = json.Unmarshal(res, &r)
			return r.Msg
		}
	}
	evs := []events.Event{
		{Counter: 1, Event: events.PlaybookOnPlayStart, EventData: json.RawMessage(`{"play_uuid":"p1","name":"all","pattern":"all"}`)},
		{Counter: 2, Event: events.PlaybookOnTaskStart, EventData: json.RawMessage(`{"play_uuid":"p1","task_uuid":"t1","name":"t","task_action":"ansible.builtin.debug"}`)},
	}
	for i, h := range hostEvs {
		data := fmt.Sprintf(`{"play_uuid":"p1","task_uuid":"t1","host":%q,"ignore_errors":%t,"res":{"changed":%t,"msg":"msg-%s"}}`, h.Host, h.Ignore, h.Changed, h.Host)
		evs = append(evs, events.Event{Counter: 3 + i, Event: h.Event, EventData: json.RawMessage(data)})
	}
	evs = append(evs, events.Event{Counter: 100, Event: events.PlaybookOnStats, EventData: json.RawMessage(`{}`)})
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
	var task, play event.Envelope
	for _, e := range envs {
		if !e.Status.Terminal() {
			continue
		}
		switch e.Kind {
		case event.KindTask:
			task = e
		case event.KindPlay:
			play = e
		}
	}
	if task.Kind != event.KindTask || play.Kind != event.KindPlay {
		t.Fatalf("no terminal task/play among %d envelopes", len(envs))
	}
	p, err := task.Task()
	if err != nil {
		t.Fatal(err)
	}
	return task, p, play
}

// TestMapperHostResultPerEvent: how each runner_on_* event is recorded for its host.
func TestMapperHostResultPerEvent(t *testing.T) {
	cases := []struct {
		name       string
		noMsg      bool
		ev         hostEv
		want       hostWant
		taskStatus event.Status
	}{
		{"ok", false, hostEv{Event: events.RunnerOnOK, Host: "h"}, hostWant{"h", event.StatusOK, false, ""}, event.StatusOK},
		{"ok changed", false, hostEv{Event: events.RunnerOnOK, Host: "h", Changed: true}, hostWant{"h", event.StatusOK, true, ""}, event.StatusOK},
		{"skipped", false, hostEv{Event: events.RunnerOnSkipped, Host: "h", Changed: true}, hostWant{"h", event.StatusSkipped, false, ""}, event.StatusSkipped},
		{"failed", false, hostEv{Event: events.RunnerOnFailed, Host: "h"}, hostWant{"h", event.StatusFailed, false, "msg-h"}, event.StatusFailed},
		{"failed changed", false, hostEv{Event: events.RunnerOnFailed, Host: "h", Changed: true}, hostWant{"h", event.StatusFailed, true, "msg-h"}, event.StatusFailed},
		{"unreachable", false, hostEv{Event: events.RunnerOnUnreachable, Host: "h"}, hostWant{"h", event.StatusFailed, false, "unreachable: msg-h"}, event.StatusFailed},
		{"unreachable never counts as changed", false, hostEv{Event: events.RunnerOnUnreachable, Host: "h", Changed: true}, hostWant{"h", event.StatusFailed, false, "unreachable: msg-h"}, event.StatusFailed},
		{"failed, ignore_errors", false, hostEv{Event: events.RunnerOnFailed, Host: "h", Ignore: true, Changed: true}, hostWant{"h", event.StatusFailed, true, "ignored: msg-h"}, event.StatusOK},
		{"ok, ignore_errors set", false, hostEv{Event: events.RunnerOnOK, Host: "h", Ignore: true}, hostWant{"h", event.StatusOK, false, ""}, event.StatusOK},
		{"failed without a message func", true, hostEv{Event: events.RunnerOnFailed, Host: "h"}, hostWant{"h", event.StatusFailed, false, ""}, event.StatusFailed},
		{"unreachable without a message func", true, hostEv{Event: events.RunnerOnUnreachable, Host: "h"}, hostWant{"h", event.StatusFailed, false, ""}, event.StatusFailed},
		{"ignored without a message func", true, hostEv{Event: events.RunnerOnFailed, Host: "h", Ignore: true}, hostWant{"h", event.StatusFailed, false, "ignored"}, event.StatusOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			task, p, _ := runOneTask(t, c.noMsg, c.ev)
			if got := wantFromPayload(p.Hosts); !slices.Equal(got, []hostWant{c.want}) {
				t.Fatalf("hosts %+v, want %+v", got, c.want)
			}
			if task.Status != c.taskStatus {
				t.Fatalf("task status %s, want %s", task.Status, c.taskStatus)
			}
		})
	}
}

// TestMapperTaskStatusFromHosts: a task ends failed when any host failed or was unreachable
// (unless ignore_errors), skipped when every host skipped, ok otherwise; the play follows.
func TestMapperTaskStatusFromHosts(t *testing.T) {
	ok := func(h string) hostEv { return hostEv{Event: events.RunnerOnOK, Host: h} }
	skip := func(h string) hostEv { return hostEv{Event: events.RunnerOnSkipped, Host: h} }
	fail := func(h string) hostEv { return hostEv{Event: events.RunnerOnFailed, Host: h} }
	ign := func(h string) hostEv { return hostEv{Event: events.RunnerOnFailed, Host: h, Ignore: true} }
	dark := func(h string) hostEv { return hostEv{Event: events.RunnerOnUnreachable, Host: h} }
	cases := []struct {
		name  string
		evs   []hostEv
		want  event.Status
		hosts int
	}{
		{"no host results", nil, event.StatusOK, 0},
		{"ok", []hostEv{ok("a")}, event.StatusOK, 1},
		{"ok ok", []hostEv{ok("a"), ok("b")}, event.StatusOK, 2},
		{"skipped", []hostEv{skip("a")}, event.StatusSkipped, 1},
		{"skipped skipped", []hostEv{skip("a"), skip("b")}, event.StatusSkipped, 2},
		{"skipped ok", []hostEv{skip("a"), ok("b")}, event.StatusOK, 2},
		{"ok skipped", []hostEv{ok("a"), skip("b")}, event.StatusOK, 2},
		{"failed", []hostEv{fail("a")}, event.StatusFailed, 1},
		{"ok failed", []hostEv{ok("a"), fail("b")}, event.StatusFailed, 2},
		{"failed ok", []hostEv{fail("a"), ok("b")}, event.StatusFailed, 2},
		{"skipped failed", []hostEv{skip("a"), fail("b")}, event.StatusFailed, 2},
		{"unreachable", []hostEv{dark("a")}, event.StatusFailed, 1},
		{"ok unreachable", []hostEv{ok("a"), dark("b")}, event.StatusFailed, 2},
		{"ignored failure", []hostEv{ign("a")}, event.StatusOK, 1},
		{"ignored failure and ok", []hostEv{ign("a"), ok("b")}, event.StatusOK, 2},
		{"ignored failure and skipped", []hostEv{ign("a"), skip("b")}, event.StatusOK, 2},
		{"ignored failure and real failure", []hostEv{ign("a"), fail("b")}, event.StatusFailed, 2},
		{"real failure and ignored failure", []hostEv{fail("a"), ign("b")}, event.StatusFailed, 2},
		{"ignored failure and unreachable", []hostEv{ign("a"), dark("b")}, event.StatusFailed, 2},
		// ignore_errors only means something on a failure: an ok report with the flag must not
		// excuse the host's later real failure.
		{"ok with the flag, then a real failure", []hostEv{{Event: events.RunnerOnOK, Host: "a", Ignore: true}, fail("a")}, event.StatusFailed, 1},
		// A host that reports twice (retry, handler) keeps its last result.
		{"failed then ok on the same host", []hostEv{fail("a"), ok("a")}, event.StatusOK, 1},
		{"ok then failed on the same host", []hostEv{ok("a"), fail("a")}, event.StatusFailed, 1},
		{"unreachable then ok on the same host", []hostEv{dark("a"), ok("a")}, event.StatusOK, 1},
		{"skipped then ok on the same host", []hostEv{skip("a"), ok("a")}, event.StatusOK, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			task, p, play := runOneTask(t, false, c.evs...)
			if task.Status != c.want {
				t.Errorf("task %s, want %s (hosts %+v)", task.Status, c.want, p.Hosts)
			}
			if len(p.Hosts) != c.hosts {
				t.Errorf("%d host entries, want %d: %+v", len(p.Hosts), c.hosts, p.Hosts)
			}
			wantPlay := event.StatusOK
			if c.want == event.StatusFailed {
				wantPlay = event.StatusFailed
			}
			if play.Status != wantPlay {
				t.Errorf("play %s, want %s", play.Status, wantPlay)
			}
		})
	}
}

// TestMapperHostResultOutsideATaskIsIgnored: a host result with no open task, or no host, adds
// nothing and does not fail.
func TestMapperHostResultOutsideATaskIsIgnored(t *testing.T) {
	m := events.NewMapper(rootInfo("r1"))
	for _, ev := range []events.Event{
		{Counter: 1, Event: events.PlaybookOnPlayStart, EventData: json.RawMessage(`{"play_uuid":"p1","name":"all","pattern":"all"}`)},
		{Counter: 2, Event: events.RunnerOnFailed, EventData: json.RawMessage(`{"host":"h","res":{"msg":"x"}}`)},
		{Counter: 3, Event: events.PlaybookOnTaskStart, EventData: json.RawMessage(`{"play_uuid":"p1","task_uuid":"t1","name":"t"}`)},
		{Counter: 4, Event: events.RunnerOnFailed, EventData: json.RawMessage(`{"task_uuid":"t1","res":{"msg":"no host"}}`)},
		{Counter: 5, Event: events.RunnerOnOK},
	} {
		if _, err := m.Event(ev); err != nil {
			t.Fatal(err)
		}
	}
	envs, err := m.Finish(event.StatusOK, nil, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range envs {
		if e.Kind == event.KindTask {
			p, _ := e.Task()
			if len(p.Hosts) != 0 || e.Status != event.StatusOK {
				t.Fatalf("task %s with hosts %+v", e.Status, p.Hosts)
			}
		}
	}
}

// --- Spawn results ----------------------------------------------------------------------------

// spawnOK maps a play that starts task t1 (when openTask) and then reports one runner_on_ok
// whose result holds a spawn record with the given ints and whose event_data carries taskUUID.
// It returns the mapped spawn envelopes and the mapper.
func spawnOK(t *testing.T, openTask bool, taskUUID string, depth, maxDepth, budget any) ([]event.Envelope, *events.Mapper) {
	t.Helper()
	rec, _ := json.Marshal(map[string]any{"changed": true, events.SpawnResultKey: map[string]any{
		"child_run_id": "c1", "playbook": "c1.yml", "depth": depth, "max_depth": maxDepth, "budget": budget, "status": "ok",
	}})
	ctx := `"play_uuid":"p1"`
	if taskUUID != "" {
		ctx += `,"task_uuid":"` + taskUUID + `"`
	}
	evs := []events.Event{{Counter: 1, Event: events.PlaybookOnPlayStart, EventData: json.RawMessage(`{"play_uuid":"p1","name":"all","pattern":"all"}`)}}
	if openTask {
		evs = append(evs, events.Event{Counter: 2, Event: events.PlaybookOnTaskStart, EventData: json.RawMessage(`{"play_uuid":"p1","task_uuid":"t1","name":"t"}`)})
	}
	evs = append(evs, events.Event{Counter: 3, Event: events.RunnerOnOK, EventData: json.RawMessage(`{` + ctx + `,"host":"h1","res":` + string(rec) + `}`)})
	m := events.NewMapper(rootInfo("r1"))
	var spawns []event.Envelope
	for _, ev := range evs {
		got, err := m.Event(ev)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range got {
			if e.Kind == event.KindSpawn {
				spawns = append(spawns, e)
			}
		}
	}
	return spawns, m
}

// TestMapperSpawnParent: a spawn hangs under the open task when its result belongs to that task
// (or names none), else under the run.
func TestMapperSpawnParent(t *testing.T) {
	cases := []struct {
		name     string
		openTask bool
		taskUUID string
		want     string
	}{
		{"result names the open task", true, "t1", "t1"},
		{"result names no task", true, "", "t1"},
		{"result names another task", true, "other", "r1"},
		{"no task is open", false, "t1", "r1"},
		{"no task is open and none named", false, "", "r1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spawns, m := spawnOK(t, c.openTask, c.taskUUID, 1, 2, 1)
			if len(spawns) != 1 || m.Dropped != 0 {
				t.Fatalf("%d spawn envelopes, %d dropped", len(spawns), m.Dropped)
			}
			if spawns[0].ParentID != c.want {
				t.Fatalf("parent %q, want %q", spawns[0].ParentID, c.want)
			}
		})
	}
}

// TestMapperSpawnBounds: which spawn records make a valid envelope. Depth starts at 1; max_depth
// 0 means unlimited; budget may be 0 only for a rejected record; ints that overflow int32 or are
// not whole numbers read as 0.
func TestMapperSpawnBounds(t *testing.T) {
	cases := []struct {
		name                    string
		depth, maxDepth, budget any
		emitted                 bool
	}{
		{"typical", 1, 2, 1, true},
		{"max_depth 0 is unlimited", 1, 0, 1, true},
		{"max_depth 1, depth 1", 1, 1, 1, true},
		{"depth 0", 0, 2, 1, false},
		{"negative depth", -1, 2, 1, false},
		{"negative max_depth", 1, -1, 1, false},
		{"accepted with budget 0", 1, 2, 0, false},
		{"negative budget", 1, 2, -1, false},
		{"depth beyond max_depth", 3, 2, 1, false},
		{"depth 2147483646 (largest accepted)", 2147483646, 0, 1, true},
		{"depth 2147483647 reads as 0", 2147483647, 0, 1, false},
		{"fractional depth reads as 0", 1.5, 0, 1, false},
		{"depth as a string", "2", "3", "1", true},
		{"depth as an unparsable string", "two", 3, 1, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spawns, m := spawnOK(t, true, "t1", c.depth, c.maxDepth, c.budget)
			if got := len(spawns) == 1; got != c.emitted {
				t.Fatalf("emitted=%v (%d envelopes, %d dropped), want %v", got, len(spawns), m.Dropped, c.emitted)
			}
			if wantDropped := map[bool]int{true: 0, false: 1}[c.emitted]; m.Dropped != wantDropped {
				t.Fatalf("dropped %d, want %d", m.Dropped, wantDropped)
			}
			if c.emitted {
				p, err := spawns[0].Spawn()
				if err != nil {
					t.Fatal(err)
				}
				if p.Depth < 1 {
					t.Fatalf("payload depth %d", p.Depth)
				}
			}
		})
	}
}

// --- Stats and event_data -----------------------------------------------------------------------

// TestMapperStatsRecap: ChangedHosts holds exactly the hosts with changed > 0, FailedHosts the
// hosts with failures > 0, both sorted; unreachable ("dark") hosts are not failed hosts.
func TestMapperStatsRecap(t *testing.T) {
	m := events.NewMapper(rootInfo("r1"))
	stats := `{"ok":{"a":1,"b":1,"c":1,"d":1,"e":1},"changed":{"a":0,"b":1,"c":2},"failures":{"a":0,"c":1,"d":1},"dark":{"e":1},"skipped":{"a":4},"rescued":{"b":2},"ignored":{"c":3}}`
	for _, ev := range []events.Event{
		{Counter: 1, Event: events.PlaybookOnPlayStart, EventData: json.RawMessage(`{"play_uuid":"p1","name":"all","pattern":"all"}`)},
		{Counter: 2, Event: events.PlaybookOnStats, EventData: json.RawMessage(stats)},
	} {
		if _, err := m.Event(ev); err != nil {
			t.Fatal(err)
		}
	}
	envs, err := m.Finish(event.StatusFailed, nil, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := envs[len(envs)-1].Run()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"b", "c"}; !slices.Equal(p.ChangedHosts, want) {
		t.Errorf("changed hosts %v, want %v", p.ChangedHosts, want)
	}
	if want := []string{"c", "d"}; !slices.Equal(p.FailedHosts, want) {
		t.Errorf("failed hosts %v, want %v", p.FailedHosts, want)
	}
	want := map[string]event.HostStats{
		"a": {OK: 1, Skipped: 4},
		"b": {OK: 1, Changed: 1, Rescued: 2},
		"c": {OK: 1, Changed: 2, Failed: 1, Ignored: 3},
		"d": {OK: 1, Failed: 1},
		"e": {OK: 1, Unreachable: 1},
	}
	if !maps.Equal(p.Stats, want) {
		t.Errorf("stats %+v\nwant  %+v", p.Stats, want)
	}
}

// TestMapperEventsWithoutEventData: job events with no event_data (or null) are not errors.
func TestMapperEventsWithoutEventData(t *testing.T) {
	m := events.NewMapper(rootInfo("r1"))
	for _, name := range []string{events.PlaybookOnPlayStart, events.PlaybookOnTaskStart, events.RunnerOnOK, events.RunnerOnFailed, events.PlaybookOnStats, "something_new"} {
		for _, data := range []json.RawMessage{nil, json.RawMessage("null")} {
			if _, err := m.Event(events.Event{Event: name, EventData: data}); err != nil {
				t.Errorf("%s with event_data %q: %v", name, data, err)
			}
		}
	}
}

// TestParseEventDataEmptyUnknown: an event type the package does not model, with no event_data,
// parses to an empty UnknownData; one with event_data keeps its fields; malformed data errors.
func TestParseEventDataEmptyUnknown(t *testing.T) {
	v, err := events.ParseEventData(events.Event{Event: "something_new"})
	if err != nil {
		t.Fatalf("no event_data: %v", err)
	}
	u, ok := v.(*events.UnknownData)
	if !ok || len(u.Fields) != 0 {
		t.Fatalf("got %#v", v)
	}
	v, err = events.ParseEventData(events.Event{Event: "something_new", EventData: json.RawMessage(`{"x":1}`)})
	if err != nil {
		t.Fatal(err)
	}
	if u := v.(*events.UnknownData); string(u.Fields["x"]) != "1" {
		t.Fatalf("fields %v", u.Fields)
	}
	if _, err := events.ParseEventData(events.Event{Event: "something_new", EventData: json.RawMessage(`[1`)}); err == nil {
		t.Fatal("malformed event_data for an unknown event must be an error")
	}
	if _, err := events.ParseEventData(events.Event{Event: "something_new", EventData: json.RawMessage(`[1]`)}); err == nil {
		t.Fatal("non-object event_data for an unknown event must be an error")
	}
}
