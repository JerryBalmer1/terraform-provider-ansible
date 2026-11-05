package stream

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/datadir"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/events"
)

var scenarios = []string{"basic", "secrets"}

func testdata(parts ...string) string {
	return filepath.Join(append([]string{"..", "testdata"}, parts...)...)
}

func mustRead(t testing.TB, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// goldenDataDir returns the DataDir that renders to testdata/<s>/input (see
// datadir tests, which check Files() against that tree).
func goldenDataDir(t testing.TB, s string) datadir.DataDir {
	switch s {
	case "basic":
		return datadir.DataDir{
			Project:   os.DirFS(testdata("basic", "input", "project")),
			Inventory: mustRead(t, testdata("basic", "input", "inventory", "hosts")),
			EnvVars:   map[string]any{"TPA_NON_SECRET": "visible-envvar"},
			Ident:     "fixed-ident",
			Playbook:  "site.yml",
		}
	case "secrets":
		return datadir.DataDir{
			Project:       os.DirFS(testdata("secrets", "input", "project")),
			Inventory:     mustRead(t, testdata("secrets", "input", "inventory", "hosts")),
			ExtraVars:     map[string]any{"tpa_extra": "fake-extravar-value"},
			Passwords:     map[string]string{`^SSH password:\s*?$`: "FAKE-ssh-password-2222"},
			SSHKey:        mustRead(t, testdata("secrets", "input", "env", "ssh_key")),
			VaultPassword: []byte("FAKE-vault-password-0000\n"),
			Ident:         "fixed-ident",
			Playbook:      "site.yml",
		}
	}
	t.Fatalf("unknown scenario %s", s)
	return datadir.DataDir{}
}

// frame is one element of a transmit/worker stream.
type frame struct {
	line []byte // JSON line (without newline), or nil for a zip payload
	zip  []byte // decoded payload
}

// splitStream parses a stream independently of Decode: JSON lines, and
// after {"zipfile": N} exactly 4*ceil(N/3) base64 characters.
func splitStream(t testing.TB, b []byte) []frame {
	t.Helper()
	var out []frame
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			t.Fatalf("unterminated line %.80q", b)
		}
		line := b[:i]
		b = b[i+1:]
		out = append(out, frame{line: line})
		var z struct {
			Zipfile *int `json:"zipfile"`
		}
		if err := json.Unmarshal(line, &z); err != nil {
			t.Fatalf("bad line %.80q: %v", line, err)
		}
		if z.Zipfile != nil {
			n := base64.StdEncoding.EncodedLen(*z.Zipfile)
			data, err := base64.StdEncoding.DecodeString(string(b[:n]))
			if err != nil {
				t.Fatal(err)
			}
			if len(data) != *z.Zipfile {
				t.Fatalf("zip size %d != %d", len(data), *z.Zipfile)
			}
			out = append(out, frame{zip: data})
			b = b[n:]
		}
	}
	return out
}

// rawEntry is a zip entry with its raw (still compressed) payload and
// every header field.
type rawEntry struct {
	hdr zip.FileHeader
	raw []byte
	// content is the uncompressed data.
	content []byte
}

func zipEntries(t testing.TB, data []byte) []rawEntry {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var out []rawEntry
	for _, f := range zr.File {
		rr, err := f.OpenRaw()
		if err != nil {
			t.Fatal(err)
		}
		raw := new(bytes.Buffer)
		if _, err := raw.ReadFrom(rr); err != nil {
			t.Fatal(err)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content := new(bytes.Buffer)
		if _, err := content.ReadFrom(rc); err != nil {
			t.Fatal(err)
		}
		rc.Close()
		out = append(out, rawEntry{hdr: f.FileHeader, raw: raw.Bytes(), content: content.Bytes()})
	}
	return out
}

// replayDeflate returns a compressFunc that answers with the golden zip's
// own deflate payloads (keyed by uncompressed content), so the rest of the
// encoder can be checked byte-for-byte.
func replayDeflate(t testing.TB, golden []rawEntry) compressFunc {
	m := map[string][]byte{}
	for _, e := range golden {
		if e.hdr.Method == zip.Deflate {
			m[string(e.content)] = e.raw
		}
	}
	return func(b []byte) ([]byte, error) {
		c, ok := m[string(b)]
		if !ok {
			t.Errorf("no golden payload for content %.60q", b)
			return deflate(b)
		}
		return c, nil
	}
}

// treeFiles reads every regular file under root (slash paths).
func treeFiles(t testing.TB, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." {
				out[rel+"/"] = nil
			}
			return nil
		}
		b, err := os.ReadFile(p)
		out[rel] = b
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// recSink records sink calls in order.
type recSink struct {
	calls  []string
	events []events.Event
	status []events.Status
}

func (s *recSink) Event(ev events.Event) error {
	s.calls = append(s.calls, "event:"+ev.Event)
	s.events = append(s.events, ev)
	return nil
}

func (s *recSink) Status(st events.Status) error {
	s.calls = append(s.calls, "status:"+st.Status)
	s.status = append(s.status, st)
	return nil
}
