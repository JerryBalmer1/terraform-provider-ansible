package events

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

// RunInfo places one run in the sdk event model. RunID, ParentRunID and
// RootRunID come from the run's tfansible.* lineage labels; Run carries the
// playbook, target, depth, max_depth and budget.
type RunInfo struct {
	RunID       string
	ParentRunID string
	RootRunID   string
	// ParentID is the node the run hangs under: empty for a root run with no
	// plan above it, else the stage or spawn node id.
	ParentID string
	PlanID   string
	Run      event.RunPayload
}

// Mapper turns one run's ansible-runner job events into sdk event envelopes:
//
//	playbook_on_start               -> run   (running)
//	playbook_on_play_start          -> play  (running; the previous play and task end)
//	playbook_on_*task_start         -> task  (running; the previous task ends)
//	runner_on_ok|failed|skipped|unreachable -> TaskPayload.Hosts of the open task
//	runner_on_ok|failed with res.tfansible_spawn (own or in res.results)
//	                                -> spawn under the spawning task, one per
//	                                   record and child run: ok for an accepted
//	                                   record, failed (payload.message) for a
//	                                   rejected one (record status "failed")
//	playbook_on_stats               -> RunPayload.Stats, ChangedHosts, FailedHosts
//	Finish (terminal runner status) -> run   (terminal, with rc)
//
// A task or play ends with the worst status of its hosts: failed when any
// host failed (unless ignore_errors) or was unreachable, skipped when every
// host skipped, ok otherwise. Item, async and display events are not mapped.
// Mapper is not safe for concurrent use.
type Mapper struct {
	info RunInfo
	// Msg, when set, returns the message recorded for a failed or
	// unreachable host from the result's res (bounded and scrubbed by the
	// caller). When nil no message is recorded.
	Msg func(res json.RawMessage) string
	// Now is used when an event has no parsable created time.
	Now func() time.Time
	// SpawnNodeID names the spawn node that started childRunID from
	// parentRunID. It must match internal/lineage.SpawnNodeID, which the
	// after-the-fact tree (lineage.RunTree.Node) uses; NewMapper sets
	// DefaultSpawnNodeID and the provider sets lineage.SpawnNodeID.
	SpawnNodeID func(parentRunID, childRunID string) string
	// Dropped counts spawn records that did not make a valid spawn envelope
	// (for example an accepted record with a zero budget or a child id equal
	// to the run's own, or an empty playbook).
	Dropped int

	seq       int64
	started   *time.Time
	runOpen   bool
	finished  bool
	play      *openNode
	task      *openNode
	taskHosts []event.HostResult
	// ignoredHosts failed the open task with ignore_errors.
	ignoredHosts map[string]bool
	taskInfo     event.TaskPayload
	playInfo     event.PlayPayload
	playWorst    event.Status
	spawned      map[string]bool
}

type openNode struct {
	id      string
	started time.Time
}

// NewMapper returns a mapper for one run.
func NewMapper(info RunInfo) *Mapper {
	return &Mapper{info: info, Now: time.Now, SpawnNodeID: DefaultSpawnNodeID}
}

// SpawnResultKey is the key a tfansible.harness.spawn task result carries:
// {"tfansible_spawn": {"child_run_id", "playbook", "depth", "max_depth",
// "budget", "status", "message", "request"}}. Same contract as
// internal/lineage.SpawnResultKey and the lineage plugin
// (collections/ansible_collections/tfansible/harness/README.md).
const SpawnResultKey = "tfansible_spawn"

// spawnStatusFailed is a rejected spawn record's status (as
// internal/lineage.SpawnStatusFailed).
const spawnStatusFailed = "failed"

// DefaultSpawnNodeID is "<parent_run_id>/spawn/<child_run_id>", the same
// formula as internal/lineage.SpawnNodeID (this package cannot import it).
func DefaultSpawnNodeID(parentRunID, childRunID string) string {
	return parentRunID + "/spawn/" + childRunID
}

// Event maps one job event. It returns the envelopes it produces, in order.
func (m *Mapper) Event(ev Event) ([]event.Envelope, error) {
	if m.finished {
		return nil, nil
	}
	ts := m.time(ev.Created)
	var out []event.Envelope
	emit := func(e event.Envelope, err error) error {
		if err != nil {
			return err
		}
		out = append(out, e)
		return nil
	}
	if !m.runOpen && ev.Event != Keepalive {
		if err := emit(m.runEnvelope(ts, event.StatusRunning, nil)); err != nil {
			return nil, err
		}
	}

	switch ev.Event {
	case PlaybookOnPlayStart:
		var d PlaybookOnPlayStartData
		if err := unmarshalData(ev, &d); err != nil {
			return nil, err
		}
		if err := m.closePlay(ts, "", emit); err != nil {
			return nil, err
		}
		id := firstNonEmpty(d.PlayUUID, d.UUID)
		if id == "" {
			return out, nil
		}
		m.play = &openNode{id: id, started: ts}
		m.playWorst = event.StatusOK
		m.playInfo = event.PlayPayload{
			Name:     firstNonEmpty(d.Name, d.Play, d.Pattern, d.PlayPattern, "play"),
			Pattern:  firstNonEmpty(d.Pattern, d.PlayPattern, "all"),
			Playbook: d.Playbook,
		}
		if err := emit(m.playEnvelope(ts, event.StatusRunning, nil)); err != nil {
			return nil, err
		}
	case PlaybookOnTaskStart, PlaybookOnHandlerTaskStart, PlaybookOnCleanupTaskStart:
		var d PlaybookOnTaskStartData
		if err := unmarshalData(ev, &d); err != nil {
			return nil, err
		}
		if err := m.closeTask(ts, "", emit); err != nil {
			return nil, err
		}
		id := firstNonEmpty(d.TaskUUID, d.UUID)
		if m.play == nil || id == "" {
			return out, nil
		}
		m.task = &openNode{id: id, started: ts}
		m.taskHosts = nil
		action := firstNonEmpty(d.ResolvedAction, d.TaskAction, "unknown")
		m.taskInfo = event.TaskPayload{
			Name:   firstNonEmpty(d.Name, d.Task, action),
			Action: action,
			Role:   firstNonEmpty(d.Role, d.ResolvedRole),
		}
		if err := emit(m.taskEnvelope(ts, event.StatusRunning, nil)); err != nil {
			return nil, err
		}
	case RunnerOnOK, RunnerOnFailed, RunnerOnSkipped, RunnerOnUnreachable:
		m.hostResult(ev)
		if ev.Event == RunnerOnOK || ev.Event == RunnerOnFailed {
			m.spawns(ev, ts, emit)
		}
	case PlaybookOnStats:
		var d PlaybookOnStatsData
		if err := unmarshalData(ev, &d); err != nil {
			return nil, err
		}
		if err := m.closePlay(ts, "", emit); err != nil {
			return nil, err
		}
		m.setStats(d)
	}
	return out, nil
}

// Finish ends the run with its terminal status and rc. Open tasks and plays
// end with the run's status when it is not ok, else with their own.
func (m *Mapper) Finish(status event.Status, rc *int, at time.Time) ([]event.Envelope, error) {
	if m.finished {
		return nil, nil
	}
	if at.IsZero() {
		at = m.Now().UTC()
	}
	var out []event.Envelope
	emit := func(e event.Envelope, err error) error {
		if err != nil {
			return err
		}
		out = append(out, e)
		return nil
	}
	if !m.runOpen {
		if err := emit(m.runEnvelope(at, event.StatusRunning, nil)); err != nil {
			return nil, err
		}
	}
	force := event.Status("")
	if status != event.StatusOK {
		force = status
	}
	if err := m.closePlay(at, force, emit); err != nil {
		return nil, err
	}
	if !status.Terminal() {
		status = event.StatusFailed
	}
	if err := emit(m.runEnvelope(at, status, rc)); err != nil {
		return nil, err
	}
	m.finished = true
	return out, nil
}

func (m *Mapper) hostResult(ev Event) {
	if m.task == nil {
		return
	}
	var d RunnerOnFailedData // superset of the ok/skipped/unreachable shapes
	if unmarshalData(ev, &d) != nil || d.Host == "" {
		return
	}
	r := event.HostResult{Host: d.Host}
	switch ev.Event {
	case RunnerOnOK:
		r.Status = event.StatusOK
		r.Changed = resChanged(d.Res)
	case RunnerOnSkipped:
		r.Status = event.StatusSkipped
	case RunnerOnFailed:
		r.Status = event.StatusFailed
		r.Changed = resChanged(d.Res)
		if d.IgnoreErrors {
			r.Msg = "ignored"
		}
	case RunnerOnUnreachable:
		r.Status = event.StatusFailed
	}
	if r.Status == event.StatusFailed && m.Msg != nil {
		msg := m.Msg(d.Res)
		switch {
		case ev.Event == RunnerOnUnreachable:
			msg = strings.TrimSpace("unreachable: " + msg)
		case d.IgnoreErrors:
			msg = strings.TrimSpace("ignored: " + msg)
		}
		r.Msg = msg
	}
	// A host can report twice for one task (handlers, retries): keep the last.
	if i := slices.IndexFunc(m.taskHosts, func(h event.HostResult) bool { return h.Host == r.Host }); i >= 0 {
		m.taskHosts[i] = r
	} else {
		m.taskHosts = append(m.taskHosts, r)
	}
	if ev.Event == RunnerOnFailed && d.IgnoreErrors {
		m.ignored(r.Host)
	}
}

// spawns emits one spawn envelope per tfansible_spawn record in a
// runner_on_ok or runner_on_failed result (its own, then each looped item in
// res.results; a looped task may end runner_on_failed with accepted items),
// once per child run. The status comes from the record, not the event: ok
// for an accepted record, failed for a rejected one, whose payload carries
// the rejection message. The spawn hangs under the open task when the result
// belongs to it, else under the run. Records that would not validate are
// counted in Dropped and skipped, so the stream never holds an invalid line.
func (m *Mapper) spawns(ev Event, at time.Time, emit func(event.Envelope, error) error) {
	var d RunnerOnFailedData // superset of the ok shape
	if unmarshalData(ev, &d) != nil {
		return
	}
	parent := m.info.RunID
	if m.task != nil && (d.TaskUUID == "" || d.TaskUUID == m.task.id) {
		parent = m.task.id
	}
	for _, r := range spawnPayloads(d.Res) {
		p := r.payload
		if m.spawned[p.ChildRunID] {
			continue
		}
		status := event.StatusOK
		if r.rejected {
			status = event.StatusFailed
		}
		e := m.base(event.KindSpawn, m.SpawnNodeID(m.info.RunID, p.ChildRunID), parent, at, status)
		e.StartedAt, e.EndedAt = timePtr(at), timePtr(at)
		// Envelope.Validate leaves the schema's minimums to the JSON Schema
		// (schema/event.spawn.schema.json) and checks budget >= 1 for an
		// accepted spawn itself; check the minimums here too.
		schemaOK := p.Playbook != "" && p.Depth >= 1 && p.Budget >= 0 && p.MaxDepth >= 0
		if err := e.SetPayload(p); err != nil || !schemaOK || e.Validate() != nil {
			m.seq-- // the envelope is not written; keep seq dense
			m.Dropped++
			continue
		}
		if m.spawned == nil {
			m.spawned = map[string]bool{}
		}
		m.spawned[p.ChildRunID] = true
		_ = emit(e, nil)
	}
}

// spawnRecord is one tfansible_spawn record as the mapper sees it.
type spawnRecord struct {
	payload  event.SpawnPayload
	rejected bool // status "failed"
}

// spawnPayloads mirrors the lineage plugin's _spawns_from_result and
// internal/lineage's spawnsFromResult: res.tfansible_spawn, then
// res.results[].tfansible_spawn; records without child_run_id are dropped;
// ints may arrive as decimal strings; a missing status is "ok". The message
// is kept as given, so the payload equals internal/lineage's
// SpawnRecord.Payload.
func spawnPayloads(res json.RawMessage) []spawnRecord {
	var top map[string]any
	if len(res) == 0 || json.Unmarshal(res, &top) != nil {
		return nil
	}
	var out []spawnRecord
	add := func(v map[string]any) {
		sp, ok := v[SpawnResultKey].(map[string]any)
		if !ok {
			return
		}
		id, _ := sp["child_run_id"].(string)
		if id == "" {
			return
		}
		pb, _ := sp["playbook"].(string)
		status, _ := sp["status"].(string)
		msg, _ := sp["message"].(string)
		out = append(out, spawnRecord{
			payload: event.SpawnPayload{
				ChildRunID: id, Playbook: pb,
				Depth: spawnInt(sp["depth"]), MaxDepth: spawnInt(sp["max_depth"]), Budget: spawnInt(sp["budget"]),
				Message: msg,
			},
			rejected: status == spawnStatusFailed,
		})
	}
	add(top)
	if items, ok := top["results"].([]any); ok {
		for _, it := range items {
			if v, ok := it.(map[string]any); ok {
				add(v)
			}
		}
	}
	return out
}

func spawnInt(v any) int {
	switch n := v.(type) {
	case float64:
		if n == math.Trunc(n) && math.Abs(n) < math.MaxInt32 {
			return int(n)
		}
	case string:
		if i, err := strconv.Atoi(n); err == nil {
			return i
		}
	}
	return 0
}

// ignored marks a failed-but-ignored host so it does not fail the task.
func (m *Mapper) ignored(host string) {
	if m.ignoredHosts == nil {
		m.ignoredHosts = map[string]bool{}
	}
	m.ignoredHosts[host] = true
}

func (m *Mapper) taskStatus() event.Status {
	if len(m.taskHosts) == 0 {
		return event.StatusOK
	}
	allSkipped := true
	for _, h := range m.taskHosts {
		if h.Status == event.StatusFailed && !m.ignoredHosts[h.Host] {
			return event.StatusFailed
		}
		if h.Status != event.StatusSkipped {
			allSkipped = false
		}
	}
	if allSkipped {
		return event.StatusSkipped
	}
	return event.StatusOK
}

func (m *Mapper) closeTask(at time.Time, force event.Status, emit func(event.Envelope, error) error) error {
	if m.task == nil {
		return nil
	}
	st := m.taskStatus()
	if force != "" {
		st = force
	}
	if st == event.StatusFailed {
		m.playWorst = event.StatusFailed
	}
	m.taskInfo.Hosts = m.taskHosts
	err := emit(m.taskEnvelope(at, st, &at))
	m.task, m.taskHosts, m.ignoredHosts = nil, nil, nil
	return err
}

func (m *Mapper) closePlay(at time.Time, force event.Status, emit func(event.Envelope, error) error) error {
	if err := m.closeTask(at, force, emit); err != nil {
		return err
	}
	if m.play == nil {
		return nil
	}
	st := m.playWorst
	if force != "" {
		st = force
	}
	err := emit(m.playEnvelope(at, st, &at))
	m.play = nil
	return err
}

func (m *Mapper) setStats(d PlaybookOnStatsData) {
	hosts := d.Hosts()
	if len(hosts) == 0 {
		return
	}
	m.info.Run.Stats = map[string]event.HostStats{}
	m.info.Run.ChangedHosts, m.info.Run.FailedHosts = nil, nil
	for h, s := range hosts {
		m.info.Run.Stats[h] = event.HostStats{
			OK: s.OK, Changed: s.Changed, Failed: s.Failures, Skipped: s.Skipped,
			Unreachable: s.Dark, Rescued: s.Rescued, Ignored: s.Ignored,
		}
		if s.Changed > 0 {
			m.info.Run.ChangedHosts = append(m.info.Run.ChangedHosts, h)
		}
		if s.Failures > 0 {
			m.info.Run.FailedHosts = append(m.info.Run.FailedHosts, h)
		}
	}
	slices.Sort(m.info.Run.ChangedHosts)
	slices.Sort(m.info.Run.FailedHosts)
}

func (m *Mapper) base(kind event.Kind, nodeID, parentID string, at time.Time, status event.Status) event.Envelope {
	e := event.Envelope{
		SchemaVersion: event.SchemaVersion,
		ID:            fmt.Sprintf("%s:%d", m.info.RunID, m.seq),
		Seq:           m.seq,
		Kind:          kind,
		NodeID:        nodeID,
		ParentID:      parentID,
		PlanID:        m.info.PlanID,
		RunID:         m.info.RunID,
		ParentRunID:   m.info.ParentRunID,
		RootRunID:     m.info.RootRunID,
		Timestamp:     at,
		Status:        status,
	}
	m.seq++
	return e
}

func (m *Mapper) runEnvelope(at time.Time, status event.Status, rc *int) (event.Envelope, error) {
	if m.started == nil {
		t := at
		m.started = &t
		m.runOpen = true
	}
	e := m.base(event.KindRun, m.info.RunID, m.info.ParentID, at, status)
	e.StartedAt = m.started
	p := m.info.Run
	if status.Terminal() {
		end := at
		if end.Before(*m.started) {
			end = *m.started
		}
		e.EndedAt = &end
		p.RC = rc
	}
	return e, setPayload(&e, p)
}

func (m *Mapper) playEnvelope(at time.Time, status event.Status, ended *time.Time) (event.Envelope, error) {
	e := m.base(event.KindPlay, m.play.id, m.info.RunID, at, status)
	e.StartedAt, e.EndedAt = timePtr(m.play.started), clampEnd(m.play.started, ended)
	return e, setPayload(&e, m.playInfo)
}

func (m *Mapper) taskEnvelope(at time.Time, status event.Status, ended *time.Time) (event.Envelope, error) {
	e := m.base(event.KindTask, m.task.id, m.play.id, at, status)
	e.StartedAt, e.EndedAt = timePtr(m.task.started), clampEnd(m.task.started, ended)
	return e, setPayload(&e, m.taskInfo)
}

func setPayload(e *event.Envelope, p event.Payload) error {
	if err := e.SetPayload(p); err != nil {
		return fmt.Errorf("events: %w", err)
	}
	return nil
}

func clampEnd(start time.Time, end *time.Time) *time.Time {
	if end == nil {
		return nil
	}
	if end.Before(start) {
		return timePtr(start)
	}
	return timePtr(*end)
}

func timePtr(t time.Time) *time.Time { return &t }

// createdLayouts are the forms ansible-runner writes "created" in: Python's
// isoformat(), with or without an offset.
var createdLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999", "2006-01-02T15:04:05"}

func (m *Mapper) time(created string) time.Time {
	for _, l := range createdLayouts {
		if t, err := time.Parse(l, created); err == nil {
			return t.UTC()
		}
	}
	return m.Now().UTC()
}

func unmarshalData(ev Event, v any) error {
	if len(ev.EventData) == 0 || string(ev.EventData) == "null" {
		return nil
	}
	if err := json.Unmarshal(ev.EventData, v); err != nil {
		return fmt.Errorf("events: %s event_data: %w", ev.Event, err)
	}
	return nil
}

func resChanged(res json.RawMessage) bool {
	var r struct {
		Changed bool `json:"changed"`
	}
	_ = json.Unmarshal(res, &r)
	return r.Changed
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
