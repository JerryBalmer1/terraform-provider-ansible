package lineage

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

// parentKinds lists which kinds each kind may hang under.
var parentKinds = map[event.Kind][]event.Kind{
	event.KindStage: {event.KindPlan},
	event.KindRun:   {event.KindStage, event.KindSpawn},
	event.KindPlay:  {event.KindRun},
	event.KindTask:  {event.KindPlay},
	event.KindSpawn: {event.KindTask, event.KindRun},
}

// Builder folds an event stream into a tree. Events may arrive in any order
// and from several streams; they are applied in Seq order when Root is called.
// Several events for one node merge: the highest Seq sets the status, the
// earliest started_at and the latest ended_at win.
type Builder struct {
	events []event.Envelope
}

// Add queues events. Each must pass Envelope.Validate.
func (b *Builder) Add(evs ...event.Envelope) error {
	for _, e := range evs {
		if err := e.Validate(); err != nil {
			return err
		}
		b.events = append(b.events, e)
	}
	return nil
}

// Build is Builder.Add followed by Builder.Root.
func Build(evs []event.Envelope) (*Node, error) {
	var b Builder
	if err := b.Add(evs...); err != nil {
		return nil, err
	}
	return b.Root()
}

type slot struct {
	node     *Node
	parentID string
	seq      int64 // highest seq applied
}

// Root assembles the tree. There must be exactly one root: a plan, or, for a
// stream with no plan (a run started outside an orchestrator), a root run
// with an empty parent_id. Every other node's parent must exist with an
// allowed kind, and every node must be reachable from the root.
func (b *Builder) Root() (*Node, error) {
	evs := slices.Clone(b.events)
	slices.SortStableFunc(evs, func(x, y event.Envelope) int {
		switch {
		case x.Seq < y.Seq:
			return -1
		case x.Seq > y.Seq:
			return 1
		}
		return 0
	})

	slots := map[string]*slot{}
	var order []string // first appearance, which is creation order
	for _, e := range evs {
		s, ok := slots[e.NodeID]
		if !ok {
			s = &slot{node: &Node{Kind: e.Kind, ID: e.NodeID, RunID: e.RunID}, parentID: e.ParentID, seq: -1}
			slots[e.NodeID] = s
			order = append(order, e.NodeID)
		}
		if s.node.Kind != e.Kind {
			return nil, fmt.Errorf("lineage: node %q is both %s and %s", e.NodeID, s.node.Kind, e.Kind)
		}
		if s.parentID != e.ParentID {
			return nil, fmt.Errorf("lineage: node %q has parents %q and %q", e.NodeID, s.parentID, e.ParentID)
		}
		if err := apply(s, e); err != nil {
			return nil, err
		}
	}

	var root *Node
	for _, id := range order {
		s := slots[id]
		if s.node.Kind == event.KindPlan || (s.node.Kind == event.KindRun && s.parentID == "") {
			if root != nil {
				return nil, fmt.Errorf("lineage: two roots, %s %q and %s %q", root.Kind, root.ID, s.node.Kind, id)
			}
			root = s.node
			continue
		}
		p, ok := slots[s.parentID]
		if !ok {
			return nil, fmt.Errorf("lineage: %s %q has unknown parent %q", s.node.Kind, id, s.parentID)
		}
		if !slices.Contains(parentKinds[s.node.Kind], p.node.Kind) {
			return nil, fmt.Errorf("lineage: %s %q cannot sit under %s %q", s.node.Kind, id, p.node.Kind, p.node.ID)
		}
		p.node.Children = append(p.node.Children, s.node)
	}
	if root == nil {
		return nil, errors.New("lineage: no plan event and no root run")
	}

	// Anything not reachable from the plan is part of a parent cycle.
	seen := 0
	_ = root.Walk(func(*Node, int, []*Node) error { seen++; return nil })
	if seen != len(slots) {
		return nil, fmt.Errorf("lineage: %d of %d nodes are not reachable from root %q (parent cycle)", len(slots)-seen, len(slots), root.ID)
	}
	return root, nil
}

func apply(s *slot, e event.Envelope) error {
	n := s.node
	if e.Seq >= s.seq {
		n.Status = e.Status
		s.seq = e.Seq
	}
	if e.StartedAt != nil && (n.StartedAt == nil || e.StartedAt.Before(*n.StartedAt)) {
		n.StartedAt = timePtr(*e.StartedAt)
	}
	if e.EndedAt != nil && (n.EndedAt == nil || e.EndedAt.After(*n.EndedAt)) {
		n.EndedAt = timePtr(*e.EndedAt)
	}
	if n.Name != "" {
		return nil
	}
	p, err := e.DecodePayload()
	if err != nil {
		return err
	}
	switch v := p.(type) {
	case *event.PlanPayload:
		n.Name = v.Name
	case *event.StagePayload:
		n.Name = v.Name
	case *event.RunPayload:
		n.Name = v.Playbook
	case *event.PlayPayload:
		n.Name = v.Name
	case *event.TaskPayload:
		n.Name = v.Name
	case *event.SpawnPayload:
		n.Name = v.ChildRunID
	}
	return nil
}

func timePtr(t time.Time) *time.Time { return &t }
