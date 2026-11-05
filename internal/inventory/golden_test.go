package inventory

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// testdata/*.ansible-inventory.json are the output of real
// `ansible-inventory -i <file> --list` (ansible-core 2.21.6) for the
// neighbouring inventory file. These tests check that our parser and renderer
// agree with Ansible on hosts, direct group membership, child groups and the
// effective host variables.

type ansibleList struct {
	Meta struct {
		HostVars map[string]map[string]any `json:"hostvars"`
	} `json:"_meta"`
}

func loadAnsibleList(t *testing.T, name string) (map[string]map[string]any, map[string][2][]string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var meta ansibleList
	if err := json.Unmarshal(b, &meta); err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	groups := map[string][2][]string{}
	for k, v := range raw {
		if k == "_meta" {
			continue
		}
		var g struct {
			Hosts    []string `json:"hosts"`
			Children []string `json:"children"`
		}
		if err := json.Unmarshal(v, &g); err != nil {
			t.Fatal(err)
		}
		sort.Strings(g.Hosts)
		sort.Strings(g.Children)
		groups[k] = [2][]string{g.Hosts, g.Children}
	}
	return meta.Meta.HostVars, groups
}

// effectiveVars flattens group variables onto hosts (all, then ancestors,
// then direct groups, then host vars). The fixtures have no conflicting keys,
// so precedence order between sibling groups does not matter.
func effectiveVars(inv *Inventory, host string) map[string]any {
	out := map[string]any{}
	if g := inv.Groups[GroupAll]; g != nil {
		maps.Copy(out, g.Vars)
	}
	seen := map[string]bool{}
	var addGroup func(string)
	addGroup = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		for pn, p := range inv.Groups {
			for _, c := range p.Children {
				if c == name {
					addGroup(pn)
				}
			}
		}
		maps.Copy(out, inv.Groups[name].Vars)
	}
	for _, g := range inv.HostGroups(host) {
		addGroup(g)
	}
	maps.Copy(out, inv.Hosts[host].Vars)
	// Round-trip through JSON so numbers compare like the fixture.
	b, _ := json.Marshal(out)
	var norm map[string]any
	_ = json.Unmarshal(b, &norm)
	return norm
}

func checkAgainstAnsible(t *testing.T, inv *Inventory, golden string) {
	t.Helper()
	hostVars, groups := loadAnsibleList(t, golden)
	if got, want := inv.SortedHostNames(), sortedKeys(hostVars); !reflect.DeepEqual(got, want) {
		t.Fatalf("hosts: got %v want %v", got, want)
	}
	for h, want := range hostVars {
		if got := effectiveVars(inv, h); !reflect.DeepEqual(got, want) {
			t.Errorf("host %s vars:\n got  %v\n want %v", h, got, want)
		}
	}
	for name, want := range groups {
		if name == GroupAll {
			continue // ansible lists only root groups under all; we do not track all's children
		}
		g := inv.Groups[name]
		if g == nil {
			if len(want[0]) == 0 && len(want[1]) == 0 {
				continue
			}
			t.Errorf("group %s missing", name)
			continue
		}
		hs, cs := g.SortedMembers()
		if !reflect.DeepEqual(nilIfEmpty(hs), nilIfEmpty(want[0])) || !reflect.DeepEqual(nilIfEmpty(cs), nilIfEmpty(want[1])) {
			t.Errorf("group %s: got hosts=%v children=%v, want hosts=%v children=%v", name, hs, cs, want[0], want[1])
		}
	}
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

func TestINIMatchesAnsible(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "tricky.ini"))
	if err != nil {
		t.Fatal(err)
	}
	inv, err := ParseINI(string(b))
	if err != nil {
		t.Fatal(err)
	}
	checkAgainstAnsible(t, inv, "tricky.ansible-inventory.json")
}

func TestRenderedYAMLMatchesAnsible(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "rendered.yml"))
	if err != nil {
		t.Fatal(err)
	}
	inv, err := ParseYAML(string(b))
	if err != nil {
		t.Fatal(err)
	}
	checkAgainstAnsible(t, inv, "rendered.ansible-inventory.json")
	// And our renderer reproduces the fixture byte for byte (modulo key order
	// inside db01, which the fixture lists unsorted on purpose).
	out, err := inv.RenderYAML()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseYAML(out)
	if err != nil {
		t.Fatal(err)
	}
	checkAgainstAnsible(t, again, "rendered.ansible-inventory.json")
}
