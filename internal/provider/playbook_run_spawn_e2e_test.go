package provider

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/lineage"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
	sdklineage "github.com/JerryBalmer1/terraform-provider-ansible/sdk/lineage"
)

// TestAccPlaybookRunE2ESpawn runs a root playbook that calls
// tfansible.harness.spawn for one child playbook, in a real EE container.
// The spawn module only returns a request; the provider starts the child
// after the root run finished. It checks that the root's events.jsonl has the
// spawn envelope, that the child's events.jsonl exists under the nested
// <artifacts_dir>/<root>/<child>/ directory, that sdk/lineage.Build over both
// streams gives root run > play > task > spawn > child run, and that the
// after-the-fact tree (lineage.ReadTree) agrees. A second step reads the
// child back with data "ansible_run" (run_id = child, root_run_id = root).
//
// Needs ANSIBLE_E2E_IMAGE: an image with the lineage plugin and the
// tfansible.harness collection installed (Invoke-Build EEImage).
func TestAccPlaybookRunE2ESpawn(t *testing.T) {
	image := os.Getenv("ANSIBLE_E2E_IMAGE")
	if image == "" {
		t.Skip("set ANSIBLE_E2E_IMAGE to an EE image to run the end-to-end test")
	}
	const rootID, childID = "e2e-spawn", "e2e-spawn-child"
	content := t.TempDir()
	files := map[string]string{
		"site.yml": `- hosts: all
  gather_facts: false
  tasks:
    - name: deploy
      ansible.builtin.debug:
        msg: "root {{ tfansible_run_id }}"
    - name: spawn the canary
      tfansible.harness.spawn:
        child_run_id: "{{ tfansible_run_id }}-child"
        playbook: child.yml
        extra_vars: { greeting: hello }
`,
		"child.yml": `- hosts: all
  gather_facts: false
  tasks:
    - name: canary
      ansible.builtin.assert:
        that:
          - greeting == "hello"
          - tfansible_parent_run_id == "e2e-spawn"
          - tfansible_depth | int == 1
          - tfansible_budget | int == 9
`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(content, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	artifacts := t.TempDir()
	// The data source reads at plan time, so it sees the child from the
	// second step on.
	config := fmt.Sprintf(`
data "ansible_run" "child" {
  run_id        = %q
  root_run_id   = %q
  artifacts_dir = %q
}
`, childID, rootID, hclPath(artifacts)) + playbookRunConfig(fmt.Sprintf(`
    content       = %q
    playbook      = "site.yml"
    inventory     = "all:\n  hosts:\n    h1:\n      ansible_connection: local\n      ansible_python_interpreter: auto_silent\n"
    run_id        = %q
    artifacts_dir = %q
    timeouts = { job = "10m" }
    target = { container = { image = %q } }
`, hclPath(content), rootID, hclPath(artifacts), image))

	start := time.Now()
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: config,
		Check: func(*terraform.State) error {
			t.Logf("root + child run took %s", time.Since(start).Round(time.Millisecond))
			rootDir := filepath.Join(artifacts, rootID)
			childDir := filepath.Join(rootDir, childID)
			rootStream := filepath.Join(rootDir, runEventStreamFile)
			childStream := filepath.Join(childDir, runEventStreamFile)
			rootEnvs, err := e2eReadEnvelopes(rootStream)
			if err != nil {
				return err
			}
			for _, e := range rootEnvs {
				if err := e.Validate(); err != nil {
					return fmt.Errorf("root stream: %w", err)
				}
			}
			spawnID := lineage.SpawnNodeID(rootID, childID)
			found := false
			for _, e := range rootEnvs {
				if e.Kind == event.KindSpawn && e.NodeID == spawnID && e.Status == event.StatusOK {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("root stream has no ok spawn envelope %q", spawnID)
			}
			childEnvs, err := e2eReadEnvelopes(childStream)
			if err != nil {
				return fmt.Errorf("child stream under the nested dir: %w", err)
			}
			for _, e := range childEnvs {
				if err := e.Validate(); err != nil {
					return fmt.Errorf("child stream: %w", err)
				}
			}

			live, err := sdklineage.Build(append(rootEnvs, childEnvs...))
			if err != nil {
				return fmt.Errorf("build over both streams: %w", err)
			}
			path := live.Path(childID)
			var kinds []string
			for _, n := range path {
				kinds = append(kinds, string(n.Kind))
			}
			if got := strings.Join(kinds, ">"); got != "run>play>task>spawn>run" {
				return fmt.Errorf("live path to %s is %s", childID, got)
			}
			if c := path[len(path)-1]; c.Status != event.StatusOK || path[0].ID != rootID || path[3].ID != spawnID {
				return fmt.Errorf("live path %v (child %s)", kinds, c.Status)
			}
			t.Logf("live tree:\n%s", outline(live))
			if err := live.Walk(func(n *sdklineage.Node, _ int, _ []*sdklineage.Node) error {
				if !n.Status.Terminal() {
					return fmt.Errorf("%s %q never ended", n.Kind, n.ID)
				}
				return nil
			}); err != nil {
				return err
			}

			tree, extras, err := lineage.ReadTree(artifacts, rootID)
			if err != nil {
				return fmt.Errorf("after-the-fact tree: %w", err)
			}
			if len(tree.Children) != 1 || tree.Children[0].Record.RunID != childID || tree.Children[0].Missing ||
				tree.Children[0].Record.Status != "successful" || tree.Children[0].Record.Depth != 1 || tree.Children[0].Record.Budget != 9 {
				return fmt.Errorf("after-the-fact tree children: %+v", tree.Children)
			}
			if p := tree.Node(extras).Path(childID); len(p) != 3 {
				return fmt.Errorf("after-the-fact path to %s has %d nodes, want run>spawn>run", childID, len(p))
			}
			return nil
		},
	}, resource.TestStep{
		Config: config,
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr("data.ansible_run.child", "found", "true"),
			resource.TestCheckResourceAttr("data.ansible_run.child", "status", "successful"),
			resource.TestCheckResourceAttr("data.ansible_run.child", "playbook", "child.yml"),
			resource.TestCheckResourceAttr("data.ansible_run.child", "lineage_source", "plugin"),
			resource.TestCheckResourceAttrWith("data.ansible_run.child", "dir", func(v string) error {
				if want := filepath.Join(artifacts, rootID, childID); filepath.Clean(v) != want {
					return fmt.Errorf("dir = %s, want %s", v, want)
				}
				return nil
			}),
			resource.TestCheckResourceAttrWith("data.ansible_run.child", "event_stream", func(v string) error {
				if want := filepath.Join(artifacts, rootID, childID, runEventStreamFile); filepath.Clean(v) != want {
					return fmt.Errorf("event_stream = %s, want %s", v, want)
				}
				return nil
			}),
		),
	}))
}

func e2eReadEnvelopes(path string) ([]event.Envelope, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []event.Envelope
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var e event.Envelope
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

// outline prints a tree one node per line, indented by depth.
func outline(root *sdklineage.Node) string {
	var b strings.Builder
	_ = root.Walk(func(n *sdklineage.Node, depth int, _ []*sdklineage.Node) error {
		name := n.Name
		if name == "" {
			name = n.ID
		}
		fmt.Fprintf(&b, "%s- %s %s (%s)\n", strings.Repeat("  ", depth), n.Kind, name, n.Status)
		return nil
	})
	return b.String()
}
