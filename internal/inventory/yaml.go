package inventory

import (
	"fmt"
	"maps"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ParseYAML parses a static YAML (or JSON) inventory with the semantics of
// ansible's `yaml` inventory plugin:
//
//	<group>:
//	  hosts:    {<host pattern>: {vars} | null}
//	  vars:     {...}
//	  children: {<group>: <group definition> | null}
//
// It also accepts the JSON shape printed by `ansible-inventory --list` and
// dynamic inventory scripts: `hosts` and `children` as lists of names, a
// group given directly as a list of hosts, and `_meta.hostvars`.
//
// A document with a top-level `plugin` key is an inventory *plugin*
// configuration (dynamic inventory) and is rejected: the provider does not
// execute inventory plugins.
func ParseYAML(content string) (*Inventory, error) {
	var raw any
	if err := yaml.Unmarshal([]byte(content), &raw); err != nil {
		return nil, fmt.Errorf("parsing YAML inventory: %w", err)
	}
	if raw == nil {
		return New(), nil
	}
	top, ok := normalizeYAML(raw).(map[string]any)
	if !ok {
		return nil, fmt.Errorf("YAML inventory must be a mapping of group names, got %T", raw)
	}
	if _, ok := top["plugin"]; ok {
		return nil, fmt.Errorf("this is an inventory plugin configuration (has a top-level 'plugin' key), not a static inventory; dynamic inventory plugins are not supported")
	}
	inv := New()
	if meta, ok := top["_meta"].(map[string]any); ok {
		if hv, ok := meta["hostvars"].(map[string]any); ok {
			for _, h := range sortedKeys(hv) {
				if vars, ok := hv[h].(map[string]any); ok {
					maps.Copy(inv.Host(h).Vars, vars)
				} else {
					inv.Host(h)
				}
			}
		}
	}
	for _, name := range sortedKeys(top) {
		if name == "_meta" {
			continue
		}
		if err := parseYAMLGroup(inv, name, top[name]); err != nil {
			return nil, err
		}
	}
	return inv, inv.Validate()
}

func parseYAMLGroup(inv *Inventory, name string, data any) error {
	switch d := data.(type) {
	case nil:
		inv.Group(name)
		return nil
	case []any: // script format: group is a bare list of hosts
		inv.Group(name)
		return addYAMLHosts(inv, name, d)
	case map[string]any:
		inv.Group(name)
		for _, key := range sortedKeys(d) {
			v := d[key]
			if s, ok := v.(string); ok && key != "vars" {
				v = map[string]any{s: nil}
			}
			switch key {
			case "vars":
				switch vars := v.(type) {
				case nil:
				case map[string]any:
					maps.Copy(inv.Group(name).Vars, vars)
				default:
					return fmt.Errorf("invalid \"vars\" entry for %q group, requires a dictionary, found %T", name, v)
				}
			case "hosts":
				if err := addYAMLHosts(inv, name, v); err != nil {
					return err
				}
			case "children":
				switch cs := v.(type) {
				case nil:
				case []any:
					for _, c := range cs {
						cn, ok := c.(string)
						if !ok {
							return fmt.Errorf("group %q: child names must be strings", name)
						}
						if err := addChildIfNotAll(inv, name, cn); err != nil {
							return err
						}
					}
				case map[string]any:
					for _, cn := range sortedKeys(cs) {
						if err := parseYAMLGroup(inv, cn, cs[cn]); err != nil {
							return err
						}
						if err := addChildIfNotAll(inv, name, cn); err != nil {
							return err
						}
					}
				default:
					return fmt.Errorf("invalid \"children\" entry for %q group, requires a dictionary, found %T", name, v)
				}
			default:
				// ansible warns and skips unknown keys; so do we.
			}
		}
		return nil
	default:
		// ansible: "Skipping '<group>' as this is not a valid group definition".
		return nil
	}
}

// addChildIfNotAll records parent->child, ignoring edges from "all" since
// every group is implicitly a descendant of all.
func addChildIfNotAll(inv *Inventory, parent, child string) error {
	if parent == GroupAll {
		inv.Group(child)
		return nil
	}
	return inv.AddChild(parent, child)
}

func addYAMLHosts(inv *Inventory, group string, v any) error {
	add := func(pattern string, vars map[string]any) error {
		names, port, err := ExpandHostPattern(pattern)
		if err != nil {
			return fmt.Errorf("group %q: %w", group, err)
		}
		for _, n := range names {
			h := inv.Host(n)
			maps.Copy(h.Vars, vars)
			if port != 0 {
				h.Vars["ansible_port"] = int64(port)
			}
			if group != GroupAll {
				inv.AddHostToGroup(n, group)
			}
		}
		return nil
	}
	switch hs := v.(type) {
	case nil:
		return nil
	case []any:
		for _, h := range hs {
			s, ok := h.(string)
			if !ok {
				return fmt.Errorf("group %q: host names must be strings, got %T", group, h)
			}
			if err := add(s, nil); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		for _, p := range sortedKeys(hs) {
			var vars map[string]any
			switch hv := hs[p].(type) {
			case nil:
			case map[string]any:
				vars = hv
			default:
				return fmt.Errorf("group %q host %q: host variables must be a mapping, got %T", group, p, hs[p])
			}
			if err := add(p, vars); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("invalid \"hosts\" entry for %q group, requires a dictionary, found %T", group, v)
	}
}

// normalizeYAML converts yaml.v3 output into the package's value model:
// map[string]any, []any, string, bool, int64, float64, nil.
func normalizeYAML(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = normalizeYAML(e)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[fmt.Sprint(k)] = normalizeYAML(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = normalizeYAML(e)
		}
		return out
	case int:
		return int64(x)
	case uint64:
		if x <= 1<<63-1 {
			return int64(x)
		}
		return float64(x)
	case float32:
		return float64(x)
	case time.Time:
		return x.Format(time.RFC3339Nano)
	default:
		return v
	}
}

// ParseYAMLValue decodes a YAML (or JSON) document into the package's value
// model. Used to expose decrypted vault content as structured data.
func ParseYAMLValue(content string) (any, error) {
	var raw any
	if err := yaml.Unmarshal([]byte(content), &raw); err != nil {
		return nil, err
	}
	return normalizeYAML(raw), nil
}

// Format names accepted by Parse.
const (
	FormatAuto = "auto"
	FormatINI  = "ini"
	FormatYAML = "yaml"
	FormatJSON = "json"
)

// Formats lists the accepted format names.
var Formats = []string{FormatAuto, FormatINI, FormatYAML, FormatJSON}

// Parse parses a static inventory. With format "" or "auto" it uses YAML
// when the content decodes as a YAML mapping (JSON included) and INI
// otherwise, which is what ansible's plugin chain ends up doing for static
// files.
func Parse(content, format string) (*Inventory, error) {
	switch strings.ToLower(format) {
	case FormatINI:
		return ParseINI(content)
	case FormatYAML, FormatJSON:
		return ParseYAML(content)
	case "", FormatAuto:
		var raw any
		if err := yaml.Unmarshal([]byte(content), &raw); err == nil {
			if _, ok := raw.(map[string]any); ok {
				return ParseYAML(content)
			}
			if raw == nil && strings.TrimSpace(stripComments(content)) == "" {
				return New(), nil
			}
		}
		return ParseINI(content)
	default:
		return nil, fmt.Errorf("unknown inventory format %q (want one of %s)", format, strings.Join(Formats, ", "))
	}
}

func stripComments(s string) string {
	var b strings.Builder
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if t == "" || t[0] == '#' || t[0] == ';' {
			continue
		}
		b.WriteString(t)
	}
	return b.String()
}

// SortedHostNames returns host names in sorted order.
func (inv *Inventory) SortedHostNames() []string { return sortedKeys(inv.Hosts) }

// SortedGroupNames returns group names in sorted order.
func (inv *Inventory) SortedGroupNames() []string { return sortedKeys(inv.Groups) }

// SortedMembers returns a group's direct hosts and children, sorted.
func (g *Group) SortedMembers() (hosts, children []string) {
	return sortedCopy(g.Hosts), sortedCopy(g.Children)
}
