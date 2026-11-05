// Package inventory holds the provider's in-memory Ansible inventory model,
// static INI and YAML inventory parsers, connection-variable rendering and the
// canonical YAML rendering consumed by ansible_playbook_run.
//
// The package does not import terraform-plugin-framework; conversion between
// Terraform values and the plain Go values used here (string, bool, int64,
// float64, []any, map[string]any, nil) lives in internal/provider.
package inventory

import (
	"fmt"
	"maps"
	"slices"
	"sort"
)

// Reserved group names with special meaning in Ansible.
const (
	GroupAll       = "all"
	GroupUngrouped = "ungrouped"
)

// Host is one inventory host.
type Host struct {
	Name string
	Vars map[string]any
}

// Group is one inventory group. Hosts and Children are direct members only.
type Group struct {
	Name     string
	Vars     map[string]any
	Hosts    []string
	Children []string
}

// Inventory is an Ansible inventory: hosts, groups and the edges between
// them. Use New to construct one.
type Inventory struct {
	Hosts  map[string]*Host
	Groups map[string]*Group
}

// New returns an empty inventory.
func New() *Inventory {
	return &Inventory{Hosts: map[string]*Host{}, Groups: map[string]*Group{}}
}

// Host returns (creating if needed) the named host.
func (inv *Inventory) Host(name string) *Host {
	h, ok := inv.Hosts[name]
	if !ok {
		h = &Host{Name: name, Vars: map[string]any{}}
		inv.Hosts[name] = h
	}
	return h
}

// Group returns (creating if needed) the named group.
func (inv *Inventory) Group(name string) *Group {
	g, ok := inv.Groups[name]
	if !ok {
		g = &Group{Name: name, Vars: map[string]any{}}
		inv.Groups[name] = g
	}
	return g
}

// AddHostToGroup adds host to group (both created if needed). Idempotent.
func (inv *Inventory) AddHostToGroup(host, group string) {
	inv.Host(host)
	g := inv.Group(group)
	if !slices.Contains(g.Hosts, host) {
		g.Hosts = append(g.Hosts, host)
	}
}

// AddChild makes child a child group of parent (both created if needed).
func (inv *Inventory) AddChild(parent, child string) error {
	if parent == child {
		return fmt.Errorf("group %q cannot be a child of itself", parent)
	}
	if child == GroupAll {
		return fmt.Errorf("group %q cannot be a child of %q", GroupAll, parent)
	}
	inv.Group(child)
	g := inv.Group(parent)
	if !slices.Contains(g.Children, child) {
		g.Children = append(g.Children, child)
	}
	return nil
}

// HostGroups returns the sorted direct groups of host.
func (inv *Inventory) HostGroups(host string) []string {
	var out []string
	for name, g := range inv.Groups {
		if slices.Contains(g.Hosts, host) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// Merge folds other into inv. Variables are merged key by key; other wins on
// conflicting keys. Membership edges are unioned.
func (inv *Inventory) Merge(other *Inventory) error {
	for _, name := range sortedKeys(other.Hosts) {
		maps.Copy(inv.Host(name).Vars, other.Hosts[name].Vars)
	}
	for _, name := range sortedKeys(other.Groups) {
		og := other.Groups[name]
		maps.Copy(inv.Group(name).Vars, og.Vars)
		for _, h := range og.Hosts {
			inv.AddHostToGroup(h, name)
		}
		for _, c := range og.Children {
			if err := inv.AddChild(name, c); err != nil {
				return err
			}
		}
	}
	return nil
}

// Validate checks the child graph for cycles.
func (inv *Inventory) Validate() error {
	const (
		unvisited = iota
		visiting
		done
	)
	state := map[string]int{}
	var visit func(string, []string) error
	visit = func(n string, path []string) error {
		switch state[n] {
		case visiting:
			return fmt.Errorf("group children form a cycle: %v", append(path, n))
		case done:
			return nil
		}
		state[n] = visiting
		if g := inv.Groups[n]; g != nil {
			for _, c := range g.Children {
				if err := visit(c, append(path, n)); err != nil {
					return err
				}
			}
		}
		state[n] = done
		return nil
	}
	for _, n := range sortedKeys(inv.Groups) {
		if err := visit(n, nil); err != nil {
			return err
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedCopy(s []string) []string {
	out := slices.Clone(s)
	sort.Strings(out)
	return out
}
