package local

import (
	"bytes"
	"context"
	"runtime"
	"slices"
	"strings"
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
