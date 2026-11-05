package stream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/events"
)

// ErrTruncated is returned (wrapped) when the worker stream ends before the
// {"eof": true} line.
var ErrTruncated = errors.New("stream: worker stream ended before eof")

// MaxLineBytes bounds a single JSON line of the worker stream. Runner caps
// event "res" at 700000 characters, so real lines stay far below this.
const MaxLineBytes = 256 << 20

// RCUnknown is Result.RC when the stream carried no artifacts/<ident>/rc.
const RCUnknown = -1

// Decode consumes an `ansible-runner worker` output stream the way
// `ansible-runner process` does:
//
//   - {"status": ...} lines go to sink.Status (Raw holds the whole line;
//     it can include env and command, so never persist it);
//   - {"zipfile": N} is followed by base64 of an N-byte zip of the worker's
//     artifacts/<ident>/ directory, which is unpacked into the artifacts dir;
//   - {"eof": true} ends the stream;
//   - {"event": "keepalive", ...} is ignored;
//   - any other line is a job event: sink.Event is called and the line is
//     written verbatim to <artifacts>/job_events/<counter>-<uuid>.json (the
//     same bytes `process` writes: the worker emits json.dumps(event) and
//     process writes json.dump of the parsed event). Events without counter
//     or uuid are skipped, as in `process`.
//
// The artifacts dir is the equivalent of process's
// <private_data_dir>/artifacts/<ident>/ (WithArtifactsDir, or a new temp
// dir). Result.Status is the last status seen; Result.RC is read from the
// unpacked rc file, or RCUnknown.
//
// Decode checks ctx between lines and while reading the artifacts payload,
// but cannot interrupt a blocked Read: callers should close r (e.g. the
// container's stdout pipe) when ctx is cancelled.
func Decode(ctx context.Context, r io.Reader, sink events.EventSink, opts ...DecodeOption) (Result, error) {
	var o DecodeOptions
	for _, opt := range opts {
		opt(&o)
	}
	res := Result{RC: RCUnknown}
	dir := o.ArtifactsDir
	if dir == "" {
		d, err := os.MkdirTemp("", "ansible-runner-artifacts-")
		if err != nil {
			return res, err
		}
		dir = d
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return res, err
	}
	dir = abs
	res.ArtifactsDir = dir
	jobEvents := filepath.Join(dir, "job_events")
	if err := os.MkdirAll(jobEvents, 0o700); err != nil {
		return res, err
	}

	br := bufio.NewReaderSize(r, 1<<20)
	gotArtifacts := false
	for lineNo := 1; ; lineNo++ {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		line, err := readLine(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return res, fmt.Errorf("%w (after %d lines)", ErrTruncated, lineNo-1)
			}
			return res, fmt.Errorf("stream: line %d: %w", lineNo, err)
		}
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(line, &probe); err != nil {
			return res, fmt.Errorf("stream: line %d: invalid JSON: %w (%.200q)", lineNo, err, line)
		}

		switch {
		case has(probe, "status"):
			var st events.Status
			if err := json.Unmarshal(line, &st); err != nil {
				return res, fmt.Errorf("stream: line %d: bad status: %w", lineNo, err)
			}
			st.Raw = append(json.RawMessage(nil), line...)
			res.Status = st.Status
			if sink != nil {
				if err := sink.Status(st); err != nil {
					return res, err
				}
			}

		case has(probe, "zipfile"):
			var z struct {
				Zipfile int64 `json:"zipfile"`
			}
			if err := json.Unmarshal(line, &z); err != nil || z.Zipfile < 0 {
				return res, fmt.Errorf("stream: line %d: bad zipfile header %.200q", lineNo, line)
			}
			data, err := readBase64(ctx, br, z.Zipfile)
			if err != nil {
				return res, fmt.Errorf("stream: artifacts payload: %w", err)
			}
			if err := unzipInto(data, dir); err != nil {
				return res, err
			}
			gotArtifacts = true

		case has(probe, "eof"):
			if gotArtifacts {
				if b, err := os.ReadFile(filepath.Join(dir, "rc")); err == nil {
					if rc, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
						res.RC = rc
					}
				}
			}
			return res, nil

		default:
			if ev := probe["event"]; string(ev) == `"keepalive"` {
				continue
			}
			if !truthy(probe["counter"]) || !truthy(probe["uuid"]) {
				continue
			}
			var ev events.Event
			if err := json.Unmarshal(line, &ev); err != nil {
				return res, fmt.Errorf("stream: line %d: bad event: %w", lineNo, err)
			}
			name := strconv.Itoa(ev.Counter) + "-" + ev.UUID + ".json"
			if ev.UUID == "" || strings.ContainsAny(ev.UUID, `/\:`) || !filepath.IsLocal(name) {
				return res, fmt.Errorf("stream: line %d: unsafe event uuid %q", lineNo, ev.UUID)
			}
			if sink != nil {
				if err := sink.Event(ev); err != nil {
					return res, err
				}
			}
			if err := os.WriteFile(filepath.Join(jobEvents, name), line, 0o600); err != nil {
				return res, err
			}
		}
	}
}

func has(m map[string]json.RawMessage, k string) bool {
	_, ok := m[k]
	return ok
}

// truthy mirrors Python's `if not value` for a JSON value.
func truthy(v json.RawMessage) bool {
	s := string(bytes.TrimSpace(v))
	switch s {
	case "", "null", "false", "0", `""`, "[]", "{}", "0.0":
		return false
	}
	return true
}

// readLine returns the next line without its trailing newline. A final
// line without newline is returned as is; EOF with no data is io.EOF.
func readLine(br *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > MaxLineBytes {
			return nil, fmt.Errorf("line longer than %d bytes", MaxLineBytes)
		}
		switch {
		case err == nil:
			return bytes.TrimRight(buf[:len(buf)-1], "\r"), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if len(bytes.TrimSpace(buf)) == 0 {
				return nil, io.EOF
			}
			return buf, nil
		default:
			return nil, err
		}
	}
}

// readBase64 reads base64 text from br until n decoded bytes are available,
// skipping whitespace like ansible-runner's Base64IO, and stops right after
// the last base64 character so the next line can follow immediately.
func readBase64(ctx context.Context, br *bufio.Reader, n int64) ([]byte, error) {
	need := base64.StdEncoding.EncodedLen(int(n))
	if int64(need) < n { // overflow guard
		return nil, fmt.Errorf("payload too large: %d", n)
	}
	enc := make([]byte, 0, need)
	for len(enc) < need {
		if len(enc)%(1<<16) == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		c, err := br.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("%w: base64 payload cut short (%d of %d chars)", ErrTruncated, len(enc), need)
			}
			return nil, err
		}
		switch c {
		case ' ', '\t', '\n', '\r', '\v', '\f':
			continue
		}
		enc = append(enc, c)
	}
	out := make([]byte, base64.StdEncoding.DecodedLen(len(enc)))
	m, err := base64.StdEncoding.Decode(out, enc)
	if err != nil {
		return nil, err
	}
	if int64(m) != n {
		return nil, fmt.Errorf("base64 payload decodes to %d bytes, header said %d", m, n)
	}
	return out[:m], nil
}
