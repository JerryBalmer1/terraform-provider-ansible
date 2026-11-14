package lineage

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
)

// Tree reads the run rootRunID and, recursively, every run listed in its
// Record.Children. Each run's lineage is read with ReadExtra from
// artifactsRoot/<run_id>, which may be the artifacts/<ident> directory itself
// or its parent holding exactly one run (the action's layout).
//
// rootRunID must be readable; its error is returned as is (matching
// fs.ErrNotExist when the run is missing). A child whose artifacts are
// missing is kept as a placeholder with only Record.RunID, Dir (the path
// that was looked up) and Missing set, so a tree is still complete when a
// child run was cancelled before it wrote anything. Any other read error, an
// empty child id, a cycle or a run listed twice fails the whole walk.
func Tree(artifactsRoot, rootRunID string) (RunTree, error) {
	if rootRunID == "" {
		return RunTree{}, errors.New("lineage: tree: empty root run id")
	}
	w := walker{root: artifactsRoot, seen: map[string]bool{}}
	return w.walk(rootRunID, nil)
}

type walker struct {
	root string
	seen map[string]bool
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
	rec, x, err := ReadExtra(lookup)
	if err != nil {
		if len(path) > 1 && errors.Is(err, fs.ErrNotExist) {
			return RunTree{Record: Record{RunID: runID}, Dir: lookup, Missing: true, Children: []RunTree{}}, nil
		}
		return RunTree{}, err
	}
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
