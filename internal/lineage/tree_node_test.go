package lineage

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
	sdklineage "github.com/JerryBalmer1/terraform-provider-ansible/sdk/lineage"
)

// nodeShape renders an sdk tree as "kind:id(status)[...]".
func nodeShape(n *sdklineage.Node) string {
	var b strings.Builder
	b.WriteString(string(n.Kind) + ":" + n.ID + "(" + string(n.Status) + ")")
	if len(n.Children) > 0 {
		b.WriteString("[")
		for i, c := range n.Children {
			if i > 0 {
				b.WriteString(" ")
			}
			b.WriteString(nodeShape(c))
		}
		b.WriteString("]")
	}
	return b.String()
}

func readNode(t *testing.T, dir, root string) *sdklineage.Node {
	t.Helper()
	tree, extras, err := ReadTree(filepath.Join("testdata", "tree", dir), root)
	if err != nil {
		t.Fatal(err)
	}
	return tree.Node(extras)
}

func TestTreeNode(t *testing.T) {
	tests := []struct {
		dir, root, want string
		count           map[event.Kind]int
	}{
		{dir: "ok", root: "root",
			want:  "run:root(ok)[spawn:root/spawn/a(ok)[run:a(ok)[spawn:a/spawn/c(ok)[run:c(ok)]]] spawn:root/spawn/b(ok)[run:b(failed)]]",
			count: map[event.Kind]int{event.KindRun: 4, event.KindSpawn: 3}},
		{dir: "ok", root: "b", want: "run:b(failed)", count: map[event.Kind]int{event.KindRun: 1}},
		{dir: "missing", root: "root",
			want:  "run:root(cancelled)[spawn:root/spawn/gone(pending)[run:gone(pending)]]",
			count: map[event.Kind]int{event.KindRun: 2, event.KindSpawn: 1}},
		{dir: "spawned", root: "root",
			want: "run:root(ok)[spawn:root/spawn/a(ok)[run:a(running)] spawn:root/spawn/root(failed) " +
				"spawn:root/spawn/lost(ok)[run:lost(pending)] spawn:root/spawn/deep(failed) spawn:root/spawn/broke(failed)]",
			count: map[event.Kind]int{event.KindRun: 3, event.KindSpawn: 5}},
	}
	for _, tt := range tests {
		t.Run(tt.dir+"/"+tt.root, func(t *testing.T) {
			n := readNode(t, tt.dir, tt.root)
			if s := nodeShape(n); s != tt.want {
				t.Fatalf("tree = %s\nwant   %s", s, tt.want)
			}
			got := n.Count()
			if len(got) != len(tt.count) {
				t.Fatalf("count = %v", got)
			}
			for k, v := range tt.count {
				if got[k] != v {
					t.Fatalf("count = %v, want %v", got, tt.count)
				}
			}
		})
	}
}

func TestTreeNodeFields(t *testing.T) {
	n := readNode(t, "ok", "root")
	// Walk: pre-order, run > spawn > run, every spawn's RunID is its parent run.
	var order []string
	err := n.Walk(func(c *sdklineage.Node, depth int, path []*sdklineage.Node) error {
		order = append(order, c.ID)
		switch c.Kind {
		case event.KindRun:
			if c.RunID != c.ID || depth%2 != 0 {
				t.Errorf("run %s: run_id %s depth %d", c.ID, c.RunID, depth)
			}
		case event.KindSpawn:
			parent := path[len(path)-1]
			if parent.Kind != event.KindRun || c.RunID != parent.ID || c.Name != c.Children[0].ID {
				t.Errorf("spawn %s under %s: %+v", c.ID, parent.ID, c)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "root,root/spawn/a,a,a/spawn/c,c,root/spawn/b,b" {
		t.Fatalf("walk order %v", order)
	}
	if p := n.Path("c"); len(p) != 5 || n.Depth() != 4 {
		t.Fatalf("path %d depth %d", len(p), n.Depth())
	}

	// Timestamps, names and the missing child's playbook from its spawn record.
	s := readNode(t, "spawned", "root")
	start := time.Date(2026, 11, 5, 2, 44, 16, 692854000, time.UTC)
	if s.Name != "site.yml" || s.StartedAt == nil || !s.StartedAt.Equal(start) || s.EndedAt == nil || !s.EndedAt.After(start) {
		t.Fatalf("root %+v", s)
	}
	a := s.Find("a")
	if a.Name != "child.yml" || a.StartedAt == nil || a.EndedAt != nil {
		t.Fatalf("running child %+v", a)
	}
	lost := s.Find("lost")
	if lost.Name != "lost.yml" || lost.StartedAt != nil || lost.EndedAt != nil || lost.Status != event.StatusPending {
		t.Fatalf("missing child %+v", lost)
	}

	// Without extras the tree is the same shape; spawn data is just absent.
	tree, err := Tree(filepath.Join("testdata", "tree", "spawned"), "root")
	if err != nil {
		t.Fatal(err)
	}
	bare := tree.Node(nil)
	if nodeShape(bare) != "run:root(ok)[spawn:root/spawn/a(ok)[run:a(running)] spawn:root/spawn/lost(pending)[run:lost(pending)]]" {
		t.Fatalf("bare %s", nodeShape(bare))
	}
	if bare.Find("lost").Name != "" {
		t.Fatalf("bare lost %+v", bare.Find("lost"))
	}
}
