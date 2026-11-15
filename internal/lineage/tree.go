package lineage

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
	sdklineage "github.com/JerryBalmer1/terraform-provider-ansible/sdk/lineage"
)

// Tree reads the run rootRunID and, recursively, every run listed in its
// Record.Children (accepted spawns only; a rejected spawn has no child run).
// The root run is read with ReadExtra from artifactsRoot/<rootRunID>, which
// may be the artifacts/<ident> directory itself or its parent holding exactly
// one run (the action's layout). Every descendant, at any depth, is read from
// artifactsRoot/<rootRunID>/<run_id> (the spawn executor's layout), falling
// back to artifactsRoot/<run_id> when that does not exist.
//
// rootRunID must be readable; its error is returned as is (matching
// fs.ErrNotExist when the run is missing). A child whose artifacts are
// missing in both places is kept as a placeholder with only Record.RunID, Dir
// (artifactsRoot/<rootRunID>/<run_id>, where it was expected) and Missing
// set, so a tree is still complete when a child run was cancelled before it
// wrote anything. Any other read error, an empty child id, a cycle or a run
// listed twice fails the whole walk.
func Tree(artifactsRoot, rootRunID string) (RunTree, error) {
	t, _, err := ReadTree(artifactsRoot, rootRunID)
	return t, err
}

// ReadTree is Tree plus the Extra of every run it read, keyed by run ID
// (missing runs have no entry). Pass the map to RunTree.Node so spawn nodes
// carry the spawn records.
func ReadTree(artifactsRoot, rootRunID string) (RunTree, map[string]Extra, error) {
	if rootRunID == "" {
		return RunTree{}, nil, errors.New("lineage: tree: empty root run id")
	}
	w := walker{root: artifactsRoot, rootRunID: rootRunID, seen: map[string]bool{}, extras: map[string]Extra{}}
	t, err := w.walk(rootRunID, nil)
	if err != nil {
		return RunTree{}, nil, err
	}
	return t, w.extras, nil
}

type walker struct {
	root      string
	rootRunID string
	seen      map[string]bool
	extras    map[string]Extra
}

func (w *walker) walk(runID string, path []string) (RunTree, error) {
	if !validRunID(runID) {
		return RunTree{}, fmt.Errorf("lineage: tree: invalid child run id %q under %v", runID, path)
	}
	path = append(slices.Clone(path), runID)
	if w.seen[runID] {
		return RunTree{}, fmt.Errorf("lineage: tree: run %q is reached twice (path %v)", runID, path)
	}
	w.seen[runID] = true

	lookup := filepath.Join(w.root, runID)
	if len(path) > 1 {
		// A descendant: nested under the root run first, then flat.
		nested := filepath.Join(w.root, w.rootRunID, runID)
		if _, err := os.Stat(nested); err == nil || !errors.Is(err, fs.ErrNotExist) {
			lookup = nested
		} else if _, err := os.Stat(lookup); errors.Is(err, fs.ErrNotExist) {
			lookup = nested // missing in both: report where it was expected
		}
	}
	rec, x, err := ReadExtra(lookup)
	if err != nil {
		if len(path) > 1 && errors.Is(err, fs.ErrNotExist) {
			return RunTree{Record: Record{RunID: runID}, Dir: lookup, Missing: true, Children: []RunTree{}}, nil
		}
		return RunTree{}, err
	}
	w.extras[runID] = x
	node := RunTree{Record: rec, Dir: x.Dir, Children: make([]RunTree, 0, len(rec.Children))}
	for _, child := range rec.Children {
		sub, err := w.walk(child, path)
		if err != nil {
			return RunTree{}, err
		}
		node.Children = append(node.Children, sub)
	}
	return node, nil
}

// validRunID refuses ids that would leave artifactsRoot when joined to it.
func validRunID(id string) bool {
	return id != "" && id != "." && id != ".." && filepath.Base(id) == id && filepath.IsLocal(id)
}

// SpawnNodeID is the sdk node ID of the spawn that started childRunID from
// parentRunID. It is deterministic so every producer names a spawn the same.
func SpawnNodeID(parentRunID, childRunID string) string {
	return parentRunID + "/spawn/" + childRunID
}

// Node converts t into an sdk run tree (sdk/lineage): a run node per run,
// and each child run hung under a spawn node that sits under its parent run
// (run > spawn > run > ...; sdk/lineage allows spawn under run). extras, as
// returned by ReadTree, supplies the spawn records; it may be nil.
//
// Run node: Kind run, ID and RunID = run_id, Name = playbook, Status =
// RunStatus(status), StartedAt/EndedAt parsed from started/finished when they
// are RFC 3339 (EndedAt only for a terminal status, and never before
// StartedAt). A Missing child is a run node with Status pending, no
// timestamps, and Name = the playbook its spawn record names, if any.
//
// Spawn node: Kind spawn, ID = SpawnNodeID(parent, child), RunID = the
// parent's run_id, Name = child_run_id (as sdk/lineage.Build names spawns).
// An accepted spawn's status is ok once the spawn is known to have happened
// (a spawn record exists, or the child run left artifacts), else pending;
// the child's own outcome is on its run node. A rejected spawn record
// (SpawnRecord.Rejected, by the module or after the fact by the spawn
// executor) is a spawn node with status failed and no child run. The spawn
// payload itself has no Node field; get it with SpawnRecord.Payload from
// extras.
//
// Order: spawn nodes follow the run's spawn records in extras (the order the
// live event stream emits them, so both trees list spawns alike), once per
// child run ID (the first record wins); children in Record.Children with no
// spawn record follow, in Children order.
func (t RunTree) Node(extras map[string]Extra) *sdklineage.Node {
	return runNode(t, extras, nil)
}

func runNode(t RunTree, extras map[string]Extra, spawn *SpawnRecord) *sdklineage.Node {
	r := t.Record
	n := &sdklineage.Node{Kind: event.KindRun, ID: r.RunID, Name: r.Playbook, RunID: r.RunID}
	if t.Missing {
		n.Status = event.StatusPending
		if spawn != nil {
			n.Name = spawn.Playbook
		}
	} else {
		n.Status = RunStatus(r.Status)
		n.StartedAt = parseTime(r.Started)
		if n.Status.Terminal() {
			if end := parseTime(r.Finished); end != nil && (n.StartedAt == nil || !end.Before(*n.StartedAt)) {
				n.EndedAt = end
			}
		}
	}
	children := make(map[string]int, len(t.Children))
	for i, c := range t.Children {
		if _, dup := children[c.Record.RunID]; !dup {
			children[c.Record.RunID] = i
		}
	}
	done := make([]bool, len(t.Children))
	spawnNode := func(childID string, status event.Status) *sdklineage.Node {
		return &sdklineage.Node{
			Kind:   event.KindSpawn,
			ID:     SpawnNodeID(r.RunID, childID),
			Name:   childID,
			RunID:  r.RunID,
			Status: status,
		}
	}
	seen := map[string]bool{}
	if x, ok := extras[r.RunID]; ok {
		for i := range x.Spawns {
			sp := &x.Spawns[i]
			if seen[sp.ChildRunID] {
				continue
			}
			seen[sp.ChildRunID] = true
			ci, hasChild := children[sp.ChildRunID]
			status := event.StatusOK
			if sp.Rejected() {
				status = event.StatusFailed
			}
			s := spawnNode(sp.ChildRunID, status)
			// A rejected record's child is not in Children, so its spawn
			// node has no run under it. Should a hand-edited lineage list
			// it anyway, the child is kept so no run is lost.
			if hasChild && !done[ci] {
				done[ci] = true
				s.Add(runNode(t.Children[ci], extras, sp))
			}
			n.Add(s)
		}
	}
	for i, c := range t.Children {
		if done[i] {
			continue
		}
		s := spawnNode(c.Record.RunID, event.StatusPending)
		if !c.Missing {
			s.Status = event.StatusOK
		}
		n.Add(s.Add(runNode(c, extras, nil)))
	}
	return n
}

func parseTime(s string) *time.Time {
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil
	}
	return &t
}
