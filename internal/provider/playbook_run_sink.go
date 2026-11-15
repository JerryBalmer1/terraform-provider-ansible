package provider

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/lineage"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/events"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

// playbookRunSink turns worker events into short progress lines and keeps a
// bounded record of failures for the final diagnostic. It never stores event
// stdout, res payloads, or the "starting" status (which carries the worker
// env).
type playbookRunSink struct {
	progress func(string)
	scrub    func(string) string

	mu          sync.Mutex
	status      string
	explanation string
	lastTask    string
	failures    []runFailure
	recap       []string
	events      int

	// env, when set, writes the run as sdk event envelopes (JSONL). A write
	// error stops the stream (envErr) but never the run.
	env    *runEnvelopeStream
	envErr error
}

// runEventStreamFile is the sdk event envelope stream (one JSON envelope per
// line) the action writes into artifacts/<run_id>/, next to runner's own
// artifacts. data "ansible_run" exposes its path as event_stream.
const runEventStreamFile = "events.jsonl"

type runEnvelopeStream struct {
	f      *os.File
	w      *bufio.Writer
	mapper *events.Mapper
}

type runFailure struct {
	Host, Task, Msg string
	Unreachable     bool
}

const maxRunFailures = 20

type runEventData struct {
	Host         string          `json:"host"`
	Task         string          `json:"task"`
	Name         string          `json:"name"`
	Play         string          `json:"play"`
	IgnoreErrors bool            `json:"ignore_errors"`
	Res          json.RawMessage `json:"res"`
}

func (s *playbookRunSink) emit(msg string) {
	if s.scrub != nil {
		msg = s.scrub(msg)
	}
	if s.progress != nil {
		s.progress(msg)
	}
}

// startEnvelopes opens dir/events.jsonl and maps every following event onto
// sdk envelopes. lin places the run in its run tree; the run envelope's
// payload carries its depth, max_depth and budget (lin.RunPayload).
func (s *playbookRunSink) startEnvelopes(dir string, lin exec.Lineage, playbook string, target event.TargetKind) error {
	if lin.RunID == "" {
		return errors.New("the run has no lineage run id")
	}
	if lin.RootRunID == "" {
		lin.RootRunID = lin.RunID
	}
	f, err := os.OpenFile(filepath.Join(dir, runEventStreamFile), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	var env event.Envelope
	lin.Stamp(&env)
	info := events.RunInfo{RunID: env.RunID, ParentRunID: env.ParentRunID, RootRunID: env.RootRunID, Run: lin.RunPayload(playbook, target)}
	if lin.ParentRunID != "" {
		info.ParentID = lineage.SpawnNodeID(lin.ParentRunID, lin.RunID)
	}
	m := events.NewMapper(info)
	// One spawn id formula for the live stream and lineage.RunTree.Node.
	m.SpawnNodeID = lineage.SpawnNodeID
	m.Msg = func(res json.RawMessage) string {
		msg := lineage.FailureMsg(res)
		if s.scrub != nil {
			msg = s.scrub(msg)
		}
		return msg
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.env = &runEnvelopeStream{f: f, w: bufio.NewWriter(f), mapper: m}
	return nil
}

// writeEnvelopes appends envs; the caller holds s.mu.
func (s *playbookRunSink) writeEnvelopes(envs []event.Envelope, err error) {
	if s.env == nil || s.envErr != nil {
		return
	}
	if err != nil {
		s.envErr = err
		return
	}
	for _, e := range envs {
		b, err := json.Marshal(e)
		if err != nil {
			s.envErr = err
			return
		}
		if s.scrub != nil {
			// Task and play names are user text; mask secrets the same way as
			// progress lines. The mask never contains JSON metacharacters.
			b = []byte(s.scrub(string(b)))
		}
		if _, err := s.env.w.Write(append(b, '\n')); err != nil {
			s.envErr = err
			return
		}
	}
}

// finishEnvelopes writes the run's terminal envelope and closes the stream.
// status is the runner status (successful, failed, ...); a non-terminal or
// empty status ends the run as failed. It returns the first error the stream
// hit, if any.
func (s *playbookRunSink) finishEnvelopes(status string, rc *int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.env == nil {
		return s.envErr
	}
	s.writeEnvelopes(s.env.mapper.Finish(lineage.RunStatus(status), rc, time.Time{}))
	err := errors.Join(s.envErr, s.env.w.Flush(), s.env.f.Close())
	s.env = nil
	s.envErr = err
	return err
}

func (s *playbookRunSink) Event(ev events.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events++
	if s.env != nil {
		s.writeEnvelopes(s.env.mapper.Event(ev))
	}
	var ed runEventData
	if len(ev.EventData) > 0 {
		_ = json.Unmarshal(ev.EventData, &ed)
	}
	switch ev.Event {
	case "playbook_on_play_start":
		s.emit(fmt.Sprintf("PLAY [%s]", runFirstNonEmpty(ed.Name, ed.Play)))
	case "playbook_on_task_start":
		s.lastTask = runFirstNonEmpty(ed.Name, ed.Task)
		s.emit(fmt.Sprintf("TASK [%s]", s.lastTask))
	case "runner_on_ok":
		state := "ok"
		if runResChanged(ed.Res) {
			state = "changed"
		}
		s.emit(fmt.Sprintf("%s: [%s]", state, ed.Host))
	case "runner_on_skipped":
		s.emit(fmt.Sprintf("skipping: [%s]", ed.Host))
	case "runner_on_failed":
		if ed.IgnoreErrors {
			s.emit(fmt.Sprintf("failed: [%s] (ignored)", ed.Host))
			return nil
		}
		s.emit(fmt.Sprintf("failed: [%s]", ed.Host))
		s.addFailure(ed, false)
	case "runner_on_unreachable":
		s.emit(fmt.Sprintf("unreachable: [%s]", ed.Host))
		s.addFailure(ed, true)
	case "playbook_on_no_hosts_matched":
		s.emit("no hosts matched")
	case "playbook_on_stats":
		s.recap = runRecap(ev.EventData)
		for _, line := range s.recap {
			s.emit(line)
		}
	}
	return nil
}

func (s *playbookRunSink) addFailure(ed runEventData, unreachable bool) {
	if len(s.failures) >= maxRunFailures {
		return
	}
	task := runFirstNonEmpty(ed.Task, s.lastTask)
	s.failures = append(s.failures, runFailure{Host: ed.Host, Task: task, Msg: lineage.FailureMsg(ed.Res), Unreachable: unreachable})
}

func (s *playbookRunSink) Status(st events.Status) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = st.Status
	if st.Status == "error" && len(st.Raw) > 0 {
		var m struct {
			JobExplanation string `json:"job_explanation"`
		}
		_ = json.Unmarshal(st.Raw, &m)
		s.explanation = lineage.Bound(m.JobExplanation)
	}
	return nil
}

func runResChanged(res json.RawMessage) bool {
	var r struct {
		Changed bool `json:"changed"`
	}
	_ = json.Unmarshal(res, &r)
	return r.Changed
}

// runRecap renders PLAY RECAP lines from playbook_on_stats event_data.
func runRecap(raw json.RawMessage) []string {
	var m map[string]map[string]int
	var whole map[string]json.RawMessage
	if json.Unmarshal(raw, &whole) != nil {
		return nil
	}
	m = map[string]map[string]int{}
	for _, k := range []string{"ok", "changed", "dark", "failures", "skipped", "rescued", "ignored", "processed"} {
		var c map[string]int
		if json.Unmarshal(whole[k], &c) == nil {
			m[k] = c
		}
	}
	hosts := map[string]bool{}
	for _, c := range m {
		for h := range c {
			hosts[h] = true
		}
	}
	names := make([]string, 0, len(hosts))
	for h := range hosts {
		names = append(names, h)
	}
	slices.Sort(names)
	out := []string{}
	if len(names) > 0 {
		out = append(out, "PLAY RECAP")
	}
	for _, h := range names {
		out = append(out, fmt.Sprintf("%s: ok=%d changed=%d unreachable=%d failed=%d skipped=%d rescued=%d ignored=%d",
			h, m["ok"][h], m["changed"][h], m["dark"][h], m["failures"][h], m["skipped"][h], m["rescued"][h], m["ignored"][h]))
	}
	return out
}

// failureDetail renders the bounded failure summary for a diagnostic.
func (s *playbookRunSink) failureDetail() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var failed, unreachable []string
	for _, f := range s.failures {
		if f.Unreachable {
			unreachable = runAppendUnique(unreachable, f.Host)
		} else {
			failed = runAppendUnique(failed, f.Host)
		}
	}
	var b strings.Builder
	if len(failed) > 0 {
		fmt.Fprintf(&b, "Failed hosts: %s\n", strings.Join(failed, ", "))
	}
	if len(unreachable) > 0 {
		fmt.Fprintf(&b, "Unreachable hosts: %s\n", strings.Join(unreachable, ", "))
	}
	// Last failing task per host, in the order they failed.
	last := map[string]runFailure{}
	var order []string
	for _, f := range s.failures {
		if _, ok := last[f.Host]; !ok {
			order = append(order, f.Host)
		}
		last[f.Host] = f
	}
	const maxLines = 10
	for i, h := range order {
		if i == maxLines {
			fmt.Fprintf(&b, "... and %d more\n", len(order)-maxLines)
			break
		}
		f := last[h]
		kind := "failed"
		if f.Unreachable {
			kind = "unreachable"
		}
		if f.Msg != "" {
			fmt.Fprintf(&b, "%s: [%s] TASK [%s]: %s\n", kind, h, f.Task, f.Msg)
		} else {
			fmt.Fprintf(&b, "%s: [%s] TASK [%s]\n", kind, h, f.Task)
		}
	}
	out := b.String()
	if s.scrub != nil {
		out = s.scrub(out)
	}
	return out
}

func runAppendUnique(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}

func runFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
