package stream

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/datadir"
)

// bs is a backslash, so expected JSON escapes can be spelled without
// tooling turning them into literal characters.
const bs = "\\"

func encodeBytes(t *testing.T, d datadir.DataDir) []byte {
	t.Helper()
	r, err := Encode(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// With the golden deflate payloads substituted, Encode reproduces the
// captured `ansible-runner transmit` bytes exactly: header line, zipfile
// line, every zip header/central directory/EOCD byte, base64, eof.
func TestEncodeByteExactWithReplayedDeflate(t *testing.T) {
	for _, s := range scenarios {
		t.Run(s, func(t *testing.T) {
			golden := mustRead(t, testdata(s, "transmit.bin"))
			frames := splitStream(t, golden)
			got, err := encode(context.Background(), goldenDataDir(t, s), replayDeflate(t, zipEntries(t, frames[2].zip)))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, golden) {
				i := 0
				for i < len(got) && i < len(golden) && got[i] == golden[i] {
					i++
				}
				t.Fatalf("differs at byte %d (len got %d, want %d)\n got %.120q\nwant %.120q", i, len(got), len(golden), got[i:], golden[i:])
			}
		})
	}
}

// With Go's own deflate, everything except the compressed payloads (and
// the sizes/offsets that depend on them) is identical, and the contents
// decompress to the same bytes.
func TestEncodeSemanticallyEqualToGolden(t *testing.T) {
	for _, s := range scenarios {
		t.Run(s, func(t *testing.T) {
			golden := splitStream(t, mustRead(t, testdata(s, "transmit.bin")))
			got := splitStream(t, encodeBytes(t, goldenDataDir(t, s)))
			if len(got) != 4 || len(golden) != 4 {
				t.Fatalf("frames: got %d want %d", len(got), len(golden))
			}
			if !bytes.Equal(got[0].line, golden[0].line) {
				t.Errorf("kwargs line:\n got %s\nwant %s", got[0].line, golden[0].line)
			}
			if !bytes.Equal(got[3].line, golden[3].line) {
				t.Errorf("eof line: %s", got[3].line)
			}
			ge, we := zipEntries(t, got[2].zip), zipEntries(t, golden[2].zip)
			if len(ge) != len(we) {
				t.Fatalf("entries %d != %d", len(ge), len(we))
			}
			// The deprecated 32-bit/DOS fields are compared on purpose: they are
			// what CPython writes and what the golden holds.
			for i := range we {
				g, w := ge[i].hdr, we[i].hdr
				g.CompressedSize, g.CompressedSize64 = 0, 0 //nolint:staticcheck // see above
				w.CompressedSize, w.CompressedSize64 = 0, 0 //nolint:staticcheck // see above
				if g.Name != w.Name || g.CreatorVersion != w.CreatorVersion || g.ReaderVersion != w.ReaderVersion ||
					g.Flags != w.Flags || g.Method != w.Method || g.ModifiedTime != w.ModifiedTime || //nolint:staticcheck // see above
					g.ModifiedDate != w.ModifiedDate || g.CRC32 != w.CRC32 || g.UncompressedSize64 != w.UncompressedSize64 ||
					g.ExternalAttrs != w.ExternalAttrs || !bytes.Equal(g.Extra, w.Extra) || g.Comment != w.Comment {
					t.Errorf("entry %d header:\n got %+v\nwant %+v", i, g, w)
				}
				if !bytes.Equal(ge[i].content, we[i].content) {
					t.Errorf("entry %s content differs", w.Name)
				}
			}
		})
	}
}

func TestEncodeKwargs(t *testing.T) {
	d := datadir.DataDir{
		Ident:    "id-1",
		Playbook: "deploy.yml",
		Kwargs: map[string]any{
			"limit":     "web",
			"forks":     float64(5),
			"verbosity": 2,
			"tags":      "a,b",
			"skip_tags": "c",
			"note":      "caf\xc3\xa9 \U0001F600 \"q\" \\ /",
		},
	}
	header := strings.SplitN(string(encodeBytes(t, d)), "\n", 2)[0]
	for _, want := range []string{
		`{"kwargs": {"ident": "id-1", "binary": null, "playbook": "deploy.yml", `,
		`"verbosity": 2, `,
		`"forks": 5, `,
		`"limit": "web", "suppress_env_files": true, "note": "caf` + bs + `u00e9 ` + bs + `ud83d` + bs + `ude00 \"q\" \\ /", "skip_tags": "c", "tags": "a,b"}}`,
	} {
		if !strings.Contains(header, want) {
			t.Errorf("header missing %s\n%s", want, header)
		}
	}
	for _, bad := range []string{"envvars", "passwords", "ssh_key", "private_data_dir", "suppress_env_files", "cmdline"} {
		if _, err := Encode(context.Background(), datadir.DataDir{Kwargs: map[string]any{bad: "x"}}); err == nil {
			t.Errorf("kwarg %s accepted", bad)
		}
	}
}

func TestEncodeZipIsStandard(t *testing.T) {
	d := goldenDataDir(t, "secrets")
	frames := splitStream(t, encodeBytes(t, d))
	zr, err := zip.NewReader(bytes.NewReader(frames[2].zip), int64(len(frames[2].zip)))
	if err != nil {
		t.Fatal(err)
	}
	files, _ := d.Files()
	n := 0
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		n++
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		if !bytes.Equal(b, files[f.Name]) {
			t.Errorf("%s differs", f.Name)
		}
		if !f.Modified.Equal(datadir.ModTime) {
			t.Errorf("%s mtime %v", f.Name, f.Modified)
		}
	}
	if n != len(files) {
		t.Errorf("zip has %d files, Files() %d", n, len(files))
	}
}

func TestEncodeCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Encode(ctx, datadir.DataDir{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestPyDumps(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{nil, "null"},
		{map[string]any{"b": 1, "a": []any{true, false, nil, 1.5, "x"}}, `{"a": [true, false, null, 1.5, "x"], "b": 1}`},
		{"\x00\x1f\x7f\xe2\x80\xa8", `"\u0000\u001f\u007f` + bs + `u2028"`},
		{[]string{"a"}, `["a"]`},
		{struct {
			A int `json:"a"`
		}{3}, `{"a": 3}`},
	}
	for _, c := range cases {
		got, err := pyDumps(c.in)
		if err != nil || string(got) != c.want {
			t.Errorf("pyDumps(%#v) = %s, %v; want %s", c.in, got, err, c.want)
		}
	}
}
