package provider

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// runSecretMask replaces secret values found in artifacts and messages.
const runSecretMask = "********"

// runMinSecretLen: shorter values are not scrubbed (masking "1" or "yes"
// would wreck the artifacts and hide nothing).
const runMinSecretLen = 4

// runScrubber masks known secret values. Secrets reach the worker only
// through env/passwords, the vault password file, env/ssh_key and the
// secret-extra-vars file in project/, none of which runner returns in the
// artifacts. A playbook can still print a secret (a debug task, a module
// error echoing its input), so the action scrubs the returned artifacts and
// its own messages as defence in depth.
type runScrubber struct {
	needles [][]byte
}

func newRunScrubber(secrets []string) *runScrubber {
	s := &runScrubber{}
	seen := map[string]bool{}
	add := func(v string) {
		if len(v) < runMinSecretLen || seen[v] {
			return
		}
		seen[v] = true
		s.needles = append(s.needles, []byte(v))
	}
	for _, v := range secrets {
		add(v)
		// JSON-escaped form, as it appears inside job_events.
		if b, err := json.Marshal(v); err == nil {
			add(string(b[1 : len(b)-1]))
		}
		// Multi-line secrets (keys): also each long line on its own.
		if strings.Contains(v, "\n") {
			for _, line := range strings.Split(v, "\n") {
				line = strings.TrimSpace(line)
				if len(line) >= 16 && !strings.HasPrefix(line, "-----") {
					add(line)
				}
			}
		}
	}
	// Longest first so a whole secret is masked before its parts.
	slices.SortFunc(s.needles, func(a, b []byte) int { return len(b) - len(a) })
	return s
}

func (s *runScrubber) empty() bool { return s == nil || len(s.needles) == 0 }

func (s *runScrubber) bytes(b []byte) ([]byte, bool) {
	changed := false
	for _, n := range s.needles {
		if bytes.Contains(b, n) {
			b = bytes.ReplaceAll(b, n, []byte(runSecretMask))
			changed = true
		}
	}
	return b, changed
}

func (s *runScrubber) String(in string) string {
	if s.empty() {
		return in
	}
	out, _ := s.bytes([]byte(in))
	return string(out)
}

// dir rewrites every regular file under root that contains a secret.
// It returns the number of files changed.
func (s *runScrubber) dir(root string) (int, error) {
	if s.empty() {
		return 0, nil
	}
	n := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out, changed := s.bytes(b)
		if !changed {
			return nil
		}
		n++
		return os.WriteFile(p, out, 0o600)
	})
	return n, err
}

// runSecretStrings collects the string leaves of a secret extra vars value.
func runSecretStrings(v any, out []string) []string {
	switch t := v.(type) {
	case string:
		out = append(out, t)
	case map[string]any:
		for _, e := range t {
			out = runSecretStrings(e, out)
		}
	case []any:
		for _, e := range t {
			out = runSecretStrings(e, out)
		}
	}
	return out
}
