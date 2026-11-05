package inventory

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Tree returns the inventory in Ansible's YAML-inventory structure:
//
//	all:
//	  vars: {...}                 # variables of group "all" (omitted if empty)
//	  hosts:                      # every host, with ALL of its variables
//	    <host>: {...} | null
//	  children:                   # every group except "all", flat
//	    <group>:
//	      vars: {...}             # omitted if empty
//	      hosts: {<host>: null}   # direct members; omitted if empty
//	      children: {<g>: null}   # direct child groups; omitted if empty
//
// Host variables appear only under all.hosts; group entries reference hosts
// by name with a null value. Every group is listed directly under
// all.children (a group with parents is listed there too, which Ansible
// accepts: group depth is the longest path from all, so precedence is
// unchanged). Keys of `all` itself are omitted when empty.
func (inv *Inventory) Tree() map[string]any {
	all := map[string]any{}
	if g := inv.Groups[GroupAll]; g != nil && len(g.Vars) > 0 {
		all["vars"] = g.Vars
	}
	if len(inv.Hosts) > 0 {
		hosts := map[string]any{}
		for name, h := range inv.Hosts {
			if len(h.Vars) > 0 {
				hosts[name] = h.Vars
			} else {
				hosts[name] = nil
			}
		}
		all["hosts"] = hosts
	}
	children := map[string]any{}
	for name, g := range inv.Groups {
		if name == GroupAll {
			continue
		}
		node := map[string]any{}
		if len(g.Vars) > 0 {
			node["vars"] = g.Vars
		}
		if len(g.Hosts) > 0 {
			hs := map[string]any{}
			for _, h := range g.Hosts {
				hs[h] = nil
			}
			node["hosts"] = hs
		}
		if len(g.Children) > 0 {
			cs := map[string]any{}
			for _, c := range g.Children {
				cs[c] = nil
			}
			node["children"] = cs
		}
		children[name] = node
	}
	if len(children) > 0 {
		all["children"] = children
	}
	return map[string]any{GroupAll: all}
}

// RenderYAML renders Tree() as deterministic YAML (sorted keys, two-space
// indent). Strings are emitted plain only when PyYAML (YAML 1.1, which
// Ansible uses) is guaranteed to read them back as the same string;
// everything else is double-quoted.
func (inv *Inventory) RenderYAML() (string, error) {
	if err := inv.Validate(); err != nil {
		return "", err
	}
	node, err := toNode(inv.Tree())
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(node); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// RenderJSON renders Tree() as compact JSON with sorted keys.
func (inv *Inventory) RenderJSON() (string, error) {
	if err := inv.Validate(); err != nil {
		return "", err
	}
	b, err := json.Marshal(inv.Tree())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// SHA256Hex returns the lowercase hex SHA-256 of s.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

var (
	plainSafe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_./-]*$`)
	// YAML 1.1 (PyYAML) plain scalars that are not strings.
	yaml11Special = map[string]bool{
		"y": true, "yes": true, "n": true, "no": true, "true": true, "false": true,
		"on": true, "off": true, "null": true, "nan": true, "inf": true,
	}
)

func scalarString(s string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
	if !plainSafe.MatchString(s) || yaml11Special[strings.ToLower(s)] {
		n.Style = yaml.DoubleQuotedStyle
	}
	return n
}

func toNode(v any) (*yaml.Node, error) {
	switch x := v.(type) {
	case nil:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}, nil
	case string:
		return scalarString(x), nil
	case bool:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(x)}, nil
	case int:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(x)}, nil
	case int64:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatInt(x, 10)}, nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, fmt.Errorf("cannot render non-finite number %v", x)
		}
		s := strconv.FormatFloat(x, 'f', -1, 64)
		if !strings.Contains(s, ".") {
			s += ".0"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: s}, nil
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, e := range x {
			c, err := toNode(e)
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, c)
		}
		if len(x) == 0 {
			n.Style = yaml.FlowStyle
		}
		return n, nil
	case []string:
		a := make([]any, len(x))
		for i, s := range x {
			a[i] = s
		}
		return toNode(a)
	case map[string]any:
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			c, err := toNode(x[k])
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, scalarString(k), c)
		}
		if len(x) == 0 {
			n.Style = yaml.FlowStyle
		}
		return n, nil
	default:
		return nil, fmt.Errorf("cannot render value of type %T", v)
	}
}
