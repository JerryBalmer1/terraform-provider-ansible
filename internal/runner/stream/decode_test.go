package stream

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/events"
)

// Decode(worker.bin) reproduces the directory `ansible-runner process`
// produced (testdata/<s>/processed), file for file and byte for byte, and
// emits every status and job event in stream order.
func TestDecodeGoldenMatchesProcess(t *testing.T) {
	want := map[string]struct {
		status   string
		rc       int
		statuses []string
	}{
		"basic":   {"failed", 4, []string{"starting", "running", "failed"}},
		"secrets": {"successful", 0, []string{"starting", "running", "successful"}},
	}
	for _, s := range scenarios {
		t.Run(s, func(t *testing.T) {
			raw := mustRead(t, testdata(s, "worker.bin"))
			dir := filepath.Join(t.TempDir(), "artifacts", "fixed-ident")
			sink := &recSink{}
			res, err := Decode(context.Background(), bytes.NewReader(raw), sink, WithArtifactsDir(dir))
			if err != nil {
				t.Fatal(err)
			}
			w := want[s]
			if res.Status != w.status || res.RC != w.rc || res.ArtifactsDir != dir {
				t.Errorf("result %+v, want status %s rc %d dir %s", res, w.status, w.rc, dir)
			}

			got, exp := treeFiles(t, dir), treeFiles(t, testdata(s, "processed"))
			for p, b := range exp {
				g, ok := got[p]
				if !ok {
					t.Errorf("missing %s", p)
				} else if !bytes.Equal(g, b) {
					t.Errorf("%s differs:\n got %.200q\nwant %.200q", p, g, b)
				}
			}
			for p := range got {
				if _, ok := exp[p]; !ok {
					t.Errorf("extra %s", p)
				}
			}

			// Every job event line, in stream order, reached the sink.
			var wantCalls []string
			for _, f := range splitStream(t, raw) {
				if f.line == nil {
					continue
				}
				var m map[string]any
				_ = json.Unmarshal(f.line, &m)
				switch {
				case m["status"] != nil:
					wantCalls = append(wantCalls, "status:"+m["status"].(string))
				case m["event"] != nil && m["event"] != "keepalive":
					wantCalls = append(wantCalls, "event:"+m["event"].(string))
				}
			}
			if !reflect.DeepEqual(sink.calls, wantCalls) {
				t.Errorf("sink calls:\n got %v\nwant %v", sink.calls, wantCalls)
			}
			var statuses []string
			for _, st := range sink.status {
				statuses = append(statuses, st.Status)
				if st.RunnerIdent != "fixed-ident" || len(st.Raw) == 0 {
					t.Errorf("status %+v", st)
				}
			}
			if !reflect.DeepEqual(statuses, w.statuses) {
				t.Errorf("statuses %v", statuses)
			}
			jobEvents, _ := os.ReadDir(filepath.Join(dir, "job_events"))
			if len(jobEvents) != len(sink.events) {
				t.Errorf("%d job_events files, %d events", len(jobEvents), len(sink.events))
			}
			for _, ev := range sink.events {
				if ev.UUID == "" || ev.Counter == 0 || ev.RunnerIdent != "fixed-ident" {
					t.Errorf("event %+v", ev)
				}
			}
		})
	}
}

func TestDecodeSecretsDoNotLeak(t *testing.T) {
	dir := t.TempDir()
	if _, err := Decode(context.Background(), bytes.NewReader(mustRead(t, testdata("secrets", "worker.bin"))), nil, WithArtifactsDir(dir)); err != nil {
		t.Fatal(err)
	}
	files := treeFiles(t, dir)
	files["worker.bin"] = mustRead(t, testdata("secrets", "worker.bin"))
	key := mustRead(t, testdata("secrets", "input", "env", "ssh_key"))
	keyBody := strings.Split(string(key), "\n")[1] // first base64 line of the key
	for p, b := range files {
		for _, secret := range []string{"FAKE-ssh-password-2222", "FAKE-vault-password-0000", "FAKE-vaulted-value-1111", keyBody} {
			if bytes.Contains(b, []byte(secret)) {
				t.Errorf("%s contains secret %q", p, secret)
			}
		}
	}
}

func TestDecodeTruncated(t *testing.T) {
	raw := mustRead(t, testdata("basic", "worker.bin"))
	zipAt := bytes.Index(raw, []byte(`{"zipfile"`))
	cuts := map[string]int{
		"empty":          0,
		"mid first line": 10,
		"after events":   zipAt,
		"mid base64":     zipAt + 500,
		"before eof":     bytes.LastIndex(raw, []byte(`{"eof"`)),
	}
	for name, n := range cuts {
		t.Run(name, func(t *testing.T) {
			_, err := Decode(context.Background(), bytes.NewReader(raw[:n]), nil, WithArtifactsDir(t.TempDir()))
			if err == nil {
				t.Fatal("expected error")
			}
			if name != "mid first line" && !errors.Is(err, ErrTruncated) {
				t.Fatalf("want ErrTruncated, got %v", err)
			}
		})
	}
}

func TestDecodeCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Decode(ctx, bytes.NewReader(mustRead(t, testdata("basic", "worker.bin"))), nil, WithArtifactsDir(t.TempDir()))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

type abortSink struct{ n int }

func (s *abortSink) Event(events.Event) error {
	s.n++
	if s.n == 3 {
		return errors.New("stop")
	}
	return nil
}
func (s *abortSink) Status(events.Status) error { return nil }

func TestDecodeSinkErrorAborts(t *testing.T) {
	_, err := Decode(context.Background(), bytes.NewReader(mustRead(t, testdata("basic", "worker.bin"))), &abortSink{}, WithArtifactsDir(t.TempDir()))
	if err == nil || err.Error() != "stop" {
		t.Fatalf("got %v", err)
	}
}

func zipOf(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(0o600)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	zw.Close()
	return buf.Bytes()
}

func workerStream(lines []string, zipData []byte) []byte {
	var b bytes.Buffer
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	if zipData != nil {
		fmt.Fprintf(&b, `{"zipfile": %d}`+"\n", len(zipData))
		b.WriteString(base64.StdEncoding.EncodeToString(zipData))
	}
	b.WriteString(`{"eof": true}` + "\n")
	return b.Bytes()
}

func TestDecodeRejectsZipSlip(t *testing.T) {
	for _, name := range []string{"../evil", "a/../../evil", "/abs", `..\evil`, "a/./b"} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "art")
			in := workerStream(nil, zipOf(t, map[string]string{name: "x"}))
			_, err := Decode(context.Background(), bytes.NewReader(in), nil, WithArtifactsDir(dir))
			if !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("got %v", err)
			}
			if _, err := os.Stat(filepath.Join(parent, "evil")); err == nil {
				t.Fatal("file escaped")
			}
		})
	}
}

func TestDecodeRejectsUnsafeEventUUID(t *testing.T) {
	in := workerStream([]string{`{"uuid": "../../x", "counter": 1, "event": "verbose"}`}, nil)
	if _, err := Decode(context.Background(), bytes.NewReader(in), nil, WithArtifactsDir(t.TempDir())); err == nil {
		t.Fatal("expected error")
	}
}

func TestDecodeLargeLinesKeepaliveAndWhitespaceInBase64(t *testing.T) {
	big := strings.Repeat("x", 5<<20)
	ev := fmt.Sprintf(`{"uuid": "u1", "counter": 1, "event": "verbose", "stdout": %q, "runner_ident": "r"}`, big)
	zipData := zipOf(t, map[string]string{"rc": "2", "status": "failed"})
	b64 := base64.StdEncoding.EncodeToString(zipData)
	var in bytes.Buffer
	in.WriteString(`{"event": "keepalive", "counter": 0, "uuid": 0}` + "\n")
	in.WriteString(`{"status": "running", "runner_ident": "r"}` + "\n")
	in.WriteString(ev + "\n")
	in.WriteString(`{"uuid": "", "counter": 0, "event": "x"}` + "\n") // skipped like process
	fmt.Fprintf(&in, `{"zipfile": %d}`+"\n", len(zipData))
	in.WriteString(b64[:10] + "\r\n" + b64[10:]) // Base64IO ignores whitespace
	in.WriteString(`{"eof": true}`)              // no trailing newline
	sink := &recSink{}
	dir := t.TempDir()
	res, err := Decode(context.Background(), &in, sink, WithArtifactsDir(dir))
	if err != nil {
		t.Fatal(err)
	}
	if res.RC != 2 || res.Status != "running" {
		t.Errorf("res %+v", res)
	}
	if len(sink.events) != 1 || len(sink.events[0].Stdout) != len(big) {
		t.Errorf("events %d", len(sink.events))
	}
	b, err := os.ReadFile(filepath.Join(dir, "job_events", "1-u1.json"))
	if err != nil || string(b) != ev {
		t.Errorf("job event file: %v", err)
	}
}

func TestDecodeNoArtifactsRCUnknownAndTempDir(t *testing.T) {
	in := workerStream([]string{`{"status": "error", "job_explanation": "Failed to JSON parse a line from transmit stream."}`}, nil)
	res, err := Decode(context.Background(), bytes.NewReader(in), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(res.ArtifactsDir)
	if res.Status != "error" || res.RC != RCUnknown || res.ArtifactsDir == "" {
		t.Fatalf("%+v", res)
	}
}

func TestDecodeBadJSON(t *testing.T) {
	_, err := Decode(context.Background(), strings.NewReader("not json\n"), nil, WithArtifactsDir(t.TempDir()))
	if err == nil || errors.Is(err, ErrTruncated) {
		t.Fatalf("got %v", err)
	}
}

// Decode also reads transmit streams (kwargs line is skipped as an event
// without counter): the unpacked tree equals DataDir.Files().
func TestDecodeOfEncodeUnpacksDataDir(t *testing.T) {
	d := goldenDataDir(t, "secrets")
	dir := t.TempDir()
	if _, err := Decode(context.Background(), bytes.NewReader(encodeBytes(t, d)), nil, WithArtifactsDir(dir)); err != nil {
		t.Fatal(err)
	}
	files, _ := d.Files()
	got := treeFiles(t, dir)
	for p, b := range files {
		if !bytes.Equal(got[p], b) {
			t.Errorf("%s differs", p)
		}
	}
	st, err := os.Stat(filepath.Join(dir, "env", "settings"))
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("mtime %v", st.ModTime())
	}
}
