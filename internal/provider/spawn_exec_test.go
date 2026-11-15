package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/lineage"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/datadir"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

// fakeSpawn is one scripted tfansible_spawn record a fake run writes.
type fakeSpawn struct {
	child, playbook, limit string
	extra                  map[string]any
	// noRequest writes an accepted record without a request.
	noRequest bool
}

// fakeScript is what a fake run of one run id does.
type fakeScript struct {
	status string // runner status; "" = successful
	spawns []fakeSpawn
}

// writeFakeRun writes lineage.json and events.jsonl into p.dir as the
// lineage plugin and the action's sink would, with one accepted spawn record
// and one ok spawn envelope per scripted spawn.
func writeFakeRun(t *testing.T, p *runPlan, sc fakeScript) {
	t.Helper()
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	status := sc.status
	if status == "" {
		status = "successful"
	}
	lin := p.lineage
	children := []string{}
	spawns := []map[string]any{}
	for _, s := range sc.spawns {
		rec := map[string]any{
			"child_run_id": s.child, "playbook": s.playbook,
			"depth": lin.Depth + 1, "max_depth": 0, "budget": lin.Budget,
			"status": "ok", "task": "spawn " + s.child, "task_uuid": "task-" + s.child,
			"task_action": "tfansible.harness.spawn", "play_uuid": "play-1", "host": "localhost",
		}
		if !s.noRequest {
			extra := s.extra
			if extra == nil {
				extra = map[string]any{}
			}
			rec["request"] = map[string]any{
				"child_run_id": s.child, "parent_run_id": lin.RunID, "root_run_id": lin.RootRunID,
				"playbook": s.playbook, "limit": s.limit, "extra_vars": extra,
				"depth": lin.Depth + 1, "max_depth": lin.MaxDepth, "budget": lin.Budget,
			}
		}
		spawns = append(spawns, rec)
		children = append(children, s.child)
	}
	doc := map[string]any{
		"run_id": lin.RunID, "ident": lin.RunID, "playbook": p.dd.Playbook, "status": status, "rc": 0,
		"started": "2026-11-14T10:00:00Z", "finished": "2026-11-14T10:01:00Z",
		"stats": map[string]any{}, "changed_hosts": []string{}, "failed_hosts": []string{},
		"parent_run_id": lin.ParentRunID, "root_run_id": lin.RootRunID, "depth": lin.Depth,
		"budget": lin.Budget, "children": children, "spawns": spawns,
		"lineage_version": 1, "source": "plugin", "max_depth": lin.MaxDepth,
		"runner_version": "2.4.1", "custom_field": "keep me",
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.dir, lineage.FileName), b, 0o600); err != nil {
		t.Fatal(err)
	}

	ts := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	var lines []string
	seq := int64(0)
	add := func(e event.Envelope, payload event.Payload) {
		e.SchemaVersion = event.SchemaVersion
		e.ID = lin.RunID + ":" + strconv.FormatInt(seq, 10)
		e.Seq = seq
		seq++
		lin.Stamp(&e)
		e.Timestamp = ts
		pb, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		e.Payload = pb
		if err := e.Validate(); err != nil {
			t.Fatalf("fake envelope does not validate: %v", err)
		}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	runParent := ""
	if lin.ParentRunID != "" {
		runParent = lineage.SpawnNodeID(lin.ParentRunID, lin.RunID)
	}
	runPayload := lin.RunPayload(p.dd.Playbook, event.TargetContainer)
	add(event.Envelope{Kind: event.KindRun, NodeID: lin.RunID, ParentID: runParent, Status: event.StatusRunning}, runPayload)
	for _, s := range sc.spawns {
		add(event.Envelope{Kind: event.KindSpawn, NodeID: lineage.SpawnNodeID(lin.RunID, s.child), ParentID: "task-" + s.child, Status: event.StatusOK},
			event.SpawnPayload{ChildRunID: s.child, Playbook: s.playbook, Depth: lin.Depth + 1, Budget: max(lin.Budget, 1)})
	}
	rc := 0
	runPayload.RC = &rc
	add(event.Envelope{Kind: event.KindRun, NodeID: lin.RunID, ParentID: runParent, Status: lineage.RunStatus(status)}, runPayload)
	if err := os.WriteFile(filepath.Join(p.dir, runEventStreamFile), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// spawnHarness runs a spawnExecutor against scripted fake runs.
type spawnHarness struct {
	t       *testing.T
	scripts map[string]fakeScript
	plans   []*runPlan
	x       *spawnExecutor
	now     time.Time
}

func newSpawnHarness(t *testing.T, scripts map[string]fakeScript) *spawnHarness {
	h := &spawnHarness{t: t, scripts: scripts, now: time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)}
	h.x = &spawnExecutor{
		run: func(_ context.Context, p *runPlan) string {
			h.plans = append(h.plans, p)
			sc := h.scripts[p.runID]
			writeFakeRun(t, p, sc)
			if sc.status == "" {
				return "successful"
			}
			return sc.status
		},
		now: func() time.Time { return h.now },
	}
	return h
}

// spawnRootPlan returns a root plan under a temp artifacts dir and writes the
// root's artifacts from scripts["root"].
func (h *spawnHarness) root(budget, maxDepth int) *runPlan {
	lin := exec.Lineage{RunID: "root", RootRunID: "root", MaxDepth: maxDepth, Budget: budget}
	extra := map[string]any{"user": "u", "over": "parent"}
	maps.Copy(extra, lin.ExtraVars())
	p := &runPlan{
		runID: "root",
		dir:   filepath.Join(h.t.TempDir(), "root"),
		dd: datadir.DataDir{
			Inventory: []byte("localhost\n"),
			EnvVars:   map[string]any{exec.RunIDEnv: "root", "ANSIBLE_HOST_KEY_CHECKING": "false"},
			ExtraVars: extra,
			Cmdline:   []string{"--diff"},
			Ident:     "root",
			Playbook:  "site.yml",
			Kwargs:    map[string]any{"limit": "all", "forks": int64(5)},
		},
		target:  runTargetConfig{Kind: runTargetContainer, Image: "ee:1"},
		opts:    exec.RunOpts{Image: "ee:1", Env: map[string]string{exec.RunIDEnv: "root"}, Labels: lin.Labels()},
		scrub:   newRunScrubber(nil),
		lineage: lin,
	}
	writeFakeRun(h.t, p, h.scripts["root"])
	return p
}

func (h *spawnHarness) plan(id string) *runPlan {
	for _, p := range h.plans {
		if p.runID == id {
			return p
		}
	}
	h.t.Fatalf("run %s was not started", id)
	return nil
}

func readLineageDoc(t *testing.T, dir string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, lineage.FileName))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func readEnvelopes(t *testing.T, dir string) []event.Envelope {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, runEventStreamFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []event.Envelope
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e event.Envelope
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("events.jsonl line %q: %v", sc.Text(), err)
		}
		out = append(out, e)
	}
	return out
}

// checkRejected asserts that dir's artifacts record child as rejected with
// reason: the lineage.json record (and, when wantEnvelope, an appended
// failed spawn envelope).
func checkRejected(t *testing.T, dir, parent, child, reason string, now time.Time, wantEnvelope bool) {
	t.Helper()
	doc := readLineageDoc(t, dir)
	if doc["custom_field"] != "keep me" || doc["runner_version"] != "2.4.1" || doc["run_id"] != parent {
		t.Errorf("lineage.json lost fields: %v", doc)
	}
	var rec map[string]any
	for _, s := range doc["spawns"].([]any) {
		m := s.(map[string]any)
		if m["child_run_id"] == child && m["status"] == "failed" {
			rec = m
		}
	}
	if rec == nil {
		t.Fatalf("no failed spawn record for %s in %v", child, doc["spawns"])
	}
	if rec["message"] != reason {
		t.Errorf("record message = %q, want %q", rec["message"], reason)
	}
	if _, ok := rec["request"]; ok {
		t.Errorf("rejected record kept its request: %v", rec)
	}
	if rec["task_uuid"] != "task-"+child || rec["host"] != "localhost" {
		t.Errorf("record lost fields: %v", rec)
	}
	_, x, err := lineage.ReadExtra(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range x.Spawns {
		if s.ChildRunID == child && s.Rejected() {
			found = s.Request == nil && s.Message == reason
		}
	}
	if !found {
		t.Errorf("lineage.ReadExtra does not see %s as rejected: %+v", child, x.Spawns)
	}
	if !wantEnvelope {
		return
	}

	envs := readEnvelopes(t, dir)
	nodeID := lineage.SpawnNodeID(parent, child)
	var orig *event.Envelope
	var maxSeq int64
	ids := map[string]int{}
	for i := range envs[:len(envs)-1] {
		e := envs[i]
		ids[e.ID]++
		maxSeq = max(maxSeq, e.Seq)
		if e.NodeID == nodeID && e.Status == event.StatusOK {
			orig = &envs[i]
		}
	}
	if orig == nil {
		t.Fatalf("no original spawn envelope %s", nodeID)
	}
	last := envs[len(envs)-1]
	if last.Kind != event.KindSpawn || last.NodeID != nodeID || last.ParentID != orig.ParentID {
		t.Fatalf("appended envelope = %+v, want spawn %s under %s", last, nodeID, orig.ParentID)
	}
	if last.Status != event.StatusFailed || last.Seq != maxSeq+1 || ids[last.ID] != 0 {
		t.Errorf("appended envelope status %s seq %d id %q; want failed, seq %d, a new id", last.Status, last.Seq, last.ID, maxSeq+1)
	}
	if last.RunID != parent || last.RootRunID != orig.RootRunID || last.ParentRunID != orig.ParentRunID {
		t.Errorf("appended envelope lineage = %s/%s/%s", last.RunID, last.ParentRunID, last.RootRunID)
	}
	if !last.Timestamp.Equal(now) || last.EndedAt == nil || !last.EndedAt.Equal(now) {
		t.Errorf("appended envelope times = %v / %v, want %v", last.Timestamp, last.EndedAt, now)
	}
	var pl event.SpawnPayload
	if err := json.Unmarshal(last.Payload, &pl); err != nil {
		t.Fatal(err)
	}
	if pl.Message != reason || pl.ChildRunID != child {
		t.Errorf("appended payload = %+v", pl)
	}
	if err := last.Validate(); err != nil {
		t.Errorf("appended envelope does not validate: %v", err)
	}
}

func TestSpawnExecutorBreadthFirstTree(t *testing.T) {
	h := newSpawnHarness(t, map[string]fakeScript{
		"root": {spawns: []fakeSpawn{
			{child: "c1", playbook: "a.yml", limit: "web", extra: map[string]any{"over": "req", "new": 1.0, "tfansible_budget": 99.0}},
			{child: "c2", playbook: "b.yml"},
		}},
		"c1": {spawns: []fakeSpawn{{child: "g1", playbook: "g.yml"}}},
	})
	root := h.root(5, 3)
	before := struct {
		extra, kwargs, envVars map[string]any
		env, labels            map[string]string
		cmdline                []string
	}{maps.Clone(root.dd.ExtraVars), maps.Clone(root.dd.Kwargs), maps.Clone(root.dd.EnvVars), maps.Clone(root.opts.Env), maps.Clone(root.opts.Labels), slices.Clone(root.dd.Cmdline)}

	out, warns, err := h.x.execute(context.Background(), root, "successful")
	if err != nil || len(warns) != 0 {
		t.Fatalf("execute: %v, warnings %v", err, warns)
	}
	var order []string
	for _, o := range out {
		order = append(order, o.RunID)
		if o.Rejected || o.Status != "successful" {
			t.Errorf("outcome %+v, want a successful start", o)
		}
	}
	if !slices.Equal(order, []string{"c1", "c2", "g1"}) {
		t.Fatalf("start order = %v, want c1 c2 g1", order)
	}

	want := []struct {
		id, parent, playbook, limit string
		depth, budget               int
	}{
		{"c1", "root", "a.yml", "web", 1, 4},
		{"c2", "root", "b.yml", "all", 1, 3},
		{"g1", "c1", "g.yml", "web", 2, 2},
	}
	for i, w := range want {
		p := h.plan(w.id)
		if dir := filepath.Join(root.dir, w.id); p.dir != dir || out[i].Dir != dir {
			t.Errorf("%s dir = %s (outcome %s), want %s", w.id, p.dir, out[i].Dir, dir)
		}
		if _, err := os.Stat(filepath.Join(root.dir, w.id, runEventStreamFile)); err != nil {
			t.Errorf("%s has no events.jsonl: %v", w.id, err)
		}
		wl := exec.Lineage{RunID: w.id, ParentRunID: w.parent, RootRunID: "root", Depth: w.depth, MaxDepth: 3, Budget: w.budget}
		if p.lineage != wl {
			t.Errorf("%s lineage = %+v, want %+v", w.id, p.lineage, wl)
		}
		if out[i].ParentRunID != w.parent || out[i].Depth != w.depth {
			t.Errorf("%s outcome = %+v", w.id, out[i])
		}
		if !reflect.DeepEqual(p.opts.Labels, wl.Labels()) {
			t.Errorf("%s labels = %v", w.id, p.opts.Labels)
		}
		if p.runID != w.id || p.dd.Ident != w.id || p.opts.Env[exec.RunIDEnv] != w.id || p.dd.EnvVars[exec.RunIDEnv] != w.id {
			t.Errorf("%s ids: runID %s ident %s env %v envvars %v", w.id, p.runID, p.dd.Ident, p.opts.Env, p.dd.EnvVars)
		}
		if p.dd.Playbook != w.playbook || p.dd.Kwargs["limit"] != w.limit || p.dd.Kwargs["forks"] != int64(5) {
			t.Errorf("%s playbook %s kwargs %v", w.id, p.dd.Playbook, p.dd.Kwargs)
		}
		for k, v := range wl.ExtraVars() {
			if p.dd.ExtraVars[k] != v {
				t.Errorf("%s extra var %s = %v, want %v", w.id, k, p.dd.ExtraVars[k], v)
			}
		}
		if !reflect.DeepEqual(p.target, root.target) || p.opts.Image != "ee:1" || string(p.dd.Inventory) != "localhost\n" || p.dd.EnvVars["ANSIBLE_HOST_KEY_CHECKING"] != "false" {
			t.Errorf("%s did not inherit the root's target/inventory/env", w.id)
		}
	}
	// Request extra vars merge over the parent's; descendants inherit them.
	for _, id := range []string{"c1", "g1"} {
		ev := h.plan(id).dd.ExtraVars
		if ev["user"] != "u" || ev["over"] != "req" || ev["new"] != 1.0 {
			t.Errorf("%s extra vars = %v", id, ev)
		}
	}
	if ev := h.plan("c2").dd.ExtraVars; ev["over"] != "parent" || ev["new"] != nil {
		t.Errorf("c2 extra vars = %v", ev)
	}
	// Nothing upstream was mutated.
	if !reflect.DeepEqual(before.extra, root.dd.ExtraVars) || !reflect.DeepEqual(before.kwargs, root.dd.Kwargs) ||
		!reflect.DeepEqual(before.envVars, root.dd.EnvVars) || !reflect.DeepEqual(before.env, root.opts.Env) ||
		!reflect.DeepEqual(before.labels, root.opts.Labels) || !slices.Equal(before.cmdline, root.dd.Cmdline) ||
		root.runID != "root" || root.dir == "" || root.dd.Playbook != "site.yml" {
		t.Errorf("root plan was mutated: %+v", root.dd)
	}
	if c1 := h.plan("c1"); c1.dd.ExtraVars[exec.ExtraVarRunID] != "c1" || c1.dd.Kwargs["limit"] != "web" || c1.opts.Env[exec.RunIDEnv] != "c1" {
		t.Errorf("c1 plan was mutated by g1: %v %v", c1.dd.ExtraVars, c1.opts.Env)
	}
}

func TestSpawnExecutorDepthLimit(t *testing.T) {
	h := newSpawnHarness(t, map[string]fakeScript{
		"root": {spawns: []fakeSpawn{{child: "c1", playbook: "a.yml"}}},
		"c1":   {spawns: []fakeSpawn{{child: "g1", playbook: "g.yml"}}},
	})
	root := h.root(10, 1)
	out, warns, err := h.x.execute(context.Background(), root, "successful")
	if err != nil || len(warns) != 0 {
		t.Fatalf("execute: %v, warnings %v", err, warns)
	}
	reason := "rejected: child depth 2 exceeds max_depth 1 of root run root"
	if len(out) != 2 || out[0].RunID != "c1" || out[0].Rejected || !out[1].Rejected || out[1].RunID != "g1" || out[1].Message != reason || out[1].Status != "" || out[1].ParentRunID != "c1" {
		t.Fatalf("outcomes = %+v", out)
	}
	if len(h.plans) != 1 {
		t.Errorf("started %d runs, want 1", len(h.plans))
	}
	c1dir := filepath.Join(root.dir, "c1")
	checkRejected(t, c1dir, "c1", "g1", reason, h.now, true)
	if ch := readLineageDoc(t, c1dir)["children"].([]any); len(ch) != 0 {
		t.Errorf("children = %v, want none", ch)
	}
}

func TestSpawnExecutorBudgetExhausted(t *testing.T) {
	h := newSpawnHarness(t, map[string]fakeScript{
		"root": {spawns: []fakeSpawn{{child: "c1", playbook: "a.yml"}, {child: "c2", playbook: "b.yml"}}},
	})
	root := h.root(1, 3)
	var progress []string
	h.x.progress = func(s string) { progress = append(progress, s) }
	out, warns, err := h.x.execute(context.Background(), root, "successful")
	if err != nil || len(warns) != 0 {
		t.Fatalf("execute: %v, warnings %v", err, warns)
	}
	reason := "rejected: budget exhausted (root run root has no budget left)"
	if len(out) != 2 || out[0].RunID != "c1" || out[0].Status != "successful" || !out[1].Rejected || out[1].Message != reason {
		t.Fatalf("outcomes = %+v", out)
	}
	if p := h.plan("c1"); p.lineage.Budget != 0 || p.dd.ExtraVars[exec.ExtraVarBudget] != 0 {
		t.Errorf("c1 budget = %d / %v, want 0", p.lineage.Budget, p.dd.ExtraVars[exec.ExtraVarBudget])
	}
	if len(h.plans) != 1 {
		t.Errorf("started %d runs, want 1", len(h.plans))
	}
	if len(progress) == 0 {
		t.Error("no progress lines")
	}
	checkRejected(t, root.dir, "root", "c2", reason, h.now, true)
	doc := readLineageDoc(t, root.dir)
	if ch := doc["children"].([]any); !reflect.DeepEqual(ch, []any{"c1"}) {
		t.Errorf("children = %v, want [c1]", ch)
	}
	first := doc["spawns"].([]any)[0].(map[string]any)
	if first["status"] != "ok" || first["request"] == nil || first["message"] != nil {
		t.Errorf("accepted record changed: %v", first)
	}
	if doc["budget"] != 1.0 || doc["lineage_version"] != 1.0 || doc["started"] != "2026-11-14T10:00:00Z" {
		t.Errorf("lineage.json fields changed: %v", doc)
	}
	if entries, _ := os.ReadDir(root.dir); slices.ContainsFunc(entries, func(e os.DirEntry) bool { return strings.Contains(e.Name(), ".tmp") }) {
		t.Errorf("temp file left behind: %v", entries)
	}
}

func TestSpawnExecutorFailedParent(t *testing.T) {
	t.Run("root", func(t *testing.T) {
		h := newSpawnHarness(t, map[string]fakeScript{
			"root": {status: "failed", spawns: []fakeSpawn{{child: "c1", playbook: "a.yml"}}},
		})
		root := h.root(5, 3)
		out, warns, err := h.x.execute(context.Background(), root, "failed")
		if err != nil || len(warns) != 0 {
			t.Fatalf("execute: %v, warnings %v", err, warns)
		}
		reason := "rejected: parent run root ended failed"
		if len(h.plans) != 0 || len(out) != 1 || !out[0].Rejected || out[0].Message != reason {
			t.Fatalf("plans %d, outcomes %+v", len(h.plans), out)
		}
		checkRejected(t, root.dir, "root", "c1", reason, h.now, true)
	})
	t.Run("child", func(t *testing.T) {
		h := newSpawnHarness(t, map[string]fakeScript{
			"root": {spawns: []fakeSpawn{{child: "c1", playbook: "a.yml"}}},
			"c1":   {status: "timeout", spawns: []fakeSpawn{{child: "g1", playbook: "g.yml"}}},
		})
		root := h.root(5, 3)
		out, warns, err := h.x.execute(context.Background(), root, "successful")
		if err != nil || len(warns) != 0 {
			t.Fatalf("execute: %v, warnings %v", err, warns)
		}
		reason := "rejected: parent run c1 ended timeout"
		if len(h.plans) != 1 || len(out) != 2 || out[0].Status != "timeout" || !out[1].Rejected || out[1].Message != reason {
			t.Fatalf("plans %d, outcomes %+v", len(h.plans), out)
		}
		checkRejected(t, filepath.Join(root.dir, "c1"), "c1", "g1", reason, h.now, true)
	})
}

func TestSpawnExecutorDuplicateChildID(t *testing.T) {
	h := newSpawnHarness(t, map[string]fakeScript{
		"root": {spawns: []fakeSpawn{{child: "c1", playbook: "a.yml"}, {child: "c2", playbook: "b.yml"}}},
		"c1":   {spawns: []fakeSpawn{{child: "root", playbook: "x.yml"}}},
		"c2":   {spawns: []fakeSpawn{{child: "c1", playbook: "y.yml"}, {child: "g2", playbook: "z.yml"}}},
	})
	root := h.root(10, 3)
	out, warns, err := h.x.execute(context.Background(), root, "successful")
	if err != nil || len(warns) != 0 {
		t.Fatalf("execute: %v, warnings %v", err, warns)
	}
	var got []string
	for _, o := range out {
		s := o.RunID + "<" + o.ParentRunID
		if o.Rejected {
			s += " " + o.Message
		}
		got = append(got, s)
	}
	want := []string{
		"c1<root", "c2<root",
		"root<c1 rejected: child_run_id 'root' is already used in run tree root",
		"c1<c2 rejected: child_run_id 'c1' is already used in run tree root",
		"g2<c2",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("outcomes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(h.plans) != 3 || h.plan("c1").dd.Playbook != "a.yml" {
		t.Errorf("started %d runs; c1 playbook %s", len(h.plans), h.plan("c1").dd.Playbook)
	}
	// g2 is the third child the tree started.
	if g2 := h.plan("g2"); g2.lineage.Budget != 7 {
		t.Errorf("g2 budget = %d, want 7", g2.lineage.Budget)
	}
	checkRejected(t, filepath.Join(root.dir, "c1"), "c1", "root", want[2][len("root<c1 "):], h.now, true)
	checkRejected(t, filepath.Join(root.dir, "c2"), "c2", "c1", want[3][len("c1<c2 "):], h.now, true)
	if ch := readLineageDoc(t, filepath.Join(root.dir, "c2"))["children"].([]any); !reflect.DeepEqual(ch, []any{"g2"}) {
		t.Errorf("c2 children = %v, want [g2]", ch)
	}
}

func TestSpawnExecutorMissingRequestAndCancel(t *testing.T) {
	h := newSpawnHarness(t, map[string]fakeScript{
		"root": {spawns: []fakeSpawn{{child: "c1", playbook: "a.yml", noRequest: true}, {child: "c2", playbook: "b.yml"}}},
	})
	root := h.root(5, 3)
	// No events.jsonl: the lineage is still amended and a warning names the file.
	if err := os.Remove(filepath.Join(root.dir, runEventStreamFile)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.x.run = func(_ context.Context, p *runPlan) string {
		h.plans = append(h.plans, p)
		cancel()
		return "successful"
	}
	out, warns, err := h.x.execute(ctx, root, "successful")
	if err == nil {
		t.Error("execute after cancel returned no error")
	}
	if len(out) != 2 || !out[0].Rejected || !strings.Contains(out[0].Message, "has no request") || out[1].RunID != "c2" || out[1].Rejected {
		t.Fatalf("outcomes = %+v", out)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], runEventStreamFile) {
		t.Errorf("warnings = %v", warns)
	}
	checkRejected(t, root.dir, "root", "c1", out[0].Message, h.now, false)
}
