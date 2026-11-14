package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccPlaybookRunE2EContainer runs a real playbook end to end: real stream
// codec, Docker Engine, `ansible-runner worker` in an EE image, lineage
// plugin, then data "ansible_run" on the next plan.
//
// Needs ANSIBLE_E2E_IMAGE: an image with ansible-core, ansible-runner 2.4.x
// and the lineage plugin installed, and a writable /runner. Step 1 runs the
// playbook; step 2 re-plans the same config, so the data source (read at
// plan time, before actions) now sees the run.
func TestAccPlaybookRunE2EContainer(t *testing.T) {
	image := os.Getenv("ANSIBLE_E2E_IMAGE")
	if image == "" {
		t.Skip("set ANSIBLE_E2E_IMAGE to an EE image to run the end-to-end test")
	}
	const secret = "e2e-very-secret-value"
	content := t.TempDir()
	playbook := `- hosts: all
  gather_facts: false
  tasks:
    - name: greet
      ansible.builtin.debug:
        msg: "hello {{ inventory_hostname }} {{ app }}"
    - name: leak the secret on purpose
      ansible.builtin.debug:
        msg: "token={{ token }}"
    - name: change something
      ansible.builtin.command: "true"
    - name: host secret arrived through host_vars
      ansible.builtin.assert:
        that: host_token == "e2e-host-secret-value"
    - name: publish
      ansible.builtin.set_stats:
        data: { answer: 42 }
`
	if err := os.WriteFile(filepath.Join(content, "site.yml"), []byte(playbook), 0o644); err != nil {
		t.Fatal(err)
	}
	artifacts := t.TempDir()
	config := fmt.Sprintf(`
data "ansible_run" "r" {
  run_id        = "e2e-1"
  artifacts_dir = %q
  query         = "[.[] | select(.event == \"runner_on_ok\") | .event_data.host] | unique"
}
`, hclPath(artifacts)) + playbookRunConfig(fmt.Sprintf(`
    content       = %q
    playbook      = "site.yml"
    inventory     = "all:\n  hosts:\n    h1:\n      ansible_connection: local\n      ansible_python_interpreter: auto_silent\n"
    run_id        = "e2e-1"
    artifacts_dir = %q
    extra_vars        = { app = "web" }
    secret_extra_vars = { token = %q }
    timeouts = { job = "10m" }
    host_secrets = { h1 = { host_token = "e2e-host-secret-value" } }
    target = { container = { image = %q } }
`, hclPath(content), hclPath(artifacts), secret, image))

	resource.UnitTest(t, runTestCase(
		resource.TestStep{
			Config: config,
			Check: func(*terraform.State) error {
				dir := filepath.Join(artifacts, "e2e-1")
				b, err := os.ReadFile(filepath.Join(dir, "lineage.json"))
				if err != nil {
					return err
				}
				if !strings.Contains(string(b), `"status": "successful"`) && !strings.Contains(string(b), `"status":"successful"`) {
					return fmt.Errorf("lineage: %s", b)
				}
				if _, err := os.Stat(filepath.Join(dir, "command")); err == nil {
					return fmt.Errorf("command artifact (worker env) was kept")
				}
				return filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
					if err != nil || d.IsDir() {
						return err
					}
					data, _ := os.ReadFile(p)
					if strings.Contains(string(data), secret) || strings.Contains(string(data), "e2e-host-secret-value") {
						return fmt.Errorf("secret left in %s", p)
					}
					return nil
				})
			},
		},
		resource.TestStep{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.ansible_run.r", "found", "true"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "status", "successful"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "rc", "0"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "lineage_source", "plugin"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "changed_hosts.0", "h1"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "stats.h1.changed", "1"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "artifact_data", `{"answer":42}`),
				resource.TestCheckResourceAttr("data.ansible_run.r", "query_result", `[["h1"]]`),
			),
		},
	))
}
