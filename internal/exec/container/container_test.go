package container

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

// The integration tests need a Docker Engine. Run them with
// ANSIBLE_EXEC_DOCKER_TEST=1 (and optionally ANSIBLE_EXEC_DOCKER_TEST_IMAGE,
// default busybox:1.37). They prove stdin->stdout piping, the exit code,
// both timeouts, ctx cancellation, and that the container is always removed.

func testImage() string {
	if img := os.Getenv("ANSIBLE_EXEC_DOCKER_TEST_IMAGE"); img != "" {
		return img
	}
	return "busybox:1.37"
}

func needDocker(t *testing.T) {
	t.Helper()
	if os.Getenv("ANSIBLE_EXEC_DOCKER_TEST") != "1" {
		t.Skip("set ANSIBLE_EXEC_DOCKER_TEST=1 to run Docker integration tests")
	}
}

// testRunID returns a root run id no other test, run or leftover container shares, so a leak
// check scoped to it can neither fail on someone else's container nor miss its own.
func testRunID(t *testing.T) string {
	t.Helper()
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return "exec-test-" + hex.EncodeToString(b[:])
}

// runLabels are the lineage labels a test passes in RunOpts.Labels so its worker carries root.
func runLabels(root string) map[string]string {
	return exec.Lineage{RunID: root, RootRunID: root}.Labels()
}

// workerContainers lists the worker containers (running or not) of the run with root run id root.
func workerContainers(t *testing.T, root string) []string {
	t.Helper()
	cli, err := NewClient("")
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	res, err := cli.ContainerList(context.Background(), client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", Label, exec.LabelRootRunID+"="+root),
	})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range res.Items {
		ids = append(ids, c.ID)
	}
	return ids
}

func assertNoLeftovers(t *testing.T, root string) {
	t.Helper()
	// Removal runs in a deferred call before Run returns; allow the engine a
	// moment to settle anyway.
	deadline := time.Now().Add(10 * time.Second)
	for {
		ids := workerContainers(t, root)
		if len(ids) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker containers left behind for %s: %v", root, ids)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestDockerPipesStdinToStdout(t *testing.T) {
	needDocker(t)
	in := strings.Repeat("hello worker\n", 20000) // ~260 KB, several frames
	var out bytes.Buffer
	var notes []string
	root := testRunID(t)
	tgt := &Target{Notify: func(m string) { notes = append(notes, m) }}
	code, err := tgt.Run(context.Background(), strings.NewReader(in), &out, exec.RunOpts{
		Image:  testImage(),
		Args:   []string{"cat"},
		Labels: runLabels(root),
	})
	if err != nil {
		t.Fatalf("Run: code=%d err=%v", code, err)
	}
	if code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if out.String() != in {
		t.Fatalf("stdout mismatch: got %d bytes, want %d", out.Len(), len(in))
	}
	t.Logf("notes: %v", notes)
	assertNoLeftovers(t, root)
}

func TestDockerEnvAndExitCode(t *testing.T) {
	needDocker(t)
	var out bytes.Buffer
	root := testRunID(t)
	code, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &out, exec.RunOpts{
		Image:  testImage(),
		Args:   []string{"sh", "-c", `echo "run=$ANSIBLE_TF_RUN_ID"; echo oops >&2; exit 3`},
		Env:    map[string]string{exec.RunIDEnv: "r1"},
		Labels: runLabels(root),
	})
	if code != 3 {
		t.Fatalf("exit code %d, want 3 (err %v)", code, err)
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) || !strings.Contains(ee.Stderr, "oops") {
		t.Fatalf("want ExitError with stderr, got %v", err)
	}
	if strings.TrimSpace(out.String()) != "run=r1" {
		t.Fatalf("stdout %q", out.String())
	}
	assertNoLeftovers(t, root)
}

func TestDockerIdleTimeout(t *testing.T) {
	needDocker(t)
	start := time.Now()
	root := testRunID(t)
	_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
		Image:       testImage(),
		Args:        []string{"sh", "-c", "echo start; sleep 60"},
		IdleTimeout: 2 * time.Second,
		Labels:      runLabels(root),
	})
	var te *exec.TimeoutError
	if !errors.As(err, &te) || te.Kind != exec.TimeoutIdle {
		t.Fatalf("want idle TimeoutError, got %v", err)
	}
	if !errors.Is(err, exec.ErrTimeout) {
		t.Fatal("errors.Is(err, ErrTimeout) is false")
	}
	if d := time.Since(start); d > 40*time.Second {
		t.Fatalf("idle timeout took %s", d)
	}
	assertNoLeftovers(t, root)
}

func TestDockerJobTimeout(t *testing.T) {
	needDocker(t)
	root := testRunID(t)
	_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
		Image:      testImage(),
		Args:       []string{"sh", "-c", "while true; do echo tick; sleep 0.2; done"},
		JobTimeout: 2 * time.Second,
		Labels:     runLabels(root),
	})
	var te *exec.TimeoutError
	if !errors.As(err, &te) || te.Kind != exec.TimeoutJob {
		t.Fatalf("want job TimeoutError, got %v", err)
	}
	assertNoLeftovers(t, root)
}

func TestDockerContextCancel(t *testing.T) {
	needDocker(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	root := testRunID(t)
	_, err := (&Target{}).Run(ctx, strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
		Image:  testImage(),
		Args:   []string{"sleep", "60"},
		Labels: runLabels(root),
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want context deadline error, got %v", err)
	}
	assertNoLeftovers(t, root)
}

func TestDockerProbe(t *testing.T) {
	needDocker(t)
	info, err := Probe(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if info.Version == "" || info.OS == "" {
		t.Fatalf("probe: %+v", info)
	}
	t.Logf("engine %+v", info)
}

func TestProbeBadHost(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Probe(ctx, "tcp://127.0.0.1:1"); err == nil {
		t.Fatal("probe of a closed port succeeded")
	}
}
