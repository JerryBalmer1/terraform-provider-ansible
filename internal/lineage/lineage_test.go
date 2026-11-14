package lineage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testdata/failed and testdata/ok are real artifacts from ansible-runner
// 2.4.3 / ansible-core 2.21.6 worker runs with this tree's plugin installed
// (two local hosts; the failed run fails a task on h2).

func copyTree(t *testing.T, src string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), filepath.Base(src))
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestReadPluginLineageFailed(t *testing.T) {
	l, x, err := ReadExtra("testdata/failed")
	if err != nil {
		t.Fatal(err)
	}
	if x.Source != SourcePlugin || l.RunID != "my-run" || l.Ident != "run1" || l.Status != "failed" || l.RC != 2 {
		t.Fatalf("lineage %+v extra %+v", l, x)
	}
	if !slices.Equal(l.FailedHosts, []string{"h2"}) || !slices.Equal(l.ChangedHosts, []string{"h1", "h2"}) {
		t.Fatalf("hosts: failed %v changed %v", l.FailedHosts, l.ChangedHosts)
	}
	if l.Stats["h2"]["failures"] != 1 || l.Stats["h1"]["ok"] != 3 || l.Stats["h1"]["skipped"] != 1 {
		t.Fatalf("stats %v", l.Stats)
	}
	if len(x.FailedTasks) != 1 || x.FailedTasks[0].Task != "fail on h2" || x.FailedTasks[0].Msg != "boom on h2" {
		t.Fatalf("failed tasks %+v", x.FailedTasks)
	}
	if l.Playbook != "site.yml" || l.Started == "" || l.Finished == "" {
		t.Fatalf("meta %+v", l)
	}
	if x.ArtifactData["answer"] == nil {
		t.Fatalf("artifact_data %v", x.ArtifactData)
	}
}

func TestReadFallbackMatchesPlugin(t *testing.T) {
	for _, name := range []string{"failed", "ok"} {
		t.Run(name, func(t *testing.T) {
			want, wantX, err := ReadExtra(filepath.Join("testdata", name))
			if err != nil {
				t.Fatal(err)
			}
			dir := copyTree(t, filepath.Join("testdata", name))
			if err := os.Remove(filepath.Join(dir, FileName)); err != nil {
				t.Fatal(err)
			}
			got, gotX, err := ReadExtra(dir)
			if err != nil {
				t.Fatal(err)
			}
			if gotX.Source != SourceArtifacts {
				t.Fatalf("source %q", gotX.Source)
			}
			// The fallback cannot know the run_id the plugin read from the env.
			if got.RunID != filepath.Base(dir) || got.Status != want.Status || got.RC != want.RC || got.Playbook != want.Playbook {
				t.Fatalf("got %+v want %+v", got, want)
			}
			for host, c := range want.Stats {
				for k, v := range c {
					if got.Stats[host][k] != v {
						t.Fatalf("stats[%s][%s] = %d, want %d", host, k, got.Stats[host][k], v)
					}
				}
			}
			if !slices.Equal(got.FailedHosts, want.FailedHosts) || !slices.Equal(got.ChangedHosts, want.ChangedHosts) {
				t.Fatalf("hosts differ: %v/%v vs %v/%v", got.FailedHosts, got.ChangedHosts, want.FailedHosts, want.ChangedHosts)
			}
			if len(gotX.FailedTasks) != len(wantX.FailedTasks) {
				t.Fatalf("failed tasks %+v vs %+v", gotX.FailedTasks, wantX.FailedTasks)
			}
			if got.Started == "" || got.Finished == "" {
				t.Fatalf("times %q %q", got.Started, got.Finished)
			}
		})
	}
}

func TestReadParentDir(t *testing.T) {
	root := t.TempDir()
	run := copyTree(t, "testdata/ok")
	if err := os.Rename(run, filepath.Join(root, "run2")); err != nil {
		t.Fatal(err)
	}
	l, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if l.Status != "successful" || l.RC != 0 || l.RunID != "ok-run" {
		t.Fatalf("%+v", l)
	}
}

func TestReadMissing(t *testing.T) {
	_, err := Read(filepath.Join(t.TempDir(), "nope"))
	if !errors.Is(err, fs.ErrNotExist) || !errors.Is(err, ErrNoRun) {
		t.Fatalf("got %v", err)
	}
	_, err = Read(t.TempDir())
	if !errors.Is(err, ErrNoRun) {
		t.Fatalf("empty dir: got %v", err)
	}
}

func TestReadEventsSorted(t *testing.T) {
	evs, err := ReadEvents("testdata/failed")
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) < 10 {
		t.Fatalf("%d events", len(evs))
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].Counter < evs[i-1].Counter {
			t.Fatalf("not sorted at %d", i)
		}
	}
	if evs[len(evs)-1].Event != "playbook_on_stats" {
		t.Fatalf("last event %q", evs[len(evs)-1].Event)
	}
}

func TestPluginFiles(t *testing.T) {
	fsys, err := PluginFiles()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pyproject.toml", "ansible_runner_lineage/__init__.py"} {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(b) == 0 {
			t.Fatalf("%s empty", name)
		}
	}
	py, _ := fs.ReadFile(fsys, "pyproject.toml")
	if !strings.Contains(string(py), `[project.entry-points."ansible_runner.plugins"]`) {
		t.Fatal("entry point group missing")
	}
	var files []string
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if strings.Contains(p, "__pycache__") || strings.HasSuffix(p, ".pyc") {
			t.Fatalf("pycache embedded: %s", p)
		}
		if strings.HasPrefix(p, "testee") {
			t.Fatalf("test-only testee/ embedded: %s", p)
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	// Only the pip-installable package ships into user EEs.
	top, _ := fs.ReadDir(fsys, ".")
	var names []string
	for _, e := range top {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "ansible_runner_lineage,pyproject.toml" {
		t.Fatalf("top level = %v (files %v)", names, files)
	}
}

func TestBound(t *testing.T) {
	s := strings.Repeat("é", 400) // 800 bytes
	b := Bound(s)
	if len(b) > maxMsg || !strings.HasSuffix(b, "...") {
		t.Fatalf("len %d", len(b))
	}
	if !strings.HasPrefix(b, "é") || strings.ContainsRune(b, '�') {
		t.Fatal("cut inside a rune")
	}
	if FailureMsg([]byte(`{"censored":"the output has been hidden"}`)) != "the output has been hidden" {
		t.Fatal("censored")
	}
	if FailureMsg([]byte(`{"msg":["a","b"]}`)) != `["a","b"]` {
		t.Fatal("list msg")
	}
}
