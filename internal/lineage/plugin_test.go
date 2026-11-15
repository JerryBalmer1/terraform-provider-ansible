package lineage

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	iexec "github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

// findPython returns a Python >= 3.9 interpreter, or skips the test. The
// Windows Store "python3" alias exists but fails, so each candidate is run.
func findPython(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"python3", "python"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if exec.Command(path, "-I", "-B", "-c", "import sys; sys.exit(0 if sys.version_info >= (3, 9) else 1)").Run() == nil {
			return path
		}
	}
	t.Skip("no python >= 3.9 on PATH")
	return ""
}

// pluginCopy writes the embedded plugin (what EEs get) to a temp dir and
// returns the directory to put on sys.path. Python runs with -B there, so no
// __pycache__ is ever written, and never into the source tree.
func pluginCopy(t *testing.T) string {
	t.Helper()
	fsys, err := PluginFiles()
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := os.CopyFS(dst, fsys); err != nil {
		t.Fatal(err)
	}
	return dst
}

// pluginDriver feeds the hooks a recorded sequence: argv[1] is a JSON file
// {"pkg", "config": {...}, "calls": [["event"|"status", data], ...]}.
const pluginDriver = `
import json, sys, types
spec = json.load(open(sys.argv[1], encoding="utf-8"))
sys.path.insert(0, spec["pkg"])
import ansible_runner_lineage as p
cfg = types.SimpleNamespace(**spec["config"])
for kind, data in spec["calls"]:
    (p.event_handler if kind == "event" else p.status_handler)(cfg, data)
`

func runPlugin(t *testing.T, py, pkg string, config map[string]any, calls [][2]any) {
	t.Helper()
	dir := t.TempDir()
	spec, _ := json.Marshal(map[string]any{"pkg": pkg, "config": config, "calls": calls})
	specPath := filepath.Join(dir, "spec.json")
	driver := filepath.Join(dir, "driver.py")
	if err := os.WriteFile(specPath, spec, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(driver, []byte(pluginDriver), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py, "-I", "-B", driver, specPath)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, iexec.RunIDEnv+"=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "PYTHONDONTWRITEBYTECODE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("python: %v\n%s", err, out)
	}
}

func okEvent(ident, task string, res any) map[string]any {
	return map[string]any{
		"event": "runner_on_ok", "runner_ident": ident, "created": "2026-11-05T02:44:17+00:00",
		"event_data": map[string]any{
			"host": "h1", "task": task, "task_uuid": "uuid-" + task, "task_action": "tfansible.harness.spawn",
			"play_uuid": "play-1", "res": res,
		},
	}
}

func TestPluginSpawnsAndLineage(t *testing.T) {
	py := findPython(t)
	pkg := pluginCopy(t)
	base := t.TempDir()
	pdd := filepath.Join(base, "pdd")
	art := filepath.Join(pdd, "artifacts", "ident-1")
	if err := os.MkdirAll(filepath.Join(pdd, "env"), 0o755); err != nil {
		t.Fatal(err)
	}
	extravars, _ := json.Marshal(map[string]any{
		iexec.ExtraVarRunID: "root-1", iexec.ExtraVarParentRunID: "", iexec.ExtraVarRootRunID: "root-1",
		iexec.ExtraVarDepth: 0, iexec.ExtraVarMaxDepth: 3, iexec.ExtraVarBudget: 4, "app": "web",
	})
	if err := os.WriteFile(filepath.Join(pdd, "env", "extravars"), extravars, 0o600); err != nil {
		t.Fatal(err)
	}
	spawn := func(id string, depth any) map[string]any {
		return map[string]any{"tfansible_spawn": map[string]any{"child_run_id": id, "playbook": id + ".yml", "depth": depth, "max_depth": 3, "budget": 1}}
	}
	calls := [][2]any{
		{"status", map[string]any{"status": "starting", "runner_ident": "ident-1"}},
		{"event", map[string]any{"event": "playbook_on_start", "runner_ident": "ident-1", "created": "2026-11-05T02:44:16+00:00"}},
		{"event", okEvent("ident-1", "spawn one", spawn("c1", 1))},
		{"event", okEvent("ident-1", "spawn loop", map[string]any{"results": []any{spawn("c2", "1"), spawn("c1", 1), "junk"}})}, // c1 deduped
		{"event", okEvent("ident-1", "bad spawn", map[string]any{"tfansible_spawn": []any{"x"}})},
		{"event", okEvent("ident-1", "no id", map[string]any{"tfansible_spawn": map[string]any{"playbook": "x.yml"}})},
		{"event", okEvent("ident-1", "censored", map[string]any{"censored": "hidden"})},
		{"event", okEvent("ident-1", "garbage res", "not a dict")},
		{"event", "garbage event"},
		{"event", map[string]any{"event": "runner_on_ok", "event_data": nil}},
		{"event", map[string]any{"event": "playbook_on_stats", "runner_ident": "ident-1", "event_data": map[string]any{
			"ok": map[string]any{"h1": 4}, "changed": map[string]any{"h1": 2}}}},
		{"status", map[string]any{"status": "successful", "runner_ident": "ident-1"}},
	}
	// extra_vars (runner's kwarg) overlays env/extravars; the budget string is coerced.
	config := map[string]any{"ident": "ident-1", "artifact_dir": art, "private_data_dir": pdd, "playbook": "site.yml",
		"extra_vars": map[string]any{iexec.ExtraVarBudget: "5"}}
	runPlugin(t, py, pkg, config, calls)

	r, x, err := ReadExtra(art)
	if err != nil {
		t.Fatal(err)
	}
	if r.RunID != "root-1" || r.ParentRunID != "" || r.RootRunID != "root-1" || r.Depth != 0 || r.Budget != 5 || x.MaxDepth != 3 {
		t.Fatalf("lineage %+v extra %+v", r, x)
	}
	if r.Status != "successful" || r.Playbook != "site.yml" || r.Stats["h1"]["changed"] != 2 || x.Source != SourcePlugin {
		t.Fatalf("record %+v", r)
	}
	if !slices.Equal(r.Children, []string{"c1", "c2"}) {
		t.Fatalf("children %v", r.Children)
	}
	want := []SpawnRecord{
		{ChildRunID: "c1", Playbook: "c1.yml", Depth: 1, MaxDepth: 3, Budget: 1, Status: SpawnStatusOK, Task: "spawn one", TaskUUID: "uuid-spawn one",
			TaskAction: "tfansible.harness.spawn", PlayUUID: "play-1", Host: "h1"},
		{ChildRunID: "c2", Playbook: "c2.yml", Depth: 1, MaxDepth: 3, Budget: 1, Status: SpawnStatusOK, Task: "spawn loop", TaskUUID: "uuid-spawn loop",
			TaskAction: "tfansible.harness.spawn", PlayUUID: "play-1", Host: "h1"},
	}
	if !slices.Equal(x.Spawns, want) {
		t.Fatalf("spawns %+v", x.Spawns)
	}

	// The on-disk format: exactly these keys per spawn record, and no
	// extra var other than the tfansible_* lineage ones leaks into the file.
	raw, err := os.ReadFile(filepath.Join(art, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"web"`) {
		t.Fatalf("a non-lineage extra var leaked: %s", raw)
	}
	var doc struct {
		Spawns []map[string]any `json:"spawns"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range doc.Spawns[0] {
			if !yield(k) {
				return
			}
		}
	})
	if strings.Join(keys, ",") != "budget,child_run_id,depth,host,max_depth,play_uuid,playbook,status,task,task_action,task_uuid" {
		t.Fatalf("spawn keys %v", keys)
	}
}

func failedEvent(ident, task string, ignore bool, res any) map[string]any {
	ev := okEvent(ident, task, res)
	ev["event"] = "runner_on_failed"
	ev["event_data"].(map[string]any)["ignore_errors"] = ignore
	return ev
}

// Rejected spawns (failed tasks, with or without ignore_errors) are recorded
// with status failed and their message, but only accepted children go into
// children. A looped task whose final event is runner_on_failed still yields
// its accepted items.
func TestPluginRejectedSpawns(t *testing.T) {
	py := findPython(t)
	pkg := pluginCopy(t)
	art := filepath.Join(t.TempDir(), "artifacts", "ident-1")
	req := func(id string) map[string]any {
		return map[string]any{"child_run_id": id, "parent_run_id": "root-1", "root_run_id": "root-1", "playbook": id + ".yml",
			"limit": "", "extra_vars": map[string]any{"k": "v"}, "depth": 1, "max_depth": 1, "budget": 2}
	}
	accepted := func(id string) map[string]any {
		return map[string]any{"changed": true, "tfansible_spawn": map[string]any{"child_run_id": id, "playbook": id + ".yml",
			"depth": 1, "max_depth": 1, "budget": 2, "status": "ok", "request": req(id)}}
	}
	rejected := func(id string, depth, budget int, msg string) map[string]any {
		return map[string]any{"failed": true, "msg": msg, "tfansible_spawn": map[string]any{"child_run_id": id, "playbook": id + ".yml",
			"depth": depth, "max_depth": 1, "budget": budget, "status": "failed", "message": msg}}
	}
	self := "rejected: child_run_id 'root-1' equals this run's tfansible_run_id"
	deep := "rejected: child depth 2 exceeds tfansible_max_depth 1"
	broke := "rejected: budget exhausted (tfansible_budget 0)"
	calls := [][2]any{
		{"event", okEvent("ident-1", "spawn a", accepted("a"))},
		{"event", failedEvent("ident-1", "spawn self", true, rejected("root-1", 1, 2, self))},
		{"event", failedEvent("ident-1", "spawn loop", false, map[string]any{"failed": true, "results": []any{
			accepted("b"), rejected("deep", 2, 2, deep), rejected("a", 1, 2, "rejected: duplicate"),
		}})},
		{"event", failedEvent("ident-1", "spawn broke", false, rejected("broke", 1, 0, broke))},
		{"event", failedEvent("ident-1", "plain failure", false, map[string]any{"msg": "boom"})},
		{"status", map[string]any{"status": "failed", "runner_ident": "ident-1"}},
	}
	runPlugin(t, py, pkg, map[string]any{"ident": "ident-1", "artifact_dir": art,
		"extra_vars": map[string]any{iexec.ExtraVarRunID: "root-1", iexec.ExtraVarMaxDepth: 1, iexec.ExtraVarBudget: 2}}, calls)

	r, x, err := ReadExtra(art)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Children, []string{"a", "b"}) {
		t.Fatalf("children %v", r.Children)
	}
	type got struct {
		id, task, status, msg string
		budget                int
		hasReq                bool
	}
	var have []got
	for _, sp := range x.Spawns {
		have = append(have, got{sp.ChildRunID, sp.Task, sp.Status, sp.Message, sp.Budget, sp.Request != nil})
		if sp.Rejected() != (sp.Status == SpawnStatusFailed) {
			t.Errorf("%s: Rejected() = %v", sp.ChildRunID, sp.Rejected())
		}
	}
	want := []got{
		{"a", "spawn a", SpawnStatusOK, "", 2, true},
		{"root-1", "spawn self", SpawnStatusFailed, self, 2, false},
		{"b", "spawn loop", SpawnStatusOK, "", 2, true},
		{"deep", "spawn loop", SpawnStatusFailed, deep, 2, false},
		{"broke", "spawn broke", SpawnStatusFailed, broke, 0, false},
	}
	if !slices.Equal(have, want) {
		t.Fatalf("spawns\n got %+v\nwant %+v", have, want)
	}
	if rq := x.Spawns[0].Request; rq.ParentRunID != "root-1" || rq.RootRunID != "root-1" || rq.Playbook != "a.yml" ||
		rq.ExtraVars["k"] != "v" || rq.Depth != 1 || rq.MaxDepth != 1 || rq.Budget != 2 {
		t.Fatalf("request %+v", rq)
	}
	// failed_tasks as before: one per failed task without ignore_errors.
	var tasks []string
	for _, ft := range x.FailedTasks {
		tasks = append(tasks, ft.Task)
	}
	if !slices.Equal(tasks, []string{"spawn loop", "spawn broke", "plain failure"}) {
		t.Fatalf("failed tasks %v", tasks)
	}
	if x.FailedTasks[1].Msg != broke {
		t.Fatalf("failed task msg %q", x.FailedTasks[1].Msg)
	}
}

func TestPluginChildLineageAndFallbacks(t *testing.T) {
	py := findPython(t)
	pkg := pluginCopy(t)
	base := t.TempDir()

	// A child run: lineage from extra_vars alone (no env/extravars file).
	child := filepath.Join(base, "child")
	runPlugin(t, py, pkg, map[string]any{"ident": "kid-ident", "artifact_dir": child, "private_data_dir": filepath.Join(base, "nope"),
		"extra_vars": map[string]any{iexec.ExtraVarRunID: "kid", iexec.ExtraVarParentRunID: "root-1", iexec.ExtraVarRootRunID: "root-1",
			iexec.ExtraVarDepth: 1, iexec.ExtraVarMaxDepth: 3, iexec.ExtraVarBudget: 2}},
		[][2]any{{"status", map[string]any{"status": "failed"}}})
	r, x, err := ReadExtra(child)
	if err != nil {
		t.Fatal(err)
	}
	if r.RunID != "kid" || r.ParentRunID != "root-1" || r.RootRunID != "root-1" || r.Depth != 1 || r.Budget != 2 || x.MaxDepth != 3 ||
		len(r.Children) != 0 || len(x.Spawns) != 0 {
		t.Fatalf("child %+v %+v", r, x)
	}

	// No extra vars at all, a YAML-ish unreadable extravars file: still a
	// lineage, a root run named after the ident.
	pdd := filepath.Join(base, "pdd")
	if err := os.MkdirAll(filepath.Join(pdd, "env"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdd, "env", "extravars"), []byte("{not: [json"), 0o600); err != nil {
		t.Fatal(err)
	}
	solo := filepath.Join(base, "solo")
	runPlugin(t, py, pkg, map[string]any{"ident": "solo-ident", "artifact_dir": solo, "private_data_dir": pdd, "extra_vars": "/a/path"},
		[][2]any{{"status", map[string]any{"status": "canceled"}}})
	r, _, err = ReadExtra(solo)
	if err != nil {
		t.Fatal(err)
	}
	if r.RunID != "solo-ident" || r.RootRunID != "solo-ident" || r.ParentRunID != "" || r.Depth != 0 || r.Status != "canceled" {
		t.Fatalf("solo %+v", r)
	}
}

// TestPluginNamesMatchExec keeps the plugin's extra var names in step with
// exec.ExtraVar*.
func TestPluginNamesMatchExec(t *testing.T) {
	src, err := fs.ReadFile(pluginFS, "plugin/ansible_runner_lineage/__init__.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{iexec.ExtraVarRunID, iexec.ExtraVarParentRunID, iexec.ExtraVarRootRunID,
		iexec.ExtraVarDepth, iexec.ExtraVarMaxDepth, iexec.ExtraVarBudget, SpawnResultKey, iexec.RunIDEnv} {
		if !regexp.MustCompile(`= "` + regexp.QuoteMeta(name) + `"\n`).Match(src) {
			t.Errorf("plugin does not define %q", name)
		}
	}
	if !strings.Contains(string(src), "LINEAGE_VERSION = 1\n") || Version != 1 {
		t.Error("plugin LINEAGE_VERSION and lineage.Version differ")
	}
}
