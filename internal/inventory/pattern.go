package inventory

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

const asciiLetters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

var (
	rangeRe       = regexp.MustCompile(`^(.*?)\[([^\[\]:]*):([^\[\]:]*)(?::([^\[\]:]*))?\](.*)$`)
	bracketPortRe = regexp.MustCompile(`^\[([^\]]+)\]:(\d+)$`)
)

// HasRange reports whether a host pattern contains an [x:y] range.
func HasRange(pattern string) bool {
	return rangeRe.MatchString(pattern)
}

// ExpandHostPattern expands an Ansible host pattern such as `web[01:03]`,
// `db-[a:c].example.com`, `node[0:10:5]` or `host:2222` into host names and
// an optional port (0 when absent). Semantics follow ansible.inventory.helpers
// expand_hostname_range and parse_address:
//   - numeric ranges keep zero padding when the start has a leading zero, and
//     then begin and end must have equal length;
//   - alphabetic ranges walk string.ascii_letters (a-z then A-Z);
//   - an optional third field is the step;
//   - multiple ranges in one pattern expand as a cartesian product;
//   - `host:port` and `[v6addr]:port` split off a port; bare IPv6 addresses
//     are left alone.
func ExpandHostPattern(pattern string) ([]string, int, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil, 0, fmt.Errorf("empty host pattern")
	}
	host, port, err := splitPort(pattern)
	if err != nil {
		return nil, 0, err
	}
	if !HasRange(host) {
		return []string{host}, port, nil
	}
	names, err := expandRange(host)
	if err != nil {
		return nil, 0, fmt.Errorf("host pattern %q: %w", pattern, err)
	}
	return names, port, nil
}

func splitPort(p string) (string, int, error) {
	if m := bracketPortRe.FindStringSubmatch(p); m != nil && net.ParseIP(m[1]) != nil {
		// [IPv6]:port
		port, err := strconv.Atoi(m[2])
		return m[1], port, err
	}
	// Find unbracketed colons.
	depth, colons, last := 0, 0, -1
	for i, r := range p {
		switch r {
		case '[':
			depth++
		case ']':
			depth--
		case ':':
			if depth == 0 {
				colons++
				last = i
			}
		}
	}
	if colons != 1 {
		return p, 0, nil // no port, or a bare IPv6 address
	}
	portStr := p[last+1:]
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return "", 0, fmt.Errorf("host pattern %q: invalid port %q", p, portStr)
	}
	return p[:last], port, nil
}

func expandRange(pattern string) ([]string, error) {
	m := rangeRe.FindStringSubmatch(pattern)
	if m == nil {
		return []string{pattern}, nil
	}
	head, beg, end, stepStr, tail := m[1], m[2], m[3], m[4], m[5]
	if beg == "" {
		beg = "0"
	}
	if end == "" {
		return nil, fmt.Errorf("host range must specify end value")
	}
	step := 1
	if stepStr != "" {
		s, err := strconv.Atoi(stepStr)
		if err != nil || s <= 0 {
			return nil, fmt.Errorf("invalid host range step %q", stepStr)
		}
		step = s
	}
	var seq []string
	ib, ie := strings.Index(asciiLetters, beg), strings.Index(asciiLetters, end)
	if len(beg) == 1 && len(end) == 1 && ib >= 0 && ie >= 0 {
		if ib > ie {
			return nil, fmt.Errorf("host range must have begin <= end")
		}
		for i := ib; i <= ie; i += step {
			seq = append(seq, string(asciiLetters[i]))
		}
	} else {
		nb, err1 := strconv.Atoi(beg)
		ne, err2 := strconv.Atoi(end)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("host range %q:%q is neither numeric nor a single letter", beg, end)
		}
		if nb > ne {
			return nil, fmt.Errorf("host range must have begin <= end")
		}
		width := 0
		if beg[0] == '0' && len(beg) > 1 {
			if len(beg) != len(end) {
				return nil, fmt.Errorf("host range must specify equal-length begin and end formats")
			}
			width = len(beg)
		}
		for i := nb; i <= ne; i += step {
			s := strconv.Itoa(i)
			if width > 0 && len(s) < width {
				s = strings.Repeat("0", width-len(s)) + s
			}
			seq = append(seq, s)
		}
	}
	var out []string
	for _, s := range seq {
		more, err := expandRange(head + s + tail)
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
	}
	return out, nil
}
