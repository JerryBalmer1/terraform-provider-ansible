package inventory

import (
	"bufio"
	"fmt"
	"maps"
	"regexp"
	"strings"
)

var (
	iniSectionRe   = regexp.MustCompile(`^\[([^:\]\s]+)(?::(\w+))?\]\s*(?:#.*)?$`)
	iniGroupNameRe = regexp.MustCompile(`^([^:\]\s]+)\s*(?:#.*)?$`)
)

// ParseINI parses a static INI inventory with the semantics of ansible's
// `ini` inventory plugin:
//   - hosts before any section belong to "ungrouped";
//   - `[group]` lists host patterns (ranges such as web[01:03] and
//     host:port are expanded) optionally followed by key=value variables,
//     tokenised like shlex (quotes, backslashes, # comments);
//   - `[group:vars]` holds key=value group variables; the group must be
//     declared by a `[group]` or `[group:children]` section or as a child
//     somewhere in the file, except for "all" and "ungrouped";
//   - `[group:children]` lists child group names;
//   - values are converted like ansible's _parse_value (Python literal_eval:
//     ints, floats, True/False/None, quoted strings, lists, dicts) and fall
//     back to the raw string;
//   - lines starting with # or ; are comments.
//
// A child group named in `[x:children]` that never gets its own section is
// created empty (ansible-core 2.x behaves the same for children).
func ParseINI(content string) (*Inventory, error) {
	inv := New()
	inv.Group(GroupAll)
	inv.Group(GroupUngrouped)
	declared := map[string]bool{GroupAll: true, GroupUngrouped: true}
	pendingVars := map[string]int{}

	group, state := GroupUngrouped, "hosts"
	sc := bufio.NewScanner(strings.NewReader(content))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	lineno := 0
	for sc.Scan() {
		lineno++
		line := strings.TrimSpace(sc.Text())
		if lineno == 1 {
			line = strings.TrimPrefix(line, string(rune(0xFEFF)))
		}
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if m := iniSectionRe.FindStringSubmatch(line); m != nil {
			group, state = m[1], m[2]
			if state == "" {
				state = "hosts"
			}
			switch state {
			case "hosts", "children":
				declared[group] = true
				delete(pendingVars, group)
			case "vars":
				if !declared[group] {
					if _, ok := pendingVars[group]; !ok {
						pendingVars[group] = lineno
					}
				}
			default:
				return nil, fmt.Errorf("line %d: section [%s:%s] has unknown type: %s", lineno, m[1], m[2], m[2])
			}
			inv.Group(group)
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			return nil, fmt.Errorf("line %d: invalid section entry %q: make sure there are no spaces or other invalid characters in the section entry", lineno, line)
		}
		switch state {
		case "hosts":
			tokens, err := shlexSplit(line)
			if err != nil {
				return nil, fmt.Errorf("line %d: error parsing host definition %q: %w", lineno, line, err)
			}
			if len(tokens) == 0 {
				continue
			}
			names, port, err := ExpandHostPattern(tokens[0])
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineno, err)
			}
			vars := map[string]any{}
			for _, t := range tokens[1:] {
				k, v, ok := strings.Cut(t, "=")
				if !ok {
					return nil, fmt.Errorf("line %d: expected key=value host variable assignment, got: %s", lineno, t)
				}
				vars[k] = parseINIValue(v)
			}
			if port != 0 {
				vars["ansible_port"] = int64(port)
			}
			for _, n := range names {
				maps.Copy(inv.Host(n).Vars, vars)
				if group != GroupAll {
					inv.AddHostToGroup(n, group)
				}
			}
		case "vars":
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				return nil, fmt.Errorf("line %d: expected key=value, got: %s", lineno, line)
			}
			inv.Group(group).Vars[strings.TrimSpace(k)] = parseINIValue(strings.TrimSpace(v))
		case "children":
			m := iniGroupNameRe.FindStringSubmatch(line)
			if m == nil {
				return nil, fmt.Errorf("line %d: %q is not a valid group name", lineno, line)
			}
			if err := inv.AddChild(group, m[1]); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineno, err)
			}
			declared[m[1]] = true
			delete(pendingVars, m[1])
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	for _, g := range sortedKeys(pendingVars) {
		return nil, fmt.Errorf("line %d: section [%s:vars] not valid for undefined group: %s", pendingVars[g], g, g)
	}
	pruneImplicit(inv)
	return inv, inv.Validate()
}

// pruneImplicit drops the implicit "all"/"ungrouped" groups when they carry
// nothing, so parsed output lists only what the source declared.
func pruneImplicit(inv *Inventory) {
	for _, n := range []string{GroupAll, GroupUngrouped} {
		if g := inv.Groups[n]; g != nil && len(g.Vars) == 0 && len(g.Hosts) == 0 && len(g.Children) == 0 {
			delete(inv.Groups, n)
		}
	}
}
