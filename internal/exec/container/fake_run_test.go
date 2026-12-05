package container

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

// These tests run the container target against fakeDocker, so they need no Docker engine and
// no env gate. The gated tests in container_test.go still prove the same paths against a real
// engine; these keep the logic covered on every `go test ./...`.

func lineageLabels(root string) map[string]string {
	return exec.Lineage{RunID: "run-1", RootRunID: root}.Labels()
}

func TestRunPullsMissingImageThenCreatesStartsWaitsAndRemoves(t *testing.T) {
	f := newFakeDocker(t)
	f.echoStdin = true
	var (
		mu    sync.Mutex
		notes []string
	)
	tgt := &Target{Network: "tfnet", Notify: func(m string) { mu.Lock(); notes = append(notes, m); mu.Unlock() }}

	var out bytes.Buffer
	code, err := tgt.Run(context.Background(), strings.NewReader("ping\n"), &out, exec.RunOpts{
		Image:      "registry.example/ee:1",
		EngineHost: f.host(),
		Env:        map[string]string{"B": "2", "A": "1"},
		Args:       []string{"ansible-runner", "worker", "--x"},
		Labels:     lineageLabels("root-7"),
	})
	if err != nil || code != 0 {
		t.Fatalf("Run = %d, %v", code, err)
	}
	if out.String() != "ping\n" {
		t.Fatalf("stdout = %q, want the stdin echoed back (stdin -> container -> stdout)", out.String())
	}

	// The call order is the contract: inspect (missing), pull, create, attach, wait, start, remove.
	order := []string{
		"GET /images/registry.example/ee:1/json",
		"POST /images/create",
		"POST /containers/create",
		"POST /containers/fake0001/attach",
		"POST /containers/fake0001/wait", // registered before start so a fast exit is not missed
		"POST /containers/fake0001/start",
		"DELETE /containers/fake0001",
	}
	last := -1
	for _, want := range order {
		i := f.index(want)
		if i < 0 {
			t.Fatalf("no call %q in %v", want, f.callPaths())
		}
		if i <= last {
			t.Fatalf("call %q came out of order in %v", want, f.callPaths())
		}
		last = i
	}
	if n := f.count("POST /containers/fake0001/kill"); n != 0 {
		t.Fatalf("a clean exit killed the container %d times", n)
	}

	// The pull names the image, and the notes tell the user about it.
	for _, c := range f.calls {
		if c.Path == "/images/create" && !strings.Contains(c.Query, "fromImage=registry.example%2Fee") {
			t.Fatalf("pull query = %q", c.Query)
		}
	}
	mu.Lock()
	gotNotes := slices.Clone(notes)
	mu.Unlock()
	if len(gotNotes) != 2 || !strings.HasPrefix(gotNotes[0], "pulling image registry.example/ee:1") || gotNotes[1] != "pulled image registry.example/ee:1" {
		t.Fatalf("notes = %q", gotNotes)
	}

	// create: image, argv, sorted env, attach flags, network, labels.
	ctr := f.container("fake0001")
	c := ctr.create
	if c.Image != "registry.example/ee:1" {
		t.Errorf("image = %q", c.Image)
	}
	if !slices.Equal(c.Cmd, []string{"ansible-runner", "worker", "--x"}) {
		t.Errorf("cmd = %v", c.Cmd)
	}
	if !slices.Equal(c.Env, []string{"A=1", "B=2"}) {
		t.Errorf("env = %v, want sorted", c.Env)
	}
	if !c.AttachStdin || !c.OpenStdin || !c.StdinOnce || c.Tty {
		t.Errorf("stdin flags = attach %v open %v once %v tty %v", c.AttachStdin, c.OpenStdin, c.StdinOnce, c.Tty)
	}
	if c.HostConfig.NetworkMode != "tfnet" {
		t.Errorf("network = %q", c.HostConfig.NetworkMode)
	}
	if got := ctr.stdin.String(); got != "ping\n" {
		t.Errorf("container received stdin %q", got)
	}

	// Labels on the worker: the target's marker plus every lineage label.
	if c.Labels[Label] != "true" {
		t.Errorf("worker is missing the %s label: %v", Label, c.Labels)
	}
	for k, v := range lineageLabels("root-7") {
		if c.Labels[k] != v {
			t.Errorf("label %s = %q, want %q", k, c.Labels[k], v)
		}
	}
	if c.Labels[exec.LabelRootRunID] != "root-7" {
		t.Errorf("root run label = %q", c.Labels[exec.LabelRootRunID])
	}

	// Force-remove, with volumes, and nothing left behind.
	if !ctr.removed || !strings.Contains(ctr.rmQuery, "force=1") || !strings.Contains(ctr.rmQuery, "v=1") {
		t.Errorf("removed = %v, query %q: want force and volumes", ctr.removed, ctr.rmQuery)
	}
	if left := f.liveIDs(); len(left) != 0 {
		t.Errorf("containers left behind: %v", left)
	}
}

func TestRunUsesPresentImageAndDefaultArgs(t *testing.T) {
	f := newFakeDocker(t)
	f.images["busybox:1.37"] = true
	var notes []string
	tgt := &Target{Notify: func(m string) { notes = append(notes, m) }}

	code, err := tgt.Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
		Image: "busybox:1.37", EngineHost: f.host(),
	})
	if err != nil || code != 0 {
		t.Fatalf("Run = %d, %v", code, err)
	}
	if n := f.count("POST /images/create"); n != 0 {
		t.Errorf("pulled an image that was present (%d pulls)", n)
	}
	if len(notes) != 0 {
		t.Errorf("notes = %q, want none", notes)
	}
	c := f.container("fake0001").create
	if !slices.Equal(c.Cmd, exec.DefaultWorkerArgs) {
		t.Errorf("cmd = %v, want the default worker args", c.Cmd)
	}
	if c.HostConfig.NetworkMode != "" {
		t.Errorf("network = %q, want the engine default", c.HostConfig.NetworkMode)
	}
	if c.Labels[Label] != "true" || len(c.Labels) != 1 {
		t.Errorf("labels = %v, want only the target marker", c.Labels)
	}
}

func TestRunDoesNotModifyCallerLabels(t *testing.T) {
	f := newFakeDocker(t)
	f.images["i"] = true
	labels := map[string]string{"x": "y"}
	if _, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: "i", EngineHost: f.host(), Labels: labels}); err != nil {
		t.Fatal(err)
	}
	if len(labels) != 1 {
		t.Fatalf("Run wrote into the caller's label map: %v", labels)
	}
}

func TestRunNoImage(t *testing.T) {
	code, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{})
	if err == nil || code != -1 || !strings.Contains(err.Error(), "no image") {
		t.Fatalf("Run = %d, %v", code, err)
	}
}

func TestRunStreamsStdoutAndReportsNonZeroExit(t *testing.T) {
	f := newFakeDocker(t)
	f.images["i"] = true
	f.stdout = `{"status":"x"}` + "\n"
	f.stderr = "Traceback: boom"
	f.exitCode = 3

	var out bytes.Buffer
	code, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &out, exec.RunOpts{Image: "i", EngineHost: f.host()})
	if code != 3 {
		t.Errorf("code = %d, want 3", code)
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.Code != 3 || !strings.Contains(ee.Stderr, "Traceback: boom") {
		t.Fatalf("err = %v, want an ExitError carrying the stderr tail", err)
	}
	if out.String() != f.stdout {
		t.Errorf("stdout = %q", out.String())
	}
	if strings.Contains(out.String(), "Traceback") {
		t.Error("stderr leaked into the stdout stream")
	}
	if left := f.liveIDs(); len(left) != 0 {
		t.Errorf("containers left behind after a failed run: %v", left)
	}
}

func TestRunPullFailure(t *testing.T) {
	f := newFakeDocker(t)
	f.pullStatus = 500
	code, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: "nope:1", EngineHost: f.host()})
	if err == nil || code != -1 || !strings.Contains(err.Error(), "pull image nope:1") {
		t.Fatalf("Run = %d, %v", code, err)
	}
	if n := f.count("POST /containers/create"); n != 0 {
		t.Errorf("created a container after a failed pull")
	}
}

func TestRunCreateFailureLeavesNothing(t *testing.T) {
	f := newFakeDocker(t)
	f.images["i"] = true
	f.createStatus = 500
	code, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: "i", EngineHost: f.host()})
	if err == nil || code != -1 || !strings.Contains(err.Error(), "create container from i") {
		t.Fatalf("Run = %d, %v", code, err)
	}
	if n := f.count("POST /containers/fake0001/start"); n != 0 {
		t.Errorf("started a container that was never created")
	}
}

func TestRunStartFailureRemovesTheContainer(t *testing.T) {
	f := newFakeDocker(t)
	f.images["i"] = true
	f.startStatus = 500
	code, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: "i", EngineHost: f.host()})
	if err == nil || code != -1 || !strings.Contains(err.Error(), "start") {
		t.Fatalf("Run = %d, %v", code, err)
	}
	ctr := f.container("fake0001")
	if !ctr.removed || !strings.Contains(ctr.rmQuery, "force=1") {
		t.Errorf("a container that failed to start was not force-removed (removed=%v query=%q)", ctr.removed, ctr.rmQuery)
	}
}

func TestRunContextCancelKillsAndRemoves(t *testing.T) {
	f := newFakeDocker(t)
	f.images["i"] = true
	f.hold = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := (&Target{}).Run(ctx, strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: "i", EngineHost: f.host()})
		done <- err
	}()
	waitFor(t, "worker start", func() bool { return f.count("POST /containers/fake0001/start") == 1 })
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	ctr := f.container("fake0001")
	if !ctr.didKill {
		t.Error("cancel did not kill the worker")
	}
	if !ctr.removed {
		t.Error("cancel did not remove the worker")
	}
}

func TestRunIdleTimeoutKillsTheWorker(t *testing.T) {
	f := newFakeDocker(t)
	f.images["i"] = true
	f.hold = true
	_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
		Image: "i", EngineHost: f.host(), IdleTimeout: 150 * time.Millisecond,
	})
	var te *exec.TimeoutError
	if !errors.As(err, &te) || te.Kind != exec.TimeoutIdle {
		t.Fatalf("err = %v, want an idle TimeoutError", err)
	}
	ctr := f.container("fake0001")
	if !ctr.didKill || !ctr.removed {
		t.Errorf("killed=%v removed=%v after an idle timeout", ctr.didKill, ctr.removed)
	}
}

func TestRunJobTimeoutKillsTheWorker(t *testing.T) {
	f := newFakeDocker(t)
	f.images["i"] = true
	f.hold = true
	_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
		Image: "i", EngineHost: f.host(), JobTimeout: 150 * time.Millisecond,
	})
	var te *exec.TimeoutError
	if !errors.As(err, &te) || te.Kind != exec.TimeoutJob {
		t.Fatalf("err = %v, want a job TimeoutError", err)
	}
	if ctr := f.container("fake0001"); !ctr.didKill || !ctr.removed {
		t.Errorf("killed=%v removed=%v after a job timeout", ctr.didKill, ctr.removed)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestProbeAgainstFakeEngine(t *testing.T) {
	f := newFakeDocker(t)
	info, err := Probe(context.Background(), f.host())
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != "27.0.1" || info.APIVersion != "1.50" || info.OS != "linux" || info.Arch != "amd64" {
		t.Fatalf("info = %+v", info)
	}
}

// --- Cancel -------------------------------------------------------------------------------

func TestCancelStopsAndRemovesContainersOfTheRootRun(t *testing.T) {
	f := newFakeDocker(t)
	mine1 := f.addContainer(map[string]string{Label: "true", exec.LabelRootRunID: "root-A"})
	mine2 := f.addContainer(map[string]string{Label: "true", exec.LabelRootRunID: "root-A", exec.LabelRunID: "child"})
	other := f.addContainer(map[string]string{Label: "true", exec.LabelRootRunID: "root-B"})
	unmarked := f.addContainer(map[string]string{exec.LabelRootRunID: "root-A"}) // not one of our workers
	unrelated := f.addContainer(map[string]string{"app": "db"})

	if err := (&Target{EngineHost: f.host()}).Cancel(context.Background(), "root-A"); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{mine1, mine2} {
		c := f.container(id)
		if !c.didStop || c.stopT != "10" {
			t.Errorf("%s: stopped=%v t=%q, want a stop with a 10s grace period", id, c.didStop, c.stopT)
		}
		if !c.removed || !strings.Contains(c.rmQuery, "force=1") || !strings.Contains(c.rmQuery, "v=1") {
			t.Errorf("%s: removed=%v query=%q, want force and volumes", id, c.removed, c.rmQuery)
		}
	}
	for name, id := range map[string]string{"other root": other, "unmarked": unmarked, "unrelated": unrelated} {
		c := f.container(id)
		if c.didStop || c.removed {
			t.Errorf("%s container was touched (stopped=%v removed=%v)", name, c.didStop, c.removed)
		}
	}

	// The list call asked for stopped containers too, filtered by both labels.
	var list fakeCall
	for _, c := range f.calls {
		if c.Path == "/containers/json" {
			list = c
		}
	}
	if list.Path == "" {
		t.Fatal("Cancel never listed containers")
	}
	if !strings.Contains(list.Query, "all=1") && !strings.Contains(list.Query, "all=true") {
		t.Errorf("list query %q does not include stopped containers", list.Query)
	}
}

func TestCancelIsIdempotent(t *testing.T) {
	f := newFakeDocker(t)
	id := f.addContainer(map[string]string{Label: "true", exec.LabelRootRunID: "root-A"})
	tgt := &Target{EngineHost: f.host()}
	for i := 1; i <= 3; i++ {
		if err := tgt.Cancel(context.Background(), "root-A"); err != nil {
			t.Fatalf("Cancel #%d: %v", i, err)
		}
	}
	if !f.container(id).removed {
		t.Fatal("the container survived Cancel")
	}
	if n := f.count("DELETE /containers/"); n != 1 {
		t.Errorf("removed %d times, want 1: later Cancels find nothing to remove", n)
	}
}

func TestCancelWithNothingRunningIsNil(t *testing.T) {
	f := newFakeDocker(t)
	if err := (&Target{EngineHost: f.host()}).Cancel(context.Background(), "ghost"); err != nil {
		t.Fatal(err)
	}
	if n := f.count("DELETE"); n != 0 {
		t.Errorf("removed %d containers for an unknown root run", n)
	}
}

func TestCancelEmptyRootMakesNoEngineCall(t *testing.T) {
	f := newFakeDocker(t)
	f.addContainer(map[string]string{Label: "true", exec.LabelRootRunID: ""})
	if err := (&Target{EngineHost: f.host()}).Cancel(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if calls := f.callPaths(); len(calls) != 0 {
		t.Fatalf("calls = %v, want none for an empty root run id", calls)
	}
}

func TestCancelTreatsGoneAndInProgressAsCancelled(t *testing.T) {
	for _, tc := range []struct {
		name         string
		stop, remove int
		wantErr      bool
	}{
		{"stop says not found", 404, 0, false},
		{"remove says not found", 0, 404, false},
		{"remove says conflict (removal in progress)", 0, 409, false},
		{"stop fails", 500, 0, true},
		{"remove fails", 0, 500, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeDocker(t)
			f.stopStatus, f.removeStatus = tc.stop, tc.remove
			f.addContainer(map[string]string{Label: "true", exec.LabelRootRunID: "root-A"})
			err := (&Target{EngineHost: f.host()}).Cancel(context.Background(), "root-A")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr && !strings.Contains(err.Error(), "cancel root-A") {
				t.Errorf("err = %v, want it to name the root run", err)
			}
			// Stop and remove are both attempted whatever the first returned.
			if f.count("POST /containers/fake0001/stop") != 1 || f.count("DELETE /containers/fake0001") != 1 {
				t.Errorf("calls = %v, want one stop and one remove", f.callPaths())
			}
		})
	}
}

func TestCancelReportsListFailure(t *testing.T) {
	f := newFakeDocker(t)
	f.listStatus = 500
	err := (&Target{EngineHost: f.host()}).Cancel(context.Background(), "root-A")
	if err == nil || !strings.Contains(err.Error(), "list containers") {
		t.Fatalf("err = %v, want a list failure", err)
	}
}

func TestCancelUnreachableEngineFails(t *testing.T) {
	f := newFakeDocker(t)
	host := f.host()
	f.srv.Close()
	err := (&Target{EngineHost: host}).Cancel(context.Background(), "root-A")
	if err == nil {
		t.Fatal("Cancel against an unreachable engine returned nil: it must not pretend the run was cancelled")
	}
}

// TestCancelDuringRunStopsTheWorker is the ungated twin of TestDockerCancel: a Run holds a
// labelled worker, a second Target cancels it by root run id, and Run returns with the
// container gone. A Cancel that does nothing leaves Run blocked and fails this test.
func TestCancelDuringRunStopsTheWorker(t *testing.T) {
	f := newFakeDocker(t)
	f.images["i"] = true
	f.hold = true
	done := make(chan error, 1)
	go func() {
		_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
			Image: "i", EngineHost: f.host(), Labels: lineageLabels("root-Z"),
		})
		done <- err
	}()
	waitFor(t, "worker start", func() bool { return f.count("POST /containers/fake0001/start") == 1 })

	if err := (&Target{EngineHost: f.host()}).Cancel(context.Background(), "root-Z"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Logf("Run after Cancel: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after Cancel: Cancel did not stop the worker")
	}
	if !f.container("fake0001").removed {
		t.Error("worker still exists after Cancel")
	}
	if err := (&Target{EngineHost: f.host()}).Cancel(context.Background(), "root-Z"); err != nil {
		t.Fatalf("second Cancel: %v", err)
	}
}

// TestRunWorkerSeesAttachedConnWhenAttachHandlerIsSlow: the worker writes to, and closes, the
// connection the client attached. The client may start the container the moment it has the 101
// reply, so the connection must be known before that reply is sent. Without that, a slow attach
// goroutine leaves the worker with no connection: nothing is echoed and the output never ends.
func TestRunWorkerSeesAttachedConnWhenAttachHandlerIsSlow(t *testing.T) {
	f := newFakeDocker(t)
	f.images["registry.example/ee:1"] = true
	f.echoStdin = true
	f.attachGap = 300 * time.Millisecond
	var out bytes.Buffer
	code, err := (&Target{}).Run(context.Background(), strings.NewReader("ping\n"), &out, exec.RunOpts{
		Image:      "registry.example/ee:1",
		EngineHost: f.host(),
		Labels:     lineageLabels("root-8"),
	})
	if err != nil || code != 0 {
		t.Fatalf("Run = %d, %v", code, err)
	}
	if out.String() != "ping\n" {
		t.Fatalf("stdout = %q, want the stdin echoed back", out.String())
	}
}

func TestPullSendsRegistryAuthOnlyWhenSet(t *testing.T) {
	f := newFakeDocker(t)
	tgt := &Target{RegistryAuth: &RegistryAuth{ServerAddress: "registry.example", Username: "ci", Password: "s3cr3t-pw"}}
	if _, err := tgt.Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: "registry.example/ee:1", EngineHost: f.host()}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := f.pullAuths()
	if len(got) != 1 || !got[0].Present {
		t.Fatalf("pull auth = %+v, want one pull with X-Registry-Auth", got)
	}
	want := registryAuthBody{Username: "ci", Password: "s3cr3t-pw", ServerAddress: "registry.example"}
	if got[0].Decoded != want {
		t.Errorf("decoded auth = %+v, want %+v", got[0].Decoded, want)
	}
	if strings.ContainsAny(got[0].Raw, "+/=") && strings.ContainsAny(got[0].Raw, "+/") {
		t.Errorf("header %q is not base64url", got[0].Raw)
	}
}

func TestPullSendsNoAuthHeaderWhenUnset(t *testing.T) {
	f := newFakeDocker(t)
	if _, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: "registry.example/ee:1", EngineHost: f.host()}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := f.pullAuths()
	if len(got) != 1 || got[0].Present {
		t.Fatalf("pull auth = %+v, want one pull without X-Registry-Auth", got)
	}
}

func TestPresentImageSendsNoAuth(t *testing.T) {
	f := newFakeDocker(t)
	f.images["i"] = true
	tgt := &Target{RegistryAuth: &RegistryAuth{Username: "ci", Password: "s3cr3t-pw"}}
	if _, err := tgt.Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: "i", EngineHost: f.host()}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := f.pullAuths(); len(got) != 0 {
		t.Errorf("pulled a present image: %+v", got)
	}
}

func TestAuthenticatedPullFailureDoesNotLeakPassword(t *testing.T) {
	const pw = "s3cr3t-pw"
	for _, echo := range []bool{false, true} {
		f := newFakeDocker(t)
		f.pullStatus = 401
		f.pullEchoAuth = echo
		var notes []string
		tgt := &Target{
			RegistryAuth: &RegistryAuth{Username: "ci", Password: pw},
			Notify:       func(m string) { notes = append(notes, m) },
		}
		code, err := tgt.Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: "nope:1", EngineHost: f.host()})
		if err == nil || code != -1 || !strings.Contains(err.Error(), "pull image nope:1") {
			t.Fatalf("echo=%v: Run = %d, %v", echo, code, err)
		}
		if strings.Contains(err.Error(), pw) {
			t.Errorf("echo=%v: error contains the password: %v", echo, err)
		}
		if raw := f.pullAuths()[0].Raw; strings.Contains(err.Error(), raw) {
			t.Errorf("echo=%v: error contains the encoded header", echo)
		}
		for _, n := range notes {
			if strings.Contains(n, pw) {
				t.Errorf("echo=%v: note contains the password: %q", echo, n)
			}
		}
	}
}

func TestRegistryAuthRedact(t *testing.T) {
	var nilAuth *RegistryAuth
	if got := nilAuth.redact("x"); got != "x" {
		t.Errorf("nil redact = %q", got)
	}
	if got := (&RegistryAuth{}).redact("x"); got != "x" {
		t.Errorf("empty password redact = %q", got)
	}
	if got := (&RegistryAuth{Password: "pw"}).redact("a pw b pw"); got != "a *** b ***" {
		t.Errorf("redact = %q", got)
	}
}
