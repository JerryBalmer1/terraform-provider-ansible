package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/datadir"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/events"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/stream"
)

// Test doubles for the run types.
//
// fakeEncode/fakeDecode stand in for Lane B's codec with a trivial framing
// of their own (one JSON object per line), so these tests keep passing when
// the real codec lands. Tests that exercise the real codec skip while
// stream.Encode returns stream.ErrNotImplemented.

// withRunDeps swaps runDependencies for the test.
func withRunDeps(t *testing.T, mutate func(d *runDeps)) {
	t.Helper()
	saved := runDependencies
	d := saved
	mutate(&d)
	runDependencies = d
	t.Cleanup(func() { runDependencies = saved })
}

// fakeRecorder captures what the action handed to the codec and the target.
type fakeRecorder struct {
	mu      sync.Mutex
	dd      datadir.DataDir
	project map[string]string
	opts    exec.RunOpts
	target  runTargetConfig
	runs    int
}

func (r *fakeRecorder) encode(_ context.Context, d datadir.DataDir) (io.Reader, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dd = d
	r.project = map[string]string{}
	err := fs.WalkDir(d.Project, ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := fs.ReadFile(d.Project, p)
		r.project[p] = string(b)
		return err
	})
	if err != nil {
		return nil, err
	}
	return strings.NewReader(`{"kwargs": {}}` + "\n" + `{"eof": true}` + "\n"), nil
}

// fakeLine is one line of the fake worker stream.
type fakeLine struct {
	Status   string            `json:"status,omitempty"`
	Explain  string            `json:"job_explanation,omitempty"`
	Event    *events.Event     `json:"event,omitempty"`
	Artifact map[string]string `json:"artifact,omitempty"` // path -> content
	EOF      bool              `json:"eof,omitempty"`
}

func fakeDecode(_ context.Context, r io.Reader, sink events.EventSink, opts ...stream.DecodeOption) (stream.Result, error) {
	var o stream.DecodeOptions
	for _, f := range opts {
		f(&o)
	}
	var res stream.Result
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 1<<24)
	for sc.Scan() {
		var l fakeLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return res, fmt.Errorf("fake decode: %w", err)
		}
		switch {
		case l.Status != "":
			raw, _ := json.Marshal(map[string]string{"status": l.Status, "job_explanation": l.Explain})
			res.Status = l.Status
			if err := sink.Status(events.Status{Status: l.Status, Raw: raw}); err != nil {
				return res, err
			}
		case l.Event != nil:
			if err := sink.Event(*l.Event); err != nil {
				return res, err
			}
			b, _ := json.Marshal(l.Event)
			p := filepath.Join(o.ArtifactsDir, "job_events", fmt.Sprintf("%d-%s.json", l.Event.Counter, l.Event.UUID))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return res, err
			}
			if err := os.WriteFile(p, b, 0o600); err != nil {
				return res, err
			}
		case l.Artifact != nil:
			for name, data := range l.Artifact {
				p := filepath.Join(o.ArtifactsDir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					return res, err
				}
				if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
					return res, err
				}
				if name == "rc" {
					_, _ = fmt.Sscan(data, &res.RC)
				}
			}
		case l.EOF:
			res.ArtifactsDir = o.ArtifactsDir
			return res, nil
		}
	}
	if err := sc.Err(); err != nil {
		return res, err
	}
	return res, errors.New("fake decode: stream ended without eof")
}

// fakeTarget replays a canned worker stream after consuming stdin.
type fakeTarget struct {
	rec    *fakeRecorder
	output []byte
	code   int
	err    error
	// block makes Run wait for its context to end, then return ctx.Err().
	block bool
	// started is closed (when set) once Run has consumed stdin.
	started chan struct{}
	// cancelErr is returned by Cancel.
	cancelErr error

	mu      sync.Mutex
	cancels []string // root run ids passed to Cancel
}

// Cancel records the root run id it was asked to cancel.
func (f *fakeTarget) Cancel(_ context.Context, rootRunID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, rootRunID)
	return f.cancelErr
}

func (f *fakeTarget) cancelled() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.cancels)
}

func (f *fakeTarget) Run(ctx context.Context, stdin io.Reader, stdout io.Writer, opts exec.RunOpts) (int, error) {
	if _, err := io.Copy(io.Discard, stdin); err != nil {
		return -1, err
	}
	if f.rec != nil {
		f.rec.mu.Lock()
		f.rec.opts = opts
		f.rec.runs++
		f.rec.mu.Unlock()
	}
	if f.started != nil {
		close(f.started)
	}
	if f.block {
		<-ctx.Done()
		return -1, ctx.Err()
	}
	if _, err := stdout.Write(f.output); err != nil {
		return -1, err
	}
	if f.err != nil {
		return f.code, f.err
	}
	if f.code != 0 {
		return f.code, &exec.ExitError{Code: f.code}
	}
	return 0, nil
}

// fakeStream builds a fake worker stream.
func fakeStream(lines ...fakeLine) []byte {
	var b bytes.Buffer
	for _, l := range lines {
		j, _ := json.Marshal(l)
		b.Write(j)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

var fakeCounter int

func ev(name string, data map[string]any) fakeLine {
	fakeCounter++
	raw, _ := json.Marshal(data)
	return fakeLine{Event: &events.Event{
		UUID: fmt.Sprintf("u%d", fakeCounter), Counter: fakeCounter, Event: name,
		Created: fmt.Sprintf("2026-11-04T10:00:%02dZ", fakeCounter%60), EventData: raw,
	}}
}

// scenario is a two-host run; failH2 makes h2 fail its last task. The stdout
// of the debug event echoes secret, to prove scrubbing.
func scenario(failH2 bool, secret string) []byte {
	fakeCounter = 0
	lines := []fakeLine{
		{Status: "starting"},
		{Status: "running"},
		ev("playbook_on_start", map[string]any{"playbook": "site.yml"}),
		ev("playbook_on_play_start", map[string]any{"name": "all", "playbook": "site.yml"}),
		ev("playbook_on_task_start", map[string]any{"name": "say hi", "task": "say hi"}),
		ev("runner_on_ok", map[string]any{"host": "h1", "task": "say hi", "res": map[string]any{"changed": false, "msg": "hi " + secret}}),
		ev("runner_on_ok", map[string]any{"host": "h2", "task": "say hi", "res": map[string]any{"changed": true}}),
		ev("playbook_on_task_start", map[string]any{"name": "fail on h2", "task": "fail on h2"}),
		ev("runner_on_skipped", map[string]any{"host": "h1", "task": "fail on h2"}),
	}
	stats := map[string]any{
		"ok": map[string]int{"h1": 1, "h2": 1}, "changed": map[string]int{"h2": 1},
		"failures": map[string]int{}, "dark": map[string]int{}, "skipped": map[string]int{"h1": 1},
		"processed": map[string]int{"h1": 1, "h2": 1},
	}
	status, rc := "successful", "0"
	if failH2 {
		lines = append(lines, ev("runner_on_failed", map[string]any{"host": "h2", "task": "fail on h2", "res": map[string]any{"msg": "boom on h2"}}))
		stats["failures"] = map[string]int{"h2": 1}
		status, rc = "failed", "2"
	} else {
		lines = append(lines, ev("runner_on_skipped", map[string]any{"host": "h2", "task": "fail on h2"}))
	}
	lines = append(lines,
		ev("playbook_on_stats", stats),
		fakeLine{Status: status},
		fakeLine{Artifact: map[string]string{"status": status, "rc": rc, "stdout": "TASK [say hi]\nok: [h1] => hi " + secret + "\n"}},
		fakeLine{EOF: true},
	)
	return fakeStream(lines...)
}

// writeProject creates a content dir with site.yml.
func writeProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "site.yml"), []byte("- hosts: all\n  tasks: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}
