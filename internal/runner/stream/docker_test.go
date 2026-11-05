package stream

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/events"
)

// TestDockerWorkerRoundTrip feeds Encode's output (Go deflate, not the
// replayed golden payloads) to a real `ansible-runner worker` in a
// container and decodes its output. Opt-in:
//
//	docker build -t tpa-runner-capture -f internal/runner/testdata/capture/Containerfile internal/runner/testdata/capture
//	ANSIBLE_RUNNER_DOCKER_TEST=1 go test ./internal/runner/stream -run Docker -v
//
// ANSIBLE_RUNNER_DOCKER_IMAGE overrides the image.
func TestDockerWorkerRoundTrip(t *testing.T) {
	if os.Getenv("ANSIBLE_RUNNER_DOCKER_TEST") != "1" {
		t.Skip("set ANSIBLE_RUNNER_DOCKER_TEST=1 to run against a real ansible-runner worker")
	}
	image := os.Getenv("ANSIBLE_RUNNER_DOCKER_IMAGE")
	if image == "" {
		image = "tpa-runner-capture"
	}
	want := map[string]struct {
		status string
		rc     int
	}{
		"basic":   {"failed", 4},
		"secrets": {"successful", 0},
	}
	for _, s := range scenarios {
		t.Run(s, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			in, err := Encode(ctx, goldenDataDir(t, s))
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, "docker", "run", "-i", "--rm", image,
				"ansible-runner", "worker", "--private-data-dir=/runner")
			cmd.Stdin = in
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			sink := &recSink{}
			res, derr := Decode(ctx, out, sink, WithArtifactsDir(t.TempDir()))
			werr := cmd.Wait()
			if derr != nil {
				t.Fatalf("decode: %v (wait: %v, stderr: %s)", derr, werr, stderr.String())
			}
			w := want[s]
			if res.Status != w.status || res.RC != w.rc {
				t.Fatalf("result %+v, want %+v; stderr: %s", res, w, stderr.String())
			}
			// Same event types, in the same order, as the golden capture.
			var goldenSink recSink
			if _, err := Decode(ctx, bytes.NewReader(mustRead(t, testdata(s, "worker.bin"))), &goldenSink, WithArtifactsDir(t.TempDir())); err != nil {
				t.Fatal(err)
			}
			if len(sink.calls) != len(goldenSink.calls) {
				t.Fatalf("calls:\n got %v\nwant %v", sink.calls, goldenSink.calls)
			}
			for i := range sink.calls {
				if sink.calls[i] != goldenSink.calls[i] {
					t.Errorf("call %d: %s != %s", i, sink.calls[i], goldenSink.calls[i])
				}
			}
			last := sink.events[len(sink.events)-1]
			if last.Event != events.PlaybookOnStats {
				t.Errorf("last event %s", last.Event)
			}
		})
	}
}
