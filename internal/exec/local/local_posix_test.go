//go:build !windows

package local

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

func TestPosixStartFailure(t *testing.T) {
	code, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
		Args: []string{"/no/such/ansible-runner"},
	})
	var ee *exec.ExitError
	if code != -1 || err == nil || errors.As(err, &ee) {
		t.Fatalf("code=%d err=%v, want -1 and a start error that is not an ExitError", code, err)
	}
}

func TestPosixUsesConfiguredRunner(t *testing.T) {
	var out bytes.Buffer
	code, err := (&Target{RunnerPath: "echo"}).Run(context.Background(), strings.NewReader(""), &out, exec.RunOpts{})
	if err != nil || code != 0 || !strings.HasPrefix(out.String(), "worker --private-data-dir ") {
		t.Fatalf("code=%d err=%v out=%q, want `echo worker --private-data-dir <dir>`", code, err, out.String())
	}
}

func TestPosixJobTimeout(t *testing.T) {
	start := time.Now()
	_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
		Args:       []string{"sh", "-c", "sleep 30"},
		JobTimeout: 300 * time.Millisecond,
	})
	if !errors.Is(err, exec.ErrTimeout) {
		t.Fatalf("got %v, want ErrTimeout", err)
	}
	if d := time.Since(start); d > killGrace/2 {
		t.Errorf("SIGTERM did not stop the worker; took %v", d)
	}
}

func TestPosixContextCancelStopsWorker(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	code, err := (&Target{}).Run(ctx, strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
		Args: []string{"sh", "-c", "sleep 30"},
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the context error", err)
	}
	if code == 0 {
		t.Errorf("code = 0 for a terminated worker")
	}
	if d := time.Since(start); d > killGrace/2 {
		t.Errorf("SIGTERM did not stop the worker; took %v", d)
	}
}

// A worker that ignores SIGTERM (and passes that to its children) only dies
// when Cancel escalates to SIGKILL on the whole process group.
func TestPosixCancelEscalatesToKill(t *testing.T) {
	const root = "local-kill-test"
	done := make(chan error, 1)
	go func() {
		_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
			Args:   []string{"sh", "-c", `trap "" TERM; sleep 60`},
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
	time.Sleep(200 * time.Millisecond) // let sh install the trap
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := (&Target{}).Cancel(ctx, root); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker survived SIGKILL")
	}
}
