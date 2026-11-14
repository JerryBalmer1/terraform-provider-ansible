package lineage_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/lineage"
)

func loadStreams(t *testing.T) []event.Envelope {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "testdata", "events", "*.jsonl"))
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
	}
	return out
}

func mockTree(t *testing.T) *lineage.Node {
	t.Helper()
	root, err := lineage.Build(loadStreams(t))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestBuildMockPlan(t *testing.T) {
	root := mockTree(t)
	if root.Kind != event.KindPlan || root.ID != "plan-web-rollout" || root.Name != "Web rollout" || root.Status != event.StatusOK {
		t.Fatalf("root = %+v", root)
	}
	want := map[event.Kind]int{
		event.KindPlan: 1, event.KindStage: 2, event.KindRun: 5,
		event.KindPlay: 5, event.KindTask: 10, event.KindSpawn: 2,
	}
	if got := root.Count(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Count = %v, want %v", got, want)
	}
	// plan > stage > run > play > task > spawn > run > play > task > spawn > run > play > task
	if d := root.Depth(); d != 12 {
		t.Fatalf("Depth = %d, want 12", d)
	}
	if root.StartedAt == nil || root.EndedAt == nil || !root.EndedAt.After(*root.StartedAt) {
		t.Fatalf("root times %v %v", root.StartedAt, root.EndedAt)
	}
}

func TestWalkOrder(t *testing.T) {
	root := mockTree(t)
	var runs []string
	var levels []string
	err := root.Walk(func(n *lineage.Node, depth int, path []*lineage.Node) error {
		if len(path) != depth {
			t.Errorf("%s: depth %d but path len %d", n.ID, depth, len(path))
		}
		if n.Kind == event.KindRun {
			runs = append(runs, n.ID)
		}
		if depth <= 2 {
			levels = append(levels, string(n.Kind)+":"+n.Name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantRuns := []string{"r-base", "r-db", "r-web", "r-web-canary-1", "r-web-canary-1-probe"}
	if !reflect.DeepEqual(runs, wantRuns) {
		t.Fatalf("run order %v, want %v", runs, wantRuns)
	}
	wantLevels := []string{"plan:Web rollout", "stage:Prepare", "run:base.yml", "stage:Deploy", "run:db.yml", "run:web.yml"}
	if !reflect.DeepEqual(levels, wantLevels) {
		t.Fatalf("top levels %v, want %v", levels, wantLevels)
	}
}

func TestWalkSameAtEveryLevel(t *testing.T) {
	root := mockTree(t)
	web := root.Find("r-web")
	if web == nil {
		t.Fatal("r-web not found")
	}
	// Walking a subtree is the same walk: r-web, its play, 3 tasks, 1 spawn,
	// then the canary subtree (run, play, 2 tasks, spawn, probe run, play, task).
	c := web.Count()
	want := map[event.Kind]int{event.KindRun: 3, event.KindPlay: 3, event.KindTask: 6, event.KindSpawn: 2}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("r-web Count = %v, want %v", c, want)
	}
	if d := web.Depth(); d != 10 {
		t.Fatalf("r-web Depth = %d, want 10", d)
	}
	task := root.FindFunc(func(n *lineage.Node) bool { return n.Kind == event.KindTask && n.Name == "Latency probe" })
	if task == nil || task.Status != event.StatusFailed || task.RunID != "r-web-canary-1-probe" {
		t.Fatalf("Latency probe = %+v", task)
	}
	if task.Count()[event.KindTask] != 1 || task.Depth() != 0 {
		t.Fatal("leaf walk")
	}
}

func TestSkipChildrenAndStop(t *testing.T) {
	root := mockTree(t)
	visited := 0
	err := root.Walk(func(n *lineage.Node, _ int, _ []*lineage.Node) error {
		visited++
		if n.Kind == event.KindSpawn {
			return lineage.SkipChildren
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 25 nodes; skipping under the first spawn hides the canary subtree: the
	// canary run, its play, 2 tasks, the nested spawn, the probe run, its play
	// and task (8). The spawn node itself is still visited.
	if visited != 17 {
		t.Fatalf("visited %d, want 17", visited)
	}
	stop := errors.New("stop")
	visited = 0
	err = root.Walk(func(n *lineage.Node, _ int, _ []*lineage.Node) error {
		visited++
		if n.Kind == event.KindRun {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || visited != 3 {
		t.Fatalf("err %v visited %d", err, visited)
	}
	if err := root.Walk(func(*lineage.Node, int, []*lineage.Node) error { return lineage.SkipChildren }); err != nil {
		t.Fatalf("SkipChildren on the start node: %v", err)
	}
}

func TestPathAndStatuses(t *testing.T) {
	root := mockTree(t)
	path := root.Path("r-web-canary-1-probe")
	var kinds []string
	for _, n := range path {
		kinds = append(kinds, string(n.Kind))
	}
	want := "plan stage run play task spawn run play task spawn run"
	if strings.Join(kinds, " ") != want {
		t.Fatalf("path kinds %v", kinds)
	}
	if root.Path("nope") != nil {
		t.Fatal("Path(nope) should be nil")
	}
	status := map[string]event.Status{}
	_ = root.Walk(func(n *lineage.Node, _ int, _ []*lineage.Node) error {
		if n.Kind == event.KindRun || n.Kind == event.KindSpawn {
			status[n.Name] = n.Status
		}
		return nil
	})
	if status["probe.yml"] != event.StatusFailed || status["r-web-canary-1-probe"] != event.StatusFailed ||
		status["canary.yml"] != event.StatusOK || status["web.yml"] != event.StatusOK {
		t.Fatalf("statuses %v", status)
	}
}

func TestBuildOrderIndependent(t *testing.T) {
	evs := loadStreams(t)
	want := mockTree(t)
	r := rand.New(rand.NewPCG(1, 2))
	for range 5 {
		r.Shuffle(len(evs), func(i, j int) { evs[i], evs[j] = evs[j], evs[i] })
		got, err := lineage.Build(evs)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatal("tree depends on input order")
		}
	}
}

func TestNodeRoundTrip(t *testing.T) {
	root := mockTree(t)
	b, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	var got lineage.Node
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(&got, root) {
		t.Fatal("node round trip changed the tree")
	}
	b2, _ := json.Marshal(&got)
	if string(b) != string(b2) {
		t.Fatal("node round trip changed the JSON")
	}
	// Hand-built composite.
	now := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	n := (&lineage.Node{Kind: event.KindPlan, ID: "p", Status: event.StatusOK, StartedAt: &now}).
		Add(&lineage.Node{Kind: event.KindStage, ID: "s", Status: event.StatusPending})
	b, _ = json.Marshal(n)
	var m lineage.Node
	if err := json.Unmarshal(b, &m); err != nil || !reflect.DeepEqual(&m, n) {
		t.Fatalf("hand-built round trip: %v", err)
	}
}

func ev(seq int64, kind event.Kind, node, parent string, p event.Payload) event.Envelope {
	e := event.Envelope{
		SchemaVersion: "1.0.0", ID: node + "-" + string(rune('a'+seq)), Seq: seq, NodeID: node, ParentID: parent,
		Timestamp: time.Date(2026, 11, 14, 9, 0, int(seq), 0, time.UTC), Status: event.StatusOK,
	}
	if kind != event.KindPlan && kind != event.KindStage {
		e.RunID, e.RootRunID = "r1", "r1"
		if kind == event.KindRun {
			e.RunID, e.RootRunID = node, node
		}
	}
	if err := e.SetPayload(p); err != nil {
		panic(err)
	}
	return e
}

func TestBuildRejects(t *testing.T) {
	plan := ev(0, event.KindPlan, "p", "", event.PlanPayload{Name: "p", Stages: []string{"s"}})
	stage := ev(1, event.KindStage, "s", "p", event.StagePayload{Name: "s", Runs: []string{"r1"}})
	run := ev(2, event.KindRun, "r1", "s", event.RunPayload{Playbook: "a.yml", Target: event.TargetLocal})
	cases := []struct {
		name string
		evs  []event.Envelope
		want string
	}{
		{"no plan", []event.Envelope{stage}, "unknown parent"},
		{"only plan missing", []event.Envelope{}, "no plan event"},
		{"two plans", []event.Envelope{plan, ev(3, event.KindPlan, "p2", "", event.PlanPayload{Name: "q", Stages: []string{}})}, "two roots"},
		{"plan and root run", []event.Envelope{plan, ev(3, event.KindRun, "r2", "", event.RunPayload{Playbook: "b.yml", Target: event.TargetLocal})}, "two roots"},
		{"unknown parent", []event.Envelope{plan, ev(1, event.KindStage, "s", "zz", event.StagePayload{Name: "s", Runs: []string{}})}, "unknown parent"},
		{"wrong parent kind", []event.Envelope{plan, ev(1, event.KindRun, "r1", "p", event.RunPayload{Playbook: "a.yml", Target: event.TargetLocal})}, "cannot sit under"},
		{"kind conflict", []event.Envelope{plan, stage, ev(5, event.KindRun, "s", "p", event.RunPayload{Playbook: "a.yml", Target: event.TargetLocal})}, "is both"},
		{"parent conflict", []event.Envelope{plan, stage, run, ev(6, event.KindStage, "s", "r1", event.StagePayload{Name: "s", Runs: []string{}})}, "has parents"},
		{"cycle", []event.Envelope{plan,
			ev(1, event.KindTask, "t1", "pl1", event.TaskPayload{Name: "t", Action: "a"}),
			ev(2, event.KindPlay, "pl1", "r9", event.PlayPayload{Name: "x", Pattern: "all"}),
			ev(3, event.KindSpawn, "sp", "t1", event.SpawnPayload{ChildRunID: "r9", Playbook: "c.yml", Depth: 1, Budget: 1}),
			func() event.Envelope {
				e := ev(4, event.KindRun, "r9", "sp", event.RunPayload{Playbook: "c.yml", Target: event.TargetLocal, Depth: 1})
				e.ParentRunID = "r1"
				e.RootRunID = "r1"
				return e
			}(),
		}, "not reachable"},
		{"invalid event", []event.Envelope{func() event.Envelope { e := plan; e.Status = "bogus"; return e }()}, "unknown status"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := lineage.Build(c.evs)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error containing %q", err, c.want)
			}
		})
	}
	if _, err := lineage.Build([]event.Envelope{plan, stage, run}); err != nil {
		t.Fatalf("baseline: %v", err)
	}
}

// A stream with no plan builds a tree rooted at its root run (empty
// parent_id), with spawned child runs nested under spawn nodes.
func TestBuildRootRun(t *testing.T) {
	child := ev(5, event.KindRun, "c1", "sp1", event.RunPayload{Playbook: "c.yml", Target: event.TargetLocal, Depth: 1, Budget: 1})
	child.ParentRunID, child.RootRunID = "r1", "r1"
	evs := []event.Envelope{
		ev(0, event.KindRun, "r1", "", event.RunPayload{Playbook: "a.yml", Target: event.TargetLocal}),
		ev(1, event.KindPlay, "pl1", "r1", event.PlayPayload{Name: "p", Pattern: "all"}),
		ev(2, event.KindTask, "t1", "pl1", event.TaskPayload{Name: "t", Action: "a"}),
		ev(3, event.KindSpawn, "sp1", "t1", event.SpawnPayload{ChildRunID: "c1", Playbook: "c.yml", Depth: 1, Budget: 1}),
		child,
	}
	root, err := lineage.Build(evs)
	if err != nil {
		t.Fatal(err)
	}
	if root.Kind != event.KindRun || root.ID != "r1" || root.Name != "a.yml" {
		t.Fatalf("root = %s %q %q", root.Kind, root.ID, root.Name)
	}
	if got := root.Count(); got[event.KindRun] != 2 || got[event.KindSpawn] != 1 || got[event.KindTask] != 1 {
		t.Fatalf("counts %v", got)
	}
	if p := root.Path("c1"); len(p) != 5 {
		t.Fatalf("path to c1 has %d nodes", len(p))
	}
}
