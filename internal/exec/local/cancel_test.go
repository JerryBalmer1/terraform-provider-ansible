package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

func TestRegistry(t *testing.T) {
	register("", 1) // no root: never tracked
	register("r1", 10)
	register("r1", 11)
	register("r2", 20)
	defer unregister("r2", 20)

	if got := snapshot(""); len(got) != 0 {
		t.Fatalf("empty root tracked: %v", got)
	}
	got := snapshot("r1")
	slices.Sort(got)
	if !slices.Equal(got, []int{10, 11}) {
		t.Fatalf("r1 = %v", got)
	}
	unregister("r1", 10)
	unregister("r1", 10) // twice is fine
	unregister("r1", 11)
	if got := snapshot("r1"); len(got) != 0 {
		t.Fatalf("r1 after unregister = %v", got)
	}
	running.Lock()
	_, kept := running.m["r1"]
	running.Unlock()
	if kept {
		t.Fatal("empty root entry not deleted")
	}
}

func TestCancelNothingMatches(t *testing.T) {
	for _, root := range []string{"", "no-such-run"} {
		if err := (&Target{}).Cancel(context.Background(), root); err != nil {
			t.Fatalf("Cancel(%q) = %v", root, err)
		}
	}
}

func TestPosixCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX only")
	}
	const root = "local-cancel-test"
	done := make(chan error, 1)
	go func() {
		// The child sleep is in the worker's process group, so it dies too
		// and the output pipe closes.
		_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
			Args:   []string{"sh", "-c", "sleep 60; echo late"},
			Labels: exec.Lineage{RunID: root, RootRunID: root}.Labels(),
		})
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for len(snapshot(root)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("worker never registered")
		}
		time.Sleep(20 * time.Millisecond)
	}
	start := time.Now()
	if err := (&Target{}).Cancel(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Logf("Run after Cancel: %v", err)
	case <-time.After(killGrace + 5*time.Second):
		t.Fatal("Run did not return after Cancel")
	}
	if d := time.Since(start); d >= killGrace {
		t.Errorf("SIGTERM did not stop the worker; took %v", d)
	}
	if got := snapshot(root); len(got) != 0 {
		t.Fatalf("still registered after Run returned: %v", got)
	}
	if err := (&Target{}).Cancel(context.Background(), root); err != nil {
		t.Fatalf("second Cancel: %v", err)
	}
}

// sigLog records the fake signals Cancel sends, in order.
type sigLog struct {
	sync.Mutex
	events []string
}

func (l *sigLog) add(e string) {
	l.Lock()
	defer l.Unlock()
	l.events = append(l.events, e)
}

func (l *sigLog) get() []string {
	l.Lock()
	defer l.Unlock()
	return slices.Clone(l.events)
}

// fakeSignals replaces the process-group signals for one test. onTerm runs
// inside the fake SIGTERM and decides what the "worker" does and what error
// comes back; the fake SIGKILL always returns killErr.
func fakeSignals(t *testing.T, onTerm func(pgid int) error, killErr error) *sigLog {
	t.Helper()
	log := &sigLog{}
	oldTerm, oldKill := signalTerm, signalKill
	t.Cleanup(func() { signalTerm, signalKill = oldTerm, oldKill })
	signalTerm = func(pgid int) error {
		log.add(fmt.Sprintf("TERM %d", pgid))
		return onTerm(pgid)
	}
	signalKill = func(pgid int) error {
		log.add(fmt.Sprintf("KILL %d", pgid))
		return killErr
	}
	return log
}

func registerForTest(t *testing.T, root string, pgids ...int) {
	t.Helper()
	for _, p := range pgids {
		register(root, p)
		t.Cleanup(func() { unregister(root, p) })
	}
}

func TestUnregisterKeepsOtherWorkersOfTheRun(t *testing.T) {
	registerForTest(t, "keep-others", 30, 31)
	unregister("keep-others", 30)
	if got := snapshot("keep-others"); !slices.Equal(got, []int{31}) {
		t.Fatalf("after unregistering one of two workers: %v, want [31]", got)
	}
}

// A worker that exits on SIGTERM must never be sent SIGKILL, and Cancel must
// return as soon as it is gone rather than sitting out the grace period.
func TestCancelTermStopsEveryWorkerWithoutKill(t *testing.T) {
	const root = "cancel-term-only"
	registerForTest(t, root, 40, 41)
	log := fakeSignals(t, func(pgid int) error {
		unregister(root, pgid) // the worker exits on SIGTERM
		return nil
	}, nil)

	start := time.Now()
	if err := (&Target{}).Cancel(context.Background(), root); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if d := time.Since(start); d > killGrace/2 {
		t.Errorf("Cancel took %v after every worker exited", d)
	}
	got := log.get()
	slices.Sort(got)
	if !slices.Equal(got, []string{"TERM 40", "TERM 41"}) {
		t.Fatalf("signals = %v, want SIGTERM to both groups and no SIGKILL", got)
	}
}

// Cancel gives a worker time to exit on SIGTERM before it escalates.
func TestCancelWaitsForSlowWorkerBeforeKill(t *testing.T) {
	const root = "cancel-slow-exit"
	registerForTest(t, root, 50)
	log := fakeSignals(t, func(pgid int) error {
		time.AfterFunc(300*time.Millisecond, func() { unregister(root, pgid) })
		return nil
	}, nil)

	if err := (&Target{}).Cancel(context.Background(), root); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if got := log.get(); !slices.Equal(got, []string{"TERM 50"}) {
		t.Fatalf("signals = %v, want only SIGTERM for a worker that exits within the grace period", got)
	}
}

// When ctx ends before the workers exit, SIGKILL goes to the survivors only,
// after SIGTERM.
func TestCancelKillsOnlyWorkersThatSurviveTerm(t *testing.T) {
	const root = "cancel-survivor"
	registerForTest(t, root, 60, 61)
	log := fakeSignals(t, func(pgid int) error {
		if pgid == 60 {
			unregister(root, pgid)
		}
		return nil
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := (&Target{}).Cancel(ctx, root); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	got := log.get()
	if len(got) != 3 || got[2] != "KILL 61" {
		t.Fatalf("signals = %v, want both SIGTERMs then SIGKILL 61 only", got)
	}
	terms := got[:2]
	slices.Sort(terms)
	if !slices.Equal(terms, []string{"TERM 60", "TERM 61"}) {
		t.Fatalf("signals = %v", got)
	}
}

func TestCancelReportsSignalFailures(t *testing.T) {
	const root = "cancel-signal-errors"
	registerForTest(t, root, 70)
	termErr := errors.New("term refused")
	killErr := errors.New("kill refused")
	fakeSignals(t, func(int) error { return termErr }, killErr)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := (&Target{}).Cancel(ctx, root)
	if !errors.Is(err, termErr) || !errors.Is(err, killErr) {
		t.Fatalf("Cancel = %v, want both the SIGTERM and SIGKILL failures", err)
	}
	if !strings.Contains(err.Error(), root) {
		t.Errorf("error %q does not name the run %q", err, root)
	}
}
