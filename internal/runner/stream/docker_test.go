package stream

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/datadir"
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

// newTestSSHKey returns a fresh ed25519 private key in OpenSSH PEM form and
// the base64 body of its first line (for leak checks). No private key is
// checked into the repo: one in testdata trips secret scanning / push
// protection.
func newTestSSHKey(t *testing.T) (pemBytes []byte, body string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, err := ssh.MarshalPrivateKey(priv, "tpa-runtime-test-key")
	if err != nil {
		t.Fatal(err)
	}
	pemBytes = pem.EncodeToMemory(blk)
	return pemBytes, strings.Split(string(pemBytes), "\n")[1]
}

// TestDockerWorkerSSHKey runs a real worker with env/ssh_key set to a key
// generated at test time. The playbook checks the key is loaded in the
// ssh-agent runner wraps the run in; the key material must appear nowhere in
// the worker output or the decoded artifacts. Opt-in like
// TestDockerWorkerRoundTrip.
func TestDockerWorkerSSHKey(t *testing.T) {
	if os.Getenv("ANSIBLE_RUNNER_DOCKER_TEST") != "1" {
		t.Skip("set ANSIBLE_RUNNER_DOCKER_TEST=1 to run against a real ansible-runner worker")
	}
	image := os.Getenv("ANSIBLE_RUNNER_DOCKER_IMAGE")
	if image == "" {
		image = "tpa-runner-capture"
	}
	key, keyBody := newTestSSHKey(t)
	d := datadir.DataDir{
		Project: fstest.MapFS{"site.yml": {Data: []byte(`- hosts: localhost
  gather_facts: false
  tasks:
    - name: ssh key is loaded in the agent
      ansible.builtin.command: ssh-add -l
      changed_when: false
`)}},
		Inventory: []byte("localhost ansible_connection=local ansible_python_interpreter=auto_silent\n"),
		SSHKey:    key,
		Ident:     "ssh-key",
		Playbook:  "site.yml",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	in, err := Encode(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "docker", "run", "-i", "--rm", image,
		"ansible-runner", "worker", "--private-data-dir=/runner")
	cmd.Stdin = in
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	_ = cmd.Run() // the exit code is the playbook rc; judged from the stream below
	dir := t.TempDir()
	sink := &recSink{}
	res, err := Decode(ctx, bytes.NewReader(stdout.Bytes()), sink, WithArtifactsDir(dir))
	if err != nil {
		t.Fatalf("decode: %v; stderr: %s", err, stderr.String())
	}
	if res.Status != "successful" || res.RC != 0 {
		out, _ := os.ReadFile(filepath.Join(dir, "stdout"))
		t.Fatalf("result %+v, want successful/0; stdout:\n%s", res, out)
	}
	verbose := false
	for _, ev := range sink.events {
		if ev.Event != events.Verbose {
			continue
		}
		v, err := events.ParseEventData(ev)
		if err != nil {
			t.Fatalf("verbose event: %v", err)
		}
		if _, unknown := v.(*events.UnknownData); unknown {
			t.Error("verbose event is not modelled")
		}
		verbose = true
	}
	if !verbose {
		t.Error(`no verbose event; runner emits "Identity added" when it loads env/ssh_key`)
	}
	if bytes.Contains(stdout.Bytes(), []byte(keyBody)) {
		t.Error("worker output contains the private key")
	}
	if err := filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err == nil && bytes.Contains(b, []byte(keyBody)) {
			t.Errorf("%s contains the private key", p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestDockerCaptureImageMatchesVersions: the goldens in testdata were captured with the Python
// packages listed under "pip freeze:" in testdata/VERSIONS, and TestDockerWorkerRoundTrip compares
// a live worker's event sequence with them. An image built with other package versions can emit
// events the goldens do not have (cryptography 51 prints a DSA deprecation warning that runner
// turns into two "verbose" events), so the image must carry exactly the recorded versions.
func TestDockerCaptureImageMatchesVersions(t *testing.T) {
	if os.Getenv("ANSIBLE_RUNNER_DOCKER_TEST") != "1" {
		t.Skip("set ANSIBLE_RUNNER_DOCKER_TEST=1 to run against a real ansible-runner worker")
	}
	image := os.Getenv("ANSIBLE_RUNNER_DOCKER_IMAGE")
	if image == "" {
		image = "tpa-runner-capture"
	}
	_, after, ok := strings.Cut(string(mustRead(t, filepath.Join("..", "testdata", "VERSIONS"))), "\npip freeze:\n")
	if !ok {
		t.Fatal(`testdata/VERSIONS has no "pip freeze:" section`)
	}
	want := strings.Fields(after)
	out, err := exec.Command("docker", "run", "--rm", image, "cat", "/pip-freeze.txt").Output()
	if err != nil {
		t.Fatalf("read /pip-freeze.txt from %s: %v", image, err)
	}
	if got := strings.Fields(string(out)); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("%s has different Python packages than the goldens were captured with:\n got %v\nwant %v", image, got, want)
	}
}
