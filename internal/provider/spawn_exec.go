package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/lineage"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

// The spawn executor starts the child runs that tfansible.harness.spawn
// requested. The contract is in
// collections/ansible_collections/tfansible/harness/README.md
// ("tfansible.harness.spawn" through "Consumers"): children start after the
// spawning run finishes, breadth-first and one at a time, on the root's
// target; the executor re-checks child id uniqueness, depth and the tree's
// running budget, and a request it cannot start is rejected after the fact in
// both the spawning run's lineage.json and its events.jsonl.

// spawnRunFunc runs one child plan to completion: it creates p.dir, writes the
// run's artifacts and events.jsonl there, and returns the runner status
// ("successful", "failed", ...). Errors are reported through the status.
type spawnRunFunc func(ctx context.Context, p *runPlan) string

type spawnExecutor struct {
	run      spawnRunFunc
	progress func(string)     // may be nil
	now      func() time.Time // nil = time.Now
}

type spawnOutcome struct {
	RunID, ParentRunID string
	Depth              int
	Dir                string
	Status             string // runner status of a started child; "" when rejected
	Rejected           bool
	Message            string // rejection reason
}

// spawnQueued is a finished run whose spawn records are still to be handled.
type spawnQueued struct {
	plan   *runPlan
	status string
}

func (x *spawnExecutor) clock() time.Time {
	if x.now != nil {
		return x.now()
	}
	return time.Now()
}

func (x *spawnExecutor) say(msg string) {
	if x.progress != nil {
		x.progress(msg)
	}
}

// execute starts every accepted spawn request in the tree under root, whose
// run already finished with rootStatus. It returns one outcome per spawn
// record it handled, in start order, plus non-fatal warnings. The error is
// ctx.Err() when ctx ended before every request was handled.
func (x *spawnExecutor) execute(ctx context.Context, root *runPlan, rootStatus string) ([]spawnOutcome, []string, error) {
	var (
		outcomes []spawnOutcome
		warnings []string
	)
	rootID := root.lineage.RootRunID
	if rootID == "" {
		rootID = root.runID
	}
	used := map[string]bool{root.runID: true}
	remaining := root.lineage.Budget
	queue := []spawnQueued{{plan: root, status: rootStatus}}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if err := ctx.Err(); err != nil {
			return outcomes, warnings, err
		}
		_, xt, err := lineage.ReadExtra(cur.plan.dir)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				warnings = append(warnings, fmt.Sprintf("Run %s: cannot read its lineage, so its spawn requests are not started: %v.", cur.plan.runID, err))
			}
			continue
		}
		for i, sp := range xt.Spawns {
			if sp.Rejected() || (sp.Status != "" && sp.Status != lineage.SpawnStatusOK) {
				continue
			}
			if err := ctx.Err(); err != nil {
				return outcomes, warnings, err
			}
			depth := cur.plan.lineage.Depth + 1
			reason := x.check(cur, sp, rootID, depth, used, remaining)
			if reason != "" {
				warnings = append(warnings, x.reject(cur.plan, xt.Dir, i, sp.ChildRunID, reason)...)
				x.say(fmt.Sprintf("run %s: spawn %s %s", cur.plan.runID, sp.ChildRunID, reason))
				outcomes = append(outcomes, spawnOutcome{
					RunID: sp.ChildRunID, ParentRunID: cur.plan.runID, Depth: depth,
					Rejected: true, Message: reason,
				})
				continue
			}

			remaining--
			used[sp.ChildRunID] = true
			lin := exec.Lineage{
				RunID:       sp.ChildRunID,
				ParentRunID: cur.plan.runID,
				RootRunID:   rootID,
				Depth:       depth,
				MaxDepth:    root.lineage.MaxDepth,
				Budget:      remaining,
			}
			child := childRunPlan(cur.plan, root.dir, *sp.Request, lin)
			x.say(fmt.Sprintf("run %s: starting spawned run %s (%s, depth %d, budget left %d)", cur.plan.runID, lin.RunID, child.dd.Playbook, depth, remaining))
			status := x.run(ctx, child)
			x.say(fmt.Sprintf("spawned run %s ended %s", lin.RunID, status))
			outcomes = append(outcomes, spawnOutcome{
				RunID: lin.RunID, ParentRunID: cur.plan.runID, Depth: depth,
				Dir: child.dir, Status: status,
			})
			queue = append(queue, spawnQueued{plan: child, status: status})
		}
	}
	return outcomes, warnings, nil
}

// check returns the "rejected: <reason>" message for a spawn record that must
// not start, or "".
func (x *spawnExecutor) check(cur spawnQueued, sp lineage.SpawnRecord, rootID string, depth int, used map[string]bool, remaining int) string {
	id := sp.ChildRunID
	maxDepth := cur.plan.lineage.MaxDepth
	switch {
	case sp.Request == nil:
		return fmt.Sprintf("%saccepted spawn record for child run %s has no request", lineage.SpawnRejectedPrefix, id)
	case sp.Request.ChildRunID != id:
		return fmt.Sprintf("%sspawn request names child run %q, its record %q", lineage.SpawnRejectedPrefix, sp.Request.ChildRunID, id)
	case !runIDPattern.MatchString(id):
		return fmt.Sprintf("%schild_run_id %q is not a valid run id", lineage.SpawnRejectedPrefix, id)
	case !fs.ValidPath(sp.Request.Playbook) || sp.Request.Playbook == ".":
		return fmt.Sprintf("%splaybook %q is not a path inside the content directory", lineage.SpawnRejectedPrefix, sp.Request.Playbook)
	case cur.status != "successful":
		status := cur.status
		if status == "" {
			status = "without a status"
		}
		return fmt.Sprintf("%sparent run %s ended %s", lineage.SpawnRejectedPrefix, cur.plan.runID, status)
	case used[id]:
		return fmt.Sprintf("%schild_run_id '%s' is already used in run tree %s", lineage.SpawnRejectedPrefix, id, rootID)
	case maxDepth > 0 && depth > maxDepth:
		return fmt.Sprintf("%schild depth %d exceeds max_depth %d of root run %s", lineage.SpawnRejectedPrefix, depth, maxDepth, rootID)
	case remaining < 1:
		return fmt.Sprintf("%sbudget exhausted (root run %s has no budget left)", lineage.SpawnRejectedPrefix, rootID)
	}
	return ""
}

// childRunPlan derives a child's plan from the spawning run's plan. The child
// keeps the parent's content, inventory, secrets, target, timeouts and
// kwargs; req.Playbook replaces the playbook, a non-empty req.Limit replaces
// the limit, req.ExtraVars is merged over the parent's extra vars, and lin's
// tfansible_* variables are set last. Every map it changes is copied, so
// parent is never mutated; the project FS and the secrets are shared.
func childRunPlan(parent *runPlan, rootDir string, req lineage.SpawnRequest, lin exec.Lineage) *runPlan {
	c := *parent
	c.runID = lin.RunID
	c.dir = filepath.Join(rootDir, lin.RunID)
	c.lineage = lin

	c.dd.Ident = lin.RunID
	c.dd.Playbook = req.Playbook

	extra := make(map[string]any, len(parent.dd.ExtraVars)+len(req.ExtraVars)+6)
	maps.Copy(extra, parent.dd.ExtraVars)
	maps.Copy(extra, req.ExtraVars)
	maps.Copy(extra, lin.ExtraVars())
	c.dd.ExtraVars = extra

	kwargs := maps.Clone(parent.dd.Kwargs)
	if kwargs == nil {
		kwargs = map[string]any{}
	}
	if req.Limit != "" {
		kwargs["limit"] = req.Limit
	}
	c.dd.Kwargs = kwargs

	envVars := maps.Clone(parent.dd.EnvVars)
	if envVars == nil {
		envVars = map[string]any{}
	}
	envVars[exec.RunIDEnv] = lin.RunID
	c.dd.EnvVars = envVars

	env := maps.Clone(parent.opts.Env)
	if env == nil {
		env = map[string]string{}
	}
	env[exec.RunIDEnv] = lin.RunID
	c.opts.Env = env
	c.opts.Labels = lin.Labels()
	return &c
}

// reject amends the spawning run's artifacts for a spawn rejected after the
// fact: its lineage.json record and an appended failed spawn envelope in its
// events.jsonl. lineageDir is where lineage.json was read from and index is
// the record's position in its "spawns". Failures are returned as warnings.
func (x *spawnExecutor) reject(parent *runPlan, lineageDir string, index int, childID, reason string) []string {
	var warnings []string
	if lineageDir == "" {
		lineageDir = parent.dir
	}
	if err := spawnAmendLineage(filepath.Join(lineageDir, lineage.FileName), index, childID, reason); err != nil {
		warnings = append(warnings, fmt.Sprintf("Run %s: could not record the rejected spawn %s in %s: %v.", parent.runID, childID, lineage.FileName, err))
	}
	if err := spawnAppendRejection(filepath.Join(parent.dir, runEventStreamFile), parent.runID, childID, reason, x.clock()); err != nil {
		warnings = append(warnings, fmt.Sprintf("Run %s: could not record the rejected spawn %s in %s: %v.", parent.runID, childID, runEventStreamFile, err))
	}
	return warnings
}

// spawnAmendLineage sets the accepted spawn record for childID (the one at
// index in "spawns", or else the last accepted one with that id) to failed
// with message reason, drops its request and removes the last childID from
// "children". The file is decoded generically so every other field survives,
// and it is replaced atomically.
func spawnAmendLineage(path string, index int, childID, reason string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	spawns, _ := doc["spawns"].([]any)
	accepted := func(i int) map[string]any {
		m, ok := spawns[i].(map[string]any)
		if !ok || m["child_run_id"] != childID {
			return nil
		}
		if st, _ := m["status"].(string); st != "" && st != lineage.SpawnStatusOK {
			return nil
		}
		return m
	}
	var rec map[string]any
	if index >= 0 && index < len(spawns) {
		rec = accepted(index)
	}
	for i := len(spawns) - 1; rec == nil && i >= 0; i-- {
		rec = accepted(i)
	}
	if rec == nil {
		return fmt.Errorf("no accepted spawn record for child run %s", childID)
	}
	rec["status"] = lineage.SpawnStatusFailed
	rec["message"] = reason
	delete(rec, "request")
	if children, ok := doc["children"].([]any); ok {
		for i := len(children) - 1; i >= 0; i-- {
			if children[i] == childID {
				doc["children"] = append(children[:i:i], children[i+1:]...)
				break
			}
		}
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return spawnWriteAtomic(path, append(out, '\n'))
}

func spawnWriteAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	cerr := f.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// spawnAppendRejection appends a failed copy of the spawn envelope for
// (parentID, childID) to the events.jsonl at path: status failed,
// payload.message = reason, a new id, seq = the file's max seq + 1 and
// timestamp/ended_at = now. A missing file or envelope is an error (the
// caller reports it as a warning); nothing is written then.
func spawnAppendRejection(path, parentID, childID, reason string, now time.Time) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	nodeID := lineage.SpawnNodeID(parentID, childID)
	var (
		spawn  *event.Envelope
		maxSeq int64 = -1
		ids          = map[string]bool{}
	)
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e event.Envelope
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		ids[e.ID] = true
		maxSeq = max(maxSeq, e.Seq)
		if e.Kind == event.KindSpawn && e.NodeID == nodeID {
			spawn = &e
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if spawn == nil {
		return fmt.Errorf("no spawn envelope with node_id %q", nodeID)
	}

	var payload map[string]any
	if err := json.Unmarshal(spawn.Payload, &payload); err != nil || payload == nil {
		return fmt.Errorf("spawn envelope %q has no payload object", spawn.ID)
	}
	payload["message"] = reason
	pb, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	e := *spawn
	e.Seq = maxSeq + 1
	e.ID = fmt.Sprintf("%s:%d", parentID, e.Seq)
	for n := 1; ids[e.ID]; n++ {
		e.ID = fmt.Sprintf("%s:%d:rejected-%d", parentID, e.Seq, n)
	}
	now = now.UTC()
	e.Timestamp = now
	e.EndedAt = &now
	if e.StartedAt != nil && e.StartedAt.After(now) {
		e.StartedAt = &now
	}
	e.Status = event.StatusFailed
	e.Payload = pb
	if err := e.Validate(); err != nil {
		return fmt.Errorf("the failed spawn envelope does not validate: %w", err)
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if len(raw) > 0 && !bytes.HasSuffix(raw, []byte("\n")) {
		b = append([]byte{'\n'}, b...)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(b, '\n'))
	return errors.Join(werr, f.Close())
}
