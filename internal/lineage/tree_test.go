package lineage

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// shape renders a tree as "id(status)[child child]" with "!" for a missing
// run, so a case states the whole expected structure on one line.
func shape(t RunTree) string {
	var b strings.Builder
	b.WriteString(t.Record.RunID)
	if t.Missing {
		b.WriteString("!")
	} else {
		b.WriteString("(" + t.Record.Status + ")")
	}
	if len(t.Children) > 0 {
		b.WriteString("[")
		for i, c := range t.Children {
			if i > 0 {
				b.WriteString(" ")
			}
			b.WriteString(shape(c))
		}
		b.WriteString("]")
	}
	return b.String()
}

func TestTree(t *testing.T) {
	tests := []struct {
		name     string
		dir      string
		root     string
		want     string
		wantErr  string
		notExist bool
	}{
		{name: "nested tree in spawn order", dir: "ok", root: "root",
			want: "root(successful)[a(successful)[c(successful)] b(failed)]"},
		{name: "subtree", dir: "ok", root: "a", want: "a(successful)[c(successful)]"},
		{name: "leaf", dir: "ok", root: "b", want: "b(failed)"},
		{name: "missing child is a placeholder", dir: "missing", root: "root", want: "root(canceled)[gone!]"},
		{name: "missing root", dir: "ok", root: "nope", notExist: true},
		{name: "empty root id", dir: "ok", root: "", wantErr: "empty root run id"},
		{name: "cycle", dir: "cycle", root: "x", wantErr: "reached twice"},
		{name: "child id escaping the root", dir: "escape", root: "root", wantErr: "invalid child run id"},
		{name: "corrupt child lineage", dir: "corrupt", root: "root", wantErr: "decode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Tree(filepath.Join("testdata", "tree", tt.dir), tt.root)
			switch {
			case tt.notExist:
				if !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("err = %v, want fs.ErrNotExist", err)
				}
				return
			case tt.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			case err != nil:
				t.Fatal(err)
			}
			if s := shape(got); s != tt.want {
				t.Fatalf("tree = %s\nwant   %s", s, tt.want)
			}
		})
	}
}

func TestTreeDirsAndLineage(t *testing.T) {
	root := filepath.Join("testdata", "tree", "ok")
	got, err := Tree(root, "root")
	if err != nil {
		t.Fatal(err)
	}
	if got.Dir != filepath.Join(root, "root") {
		t.Errorf("root dir = %s", got.Dir)
	}
	c := got.Children[0].Children[0]
	// c lives one level down, in artifacts/<ident>.
	if c.Dir != filepath.Join(root, "c", "7f3e-ident") || c.Record.Ident != "7f3e-ident" {
		t.Errorf("c dir = %s ident = %s", c.Dir, c.Record.Ident)
	}
	if c.Record.ParentRunID != "a" || c.Record.RootRunID != "root" || c.Record.Depth != 2 {
		t.Errorf("c lineage = %+v", c.Record)
	}
	if got.Children[1].Record.RC != 2 {
		t.Errorf("b rc = %d", got.Children[1].Record.RC)
	}

	miss, err := Tree(filepath.Join("testdata", "tree", "missing"), "root")
	if err != nil {
		t.Fatal(err)
	}
	gone := miss.Children[0]
	if !gone.Missing || gone.Dir != filepath.Join("testdata", "tree", "missing", "root", "gone") || gone.Children == nil {
		t.Errorf("placeholder = %+v", gone)
	}
}

// TestTreeNestedArtifacts: the spawn executor keeps every descendant under
// <artifactsRoot>/<rootRunID>/<run_id>; a run found only at the flat
// <artifactsRoot>/<run_id> (the older layout) is still read.
func TestTreeNestedArtifacts(t *testing.T) {
	base := t.TempDir()
	write := func(dir, runID, parent string, children ...string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		doc, _ := json.Marshal(map[string]any{"run_id": runID, "parent_run_id": parent, "root_run_id": "root",
			"status": "successful", "children": children})
		if err := os.WriteFile(filepath.Join(dir, FileName), doc, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(base, "root"), "root", "", "a", "flat", "gone")
	write(filepath.Join(base, "root", "a"), "a", "root", "b")
	write(filepath.Join(base, "root", "b"), "b", "a") // a grandchild is flat under the root run too
	write(filepath.Join(base, "flat"), "flat", "root")
	// A same-named flat directory loses to the nested one.
	write(filepath.Join(base, "a"), "a", "root", "decoy")

	got, err := Tree(base, "root")
	if err != nil {
		t.Fatal(err)
	}
	if s := shape(got); s != "root(successful)[a(successful)[b(successful)] flat(successful) gone!]" {
		t.Fatalf("tree = %s", s)
	}
	dirs := []string{got.Children[0].Dir, got.Children[0].Children[0].Dir, got.Children[1].Dir, got.Children[2].Dir}
	want := []string{filepath.Join(base, "root", "a"), filepath.Join(base, "root", "b"), filepath.Join(base, "flat"),
		filepath.Join(base, "root", "gone")}
	if !slices.Equal(dirs, want) {
		t.Fatalf("dirs %v, want %v", dirs, want)
	}
}
