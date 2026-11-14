// Package lineage is the composite run tree: every level (plan, stage, run,
// play, task, spawn) is a Node, any Node can hold children, and one Walk works
// at every level.
//
// The shape is plan > stage > run > play > task. A spawned child run hangs
// under a spawn node, which itself sits under the task (or run) that spawned
// it: task > spawn > run > play > task > ... A stream with no plan (a run
// started outside an orchestrator) is rooted at its root run instead.
package lineage

import (
	"errors"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

// Node is one node of the run tree.
type Node struct {
	Kind event.Kind `json:"kind"`
	ID   string     `json:"id"`
	Name string     `json:"name,omitempty"`
	// RunID is the run the node belongs to (empty for plan and stage).
	RunID     string       `json:"run_id,omitempty"`
	Status    event.Status `json:"status"`
	StartedAt *time.Time   `json:"started_at,omitempty"`
	EndedAt   *time.Time   `json:"ended_at,omitempty"`
	Children  []*Node      `json:"children,omitempty"`
}

// SkipChildren, returned by a WalkFunc, skips the node's subtree; the walk
// continues with the next sibling.
var SkipChildren = errors.New("lineage: skip children") //nolint:staticcheck // a control value like fs.SkipDir, not a failure

// WalkFunc is called for each node in pre-order. depth is 0 for the node Walk
// started from; path holds its ancestors from that node down (not including
// n). Return SkipChildren to prune, any other error to stop the walk.
type WalkFunc func(n *Node, depth int, path []*Node) error

// Add appends children to n and returns n.
func (n *Node) Add(children ...*Node) *Node {
	n.Children = append(n.Children, children...)
	return n
}

// Walk visits n and its descendants in pre-order (children in slice order).
// It returns the first error a WalkFunc returns, other than SkipChildren.
func (n *Node) Walk(fn WalkFunc) error {
	if n == nil {
		return nil
	}
	err := n.walk(fn, 0, nil)
	if errors.Is(err, SkipChildren) {
		return nil
	}
	return err
}

func (n *Node) walk(fn WalkFunc, depth int, path []*Node) error {
	if err := fn(n, depth, path); err != nil {
		if errors.Is(err, SkipChildren) {
			return nil
		}
		return err
	}
	// Full slice expression: siblings must not share an appended backing array.
	childPath := append(path[:len(path):len(path)], n)
	for _, c := range n.Children {
		if err := c.walk(fn, depth+1, childPath); err != nil {
			return err
		}
	}
	return nil
}

// errFound stops a walk once Find has its node.
var errFound = errors.New("found")

// FindFunc returns the first node, in walk order, for which match is true.
func (n *Node) FindFunc(match func(*Node) bool) *Node {
	var hit *Node
	_ = n.Walk(func(c *Node, _ int, _ []*Node) error {
		if match(c) {
			hit = c
			return errFound
		}
		return nil
	})
	return hit
}

// Find returns the node with id, or nil.
func (n *Node) Find(id string) *Node {
	return n.FindFunc(func(c *Node) bool { return c.ID == id })
}

// Path returns the nodes from n down to the node with id (both included), or
// nil when id is not in the tree.
func (n *Node) Path(id string) []*Node {
	var out []*Node
	_ = n.Walk(func(c *Node, _ int, path []*Node) error {
		if c.ID == id {
			out = append(append([]*Node{}, path...), c)
			return errFound
		}
		return nil
	})
	return out
}

// Count returns the number of nodes of each kind under and including n.
func (n *Node) Count() map[event.Kind]int {
	out := map[event.Kind]int{}
	_ = n.Walk(func(c *Node, _ int, _ []*Node) error {
		out[c.Kind]++
		return nil
	})
	return out
}

// Depth returns the length of the longest root-to-leaf path minus one (0 for
// a single node).
func (n *Node) Depth() int {
	maxDepth := 0
	_ = n.Walk(func(_ *Node, d int, _ []*Node) error {
		maxDepth = max(maxDepth, d)
		return nil
	})
	return maxDepth
}
