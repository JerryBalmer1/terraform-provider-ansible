package provider

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccEndToEndBuildRunReadBack is the build-pass-1 integration test. Every
// piece is real; nothing is faked:
//
//  1. resource ansible_execution_environment renders an EE build context
//     (UBI 9, Python 3.12, ansible-runner 2.4.3, the lineage plugin from
//     internal/lineage/plugin) into a temp dir;
//  2. the test builds it with plain `docker build` (build pass 1 only; the
//     Docker provider owns image builds later);
//  3. action ansible_playbook_run runs a localhost playbook through the Go
//     stream codec in a one-shot worker container from that image;
//  4. data ansible_run reads the result back on the next plan.
//
// Opt-in: ANSIBLE_ACC_E2E=1. Needs Docker and network access
// (registry.access.redhat.com, PyPI). Takes several minutes.
func TestAccEndToEndBuildRunReadBack(t *testing.T) {
	if os.Getenv("ANSIBLE_ACC_E2E") == "" {
		t.Skip("set ANSIBLE_ACC_E2E=1 to build an EE with docker and run a playbook in it")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatalf("docker CLI not found: %v", err)
	}

	root := t.TempDir()
	ctxDir := filepath.Join(root, "ee")
	content := filepath.Join(root, "content")
	artifacts := filepath.Join(root, "runs")
	if err := os.MkdirAll(content, 0o755); err != nil {
		t.Fatal(err)
	}
	playbook := `- hosts: all
  gather_facts: false
  tasks:
    - name: greet
      ansible.builtin.debug:
        msg: "hello {{ inventory_hostname }}"
    - name: change something
      ansible.builtin.command: "true"
    - name: publish
      ansible.builtin.set_stats:
        data: { answer: 42 }
`
	if err := os.WriteFile(filepath.Join(content, "site.yml"), []byte(playbook), 0o644); err != nil {
		t.Fatal(err)
	}

	const tag = "tfpa-acc-e2e:pass1"
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "-f", tag).Run() })

	ee := fmt.Sprintf(`
resource "ansible_execution_environment" "ee" {
  base_image     = "registry.access.redhat.com/ubi9/ubi:9.6"
  ansible_core   = "ansible-core==2.18.6"
  ansible_runner = "ansible-runner==2.4.3"
  python_interpreter = {
    package_system = "python3.12"
    python_path    = "/usr/bin/python3.12"
  }
  include_lineage_plugin = true
  context_path          = %q
}
`, hclPath(ctxDir))

	run := ee + fmt.Sprintf(`
data "ansible_run" "r" {
  run_id        = "acc-e2e"
  artifacts_dir = %q
}
`, hclPath(artifacts)) + playbookRunConfig(fmt.Sprintf(`
    content       = %q
    playbook      = "site.yml"
    inventory     = "all:\n  hosts:\n    h1:\n      ansible_connection: local\n      ansible_python_interpreter: auto_silent\n"
    run_id        = "acc-e2e"
    artifacts_dir = %q
    timeouts      = { job = "10m" }
    target        = { container = { image = %q } }
`, hclPath(content), hclPath(artifacts), tag))

	resource.Test(t, runTestCase(
		// 1+2: render the context, then build it.
		resource.TestStep{
			Config: ee,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("ansible_execution_environment.ee", "context_sha256"),
				func(*terraform.State) error {
					args := append(append([]string{"build"}, buildProgressArgs()...),
						"-f", filepath.Join(ctxDir, "Containerfile"), "-t", tag, ctxDir)
					out, err := exec.Command("docker", args...).CombinedOutput()
					if err != nil {
						return fmt.Errorf("docker build: %w\n%s", err, tail(out, 4000))
					}
					return nil
				},
			),
		},
		// 3: the action runs on terraform_data.trigger's after_create.
		resource.TestStep{
			Config: run,
			Check: func(*terraform.State) error {
				b, err := os.ReadFile(filepath.Join(artifacts, "acc-e2e", "lineage.json"))
				if err != nil {
					return fmt.Errorf("lineage.json after run: %w", err)
				}
				if !strings.Contains(string(b), "successful") {
					return fmt.Errorf("lineage: %s", b)
				}
				return nil
			},
		},
		// 4: the next plan reads the run back.
		resource.TestStep{
			Config: run,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.ansible_run.r", "found", "true"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "status", "successful"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "rc", "0"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "lineage_source", "plugin"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "changed_hosts.0", "h1"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "stats.h1.changed", "1"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "artifact_data", `{"answer":42}`),
			),
		},
	))
}

func tail(b []byte, n int) string {
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return string(b)
}
