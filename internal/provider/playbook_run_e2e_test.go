package provider

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
	sdklineage "github.com/JerryBalmer1/terraform-provider-ansible/sdk/lineage"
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
				stream := filepath.Join(dir, runEventStreamFile)
				if err := checkEventStream(stream, "e2e-1"); err != nil {
					return err
				}
				if b, err := os.ReadFile(stream); err == nil {
					lines := strings.SplitN(string(b), "\n", 6)
					t.Logf("%s (first lines):\n%s", stream, strings.Join(lines[:min(5, len(lines))], "\n"))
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
				resource.TestCheckResourceAttrWith("data.ansible_run.r", "event_stream", func(v string) error {
					if filepath.Base(v) != runEventStreamFile {
						return fmt.Errorf("event_stream = %q", v)
					}
					return nil
				}),
			),
		},
	))
}

// e2eSchemaBaseURL is the $id prefix of the committed schema/ files
// (sdk/internal/schemagen.BaseURL, which this module cannot import).
const e2eSchemaBaseURL = "https://raw.githubusercontent.com/JerryBalmer1/terraform-provider-ansible/main/schema/"

// checkEventStream validates every line of a run's events.jsonl against
// schema/event.envelope.schema.json and Envelope.Validate, then checks that
// sdk/lineage.Build folds the stream into a tree rooted at run runID with at
// least one play and task, all ended.
func checkEventStream(path, runID string) error {
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	files, err := filepath.Glob(filepath.Join("..", "..", "schema", "*.schema.json"))
	if err != nil {
		return fmt.Errorf("schema files: %w", err)
	}
	if len(files) == 0 {
		return errors.New("no schema files under ../../schema")
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		if err := c.AddResource(e2eSchemaBaseURL+filepath.Base(f), doc); err != nil {
			return err
		}
	}
	schema, err := c.Compile(e2eSchemaBaseURL + "event.envelope.schema.json")
	if err != nil {
		return err
	}

	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("event stream: %w", err)
	}
	var envs []event.Envelope
	var errs []error
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for line := 1; sc.Scan(); line++ {
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(sc.Bytes()))
		if err != nil {
			return fmt.Errorf("%s:%d: %w", path, line, err)
		}
		if err := schema.Validate(inst); err != nil {
			errs = append(errs, fmt.Errorf("%s:%d: schema: %w", path, line, err))
		}
		var e event.Envelope
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return fmt.Errorf("%s:%d: %w", path, line, err)
		}
		if err := e.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("%s:%d: %w", path, line, err))
		}
		envs = append(envs, e)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if len(envs) == 0 {
		return fmt.Errorf("%s is empty", path)
	}
	root, err := sdklineage.Build(envs)
	if err != nil {
		return err
	}
	if root.Kind != event.KindRun || root.ID != runID || root.Status != event.StatusOK {
		return fmt.Errorf("tree root is %s %q (%s), want run %q (ok)", root.Kind, root.ID, root.Status, runID)
	}
	counts := root.Count()
	if counts[event.KindPlay] == 0 || counts[event.KindTask] < 5 {
		return fmt.Errorf("tree counts %v, want a play and the playbook's 5 tasks", counts)
	}
	return root.Walk(func(n *sdklineage.Node, _ int, _ []*sdklineage.Node) error {
		if !n.Status.Terminal() {
			return fmt.Errorf("%s %q (%s) never ended", n.Kind, n.ID, n.Name)
		}
		return nil
	})
}
