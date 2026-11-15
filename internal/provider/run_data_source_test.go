package provider

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec/container"
)

// copyRunFixture copies ../lineage/testdata/<name> (real runner artifacts) to
// <root>/<runID>.
func copyRunFixture(t *testing.T, name, root, runID string) {
	t.Helper()
	src := filepath.Join("..", "lineage", "testdata", name)
	dst := filepath.Join(root, runID)
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRunDataSourceFromLineage(t *testing.T) {
	root := t.TempDir()
	copyRunFixture(t, "failed", root, "web-1")
	cfg := fmt.Sprintf(`
data "ansible_run" "r" {
  run_id        = "web-1"
  artifacts_dir = %q
  query         = "[.[] | select(.event == \"runner_on_failed\") | .event_data.host]"
}
`, hclPath(root))
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: cfg,
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr("data.ansible_run.r", "found", "true"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "status", "failed"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "rc", "2"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "playbook", "site.yml"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "lineage_source", "plugin"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "failed_hosts.#", "1"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "failed_hosts.0", "h2"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "changed_hosts.#", "2"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "unreachable_hosts.#", "0"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "stats.h2.failures", "1"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "stats.h1.ok", "3"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "artifact_data", `{"answer":84}`),
			resource.TestCheckResourceAttr("data.ansible_run.r", "query_result", `[["h2"]]`),
			resource.TestMatchResourceAttr("data.ansible_run.r", "lineage", regexp.MustCompile(`"run_id":"my-run".*`)),
			resource.TestMatchResourceAttr("data.ansible_run.r", "lineage", regexp.MustCompile(`"msg":"boom on h2"`)),
		),
	}))
}

func TestRunDataSourceFallbackAndDirOnly(t *testing.T) {
	root := t.TempDir()
	copyRunFixture(t, "ok", root, "run2")
	if err := os.Remove(filepath.Join(root, "run2", "lineage.json")); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf(`
data "ansible_run" "r" {
  artifacts_dir = %q
}
`, hclPath(filepath.Join(root, "run2")))
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: cfg,
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr("data.ansible_run.r", "found", "true"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "status", "successful"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "rc", "0"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "lineage_source", "artifacts"),
			resource.TestCheckResourceAttr("data.ansible_run.r", "stats.h1.changed", "1"),
			resource.TestCheckNoResourceAttr("data.ansible_run.r", "query_result"),
		),
	}))
}

func TestRunDataSourceMissingAndInvalid(t *testing.T) {
	cfg := fmt.Sprintf(`
data "ansible_run" "r" {
  run_id        = "never-ran"
  artifacts_dir = %q
}
`, hclPath(t.TempDir()))
	resource.UnitTest(t, runTestCase(
		resource.TestStep{
			Config: cfg,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.ansible_run.r", "found", "false"),
				resource.TestCheckNoResourceAttr("data.ansible_run.r", "status"),
			),
		},
	))
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config:      `data "ansible_run" "r" {}`,
		ExpectError: regexp.MustCompile(`Set run_id, artifacts_dir, or both`),
	}))
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: `
data "ansible_run" "r" {
  run_id = "x"
  query  = "[[["
}
`,
		ExpectError: regexp.MustCompile(`Invalid jq query`),
	}))
}

// runTreeFixture returns the absolute path of a run tree fixture; the data
// source only reads, so tests read it in place.
func runTreeFixture(t *testing.T, elem ...string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join(elem...))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// checkRunDir checks that the dir output names the same path as want.
func checkRunDir(name, want string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(name, "dir", func(got string) error {
		if filepath.Clean(got) != filepath.Clean(want) {
			return fmt.Errorf("dir = %s, want %s", got, want)
		}
		return nil
	})
}

// logRunOutputs logs the main outputs of each named data source, paths
// relative to base.
func logRunOutputs(t *testing.T, base string, names ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for _, n := range names {
			r, ok := s.RootModule().Resources[n]
			if !ok {
				return fmt.Errorf("%s not in state", n)
			}
			a := r.Primary.Attributes
			rel := func(p string) string {
				if p == "" {
					return "null"
				}
				if r, err := filepath.Rel(base, p); err == nil {
					return filepath.ToSlash(r)
				}
				return p
			}
			t.Logf("%s: found=%s dir=%s status=%q rc=%q playbook=%q lineage_source=%q event_stream=%s",
				n, a["found"], rel(a["dir"]), a["status"], a["rc"], a["playbook"], a["lineage_source"], rel(a["event_stream"]))
		}
		return nil
	}
}

// TestRunDataSourceRunTree reads runs of the lineage package's flat tree
// fixture (spawned/root lists children a and lost; a sits flat at spawned/a,
// lost has no artifacts) by run_id with root_run_id.
func TestRunDataSourceRunTree(t *testing.T) {
	fx := runTreeFixture(t, "..", "lineage", "testdata", "tree", "spawned")
	cfg := fmt.Sprintf(`
data "ansible_run" "root" {
  run_id        = "root"
  root_run_id   = "root"
  artifacts_dir = %[1]q
}
data "ansible_run" "root_plain" {
  run_id        = "root"
  artifacts_dir = %[1]q
}
data "ansible_run" "a" {
  run_id        = "a"
  root_run_id   = "root"
  artifacts_dir = %[1]q
  query         = "length"
}
data "ansible_run" "lost" {
  run_id        = "lost"
  root_run_id   = "root"
  artifacts_dir = %[1]q
}
data "ansible_run" "stranger" {
  run_id        = "stranger"
  root_run_id   = "root"
  artifacts_dir = %[1]q
}
`, hclPath(fx))
	same := func(attr string) resource.TestCheckFunc {
		return resource.TestCheckResourceAttrPair("data.ansible_run.root", attr, "data.ansible_run.root_plain", attr)
	}
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: cfg,
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr("data.ansible_run.root", "found", "true"),
			resource.TestCheckResourceAttr("data.ansible_run.root", "status", "successful"),
			resource.TestCheckResourceAttr("data.ansible_run.root", "playbook", "site.yml"),
			resource.TestCheckResourceAttr("data.ansible_run.root", "failed_hosts.0", "h2"),
			checkRunDir("data.ansible_run.root", filepath.Join(fx, "root")),
			same("found"), same("dir"), same("status"), same("rc"), same("playbook"), same("lineage"),
			same("stats.h1.ok"), same("lineage_source"),

			resource.TestCheckResourceAttr("data.ansible_run.a", "found", "true"),
			resource.TestCheckResourceAttr("data.ansible_run.a", "status", "running"),
			resource.TestCheckResourceAttr("data.ansible_run.a", "playbook", "child.yml"),
			resource.TestCheckResourceAttr("data.ansible_run.a", "lineage_source", "plugin"),
			resource.TestCheckResourceAttr("data.ansible_run.a", "query_result", "[0]"),
			resource.TestMatchResourceAttr("data.ansible_run.a", "lineage", regexp.MustCompile(`"run_id":"a"`)),
			checkRunDir("data.ansible_run.a", filepath.Join(fx, "a")),

			resource.TestCheckResourceAttr("data.ansible_run.lost", "found", "false"),
			resource.TestCheckNoResourceAttr("data.ansible_run.lost", "status"),
			checkRunDir("data.ansible_run.lost", filepath.Join(fx, "root", "lost")),

			resource.TestCheckResourceAttr("data.ansible_run.stranger", "found", "false"),
			resource.TestCheckNoResourceAttr("data.ansible_run.stranger", "status"),
			checkRunDir("data.ansible_run.stranger", filepath.Join(fx, "root", "stranger")),

			logRunOutputs(t, fx, "data.ansible_run.root", "data.ansible_run.a", "data.ansible_run.lost", "data.ansible_run.stranger"),
		),
	}))
}

// TestRunDataSourceRunTreeNested reads a three-level tree in the layout the
// spawn executor writes: every descendant directly under
// <artifacts_dir>/<root_run_id>/, whatever its depth.
func TestRunDataSourceRunTreeNested(t *testing.T) {
	fx := runTreeFixture(t, "testdata", "run", "spawned")
	cfg := fmt.Sprintf(`
data "ansible_run" "root" {
  run_id        = "root"
  root_run_id   = "root"
  artifacts_dir = %[1]q
}
data "ansible_run" "child" {
  run_id        = "child"
  root_run_id   = "root"
  artifacts_dir = %[1]q
}
data "ansible_run" "grandchild" {
  run_id        = "grandchild"
  root_run_id   = "root"
  artifacts_dir = %[1]q
}
data "ansible_run" "no_root" {
  run_id        = "child"
  root_run_id   = "absent"
  artifacts_dir = %[1]q
}
data "ansible_run" "no_root_self" {
  run_id        = "absent"
  root_run_id   = "absent"
  artifacts_dir = %[1]q
}
`, hclPath(fx))
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: cfg,
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr("data.ansible_run.root", "found", "true"),
			resource.TestCheckResourceAttr("data.ansible_run.root", "status", "successful"),
			resource.TestCheckResourceAttr("data.ansible_run.root", "rc", "0"),
			resource.TestCheckResourceAttr("data.ansible_run.root", "playbook", "site.yml"),
			checkRunDir("data.ansible_run.root", filepath.Join(fx, "root")),

			resource.TestCheckResourceAttr("data.ansible_run.child", "found", "true"),
			resource.TestCheckResourceAttr("data.ansible_run.child", "status", "successful"),
			resource.TestCheckResourceAttr("data.ansible_run.child", "playbook", "child.yml"),
			resource.TestCheckResourceAttr("data.ansible_run.child", "stats.h1.ok", "2"),
			checkRunDir("data.ansible_run.child", filepath.Join(fx, "root", "child")),

			resource.TestCheckResourceAttr("data.ansible_run.grandchild", "found", "true"),
			resource.TestCheckResourceAttr("data.ansible_run.grandchild", "status", "failed"),
			resource.TestCheckResourceAttr("data.ansible_run.grandchild", "rc", "2"),
			resource.TestCheckResourceAttr("data.ansible_run.grandchild", "playbook", "grandchild.yml"),
			resource.TestCheckResourceAttr("data.ansible_run.grandchild", "failed_hosts.0", "h1"),
			resource.TestMatchResourceAttr("data.ansible_run.grandchild", "lineage", regexp.MustCompile(`"msg":"canary failed"`)),
			checkRunDir("data.ansible_run.grandchild", filepath.Join(fx, "root", "grandchild")),

			resource.TestCheckResourceAttr("data.ansible_run.no_root", "found", "false"),
			checkRunDir("data.ansible_run.no_root", filepath.Join(fx, "absent", "child")),
			resource.TestCheckResourceAttr("data.ansible_run.no_root_self", "found", "false"),
			checkRunDir("data.ansible_run.no_root_self", filepath.Join(fx, "absent")),

			logRunOutputs(t, fx, "data.ansible_run.root", "data.ansible_run.child", "data.ansible_run.grandchild"),
		),
	}))
}

func TestRunDataSourceRunTreeErrors(t *testing.T) {
	// A run listed under itself is a cycle: the tree cannot be read.
	cyc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cyc, "root"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cyc, "root", "lineage.json"),
		[]byte(`{"run_id": "root", "status": "successful", "children": ["root"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: fmt.Sprintf(`
data "ansible_run" "r" {
  run_id        = "root"
  root_run_id   = "root"
  artifacts_dir = %q
}
`, hclPath(cyc)),
		ExpectError: regexp.MustCompile(`Cannot read the run tree`),
	}))
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: `
data "ansible_run" "r" {
  artifacts_dir = "x"
  root_run_id   = "root"
}
`,
		ExpectError: regexp.MustCompile(`root_run_id requires run_id`),
	}))
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: `
data "ansible_run" "r" {
  run_id      = "a"
  root_run_id = "../root"
}
`,
		ExpectError: regexp.MustCompile(`Invalid root_run_id`),
	}))
}

func TestControllerRuntime(t *testing.T) {
	withRunDeps(t, func(d *runDeps) {
		d.goos = "windows"
		d.probeEngine = func(_ context.Context, host string) (container.EngineInfo, error) {
			switch host {
			case "tcp://down:1":
				return container.EngineInfo{}, errors.New("connection refused")
			case "tcp://wincontainers:1":
				return container.EngineInfo{Version: "29.0.0", APIVersion: "1.54", OS: "windows"}, nil
			}
			return container.EngineInfo{Version: "29.5.3", APIVersion: "1.54", OS: "linux", Arch: "amd64"}, nil
		}
	})
	attr := resource.TestCheckResourceAttr
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: `
data "ansible_controller_runtime" "c"    { execution_target = "container" }
data "ansible_controller_runtime" "down" {
  execution_target = "container"
  engine_host      = "tcp://down:1"
}
data "ansible_controller_runtime" "win" {
  execution_target = "container"
  engine_host      = "tcp://wincontainers:1"
}
data "ansible_controller_runtime" "local"    { execution_target = "local" }
data "ansible_controller_runtime" "receptor" { execution_target = "receptor" }
`,
		Check: resource.ComposeAggregateTestCheckFunc(
			attr("data.ansible_controller_runtime.c", "valid", "true"),
			attr("data.ansible_controller_runtime.c", "os", "windows"),
			attr("data.ansible_controller_runtime.c", "engine_version", "29.5.3"),
			attr("data.ansible_controller_runtime.c", "engine_os", "linux"),
			attr("data.ansible_controller_runtime.c", "reason", ""),
			attr("data.ansible_controller_runtime.down", "valid", "false"),
			resource.TestMatchResourceAttr("data.ansible_controller_runtime.down", "reason", regexp.MustCompile(`cannot reach the Docker Engine`)),
			resource.TestCheckNoResourceAttr("data.ansible_controller_runtime.down", "engine_version"),
			attr("data.ansible_controller_runtime.win", "valid", "false"),
			attr("data.ansible_controller_runtime.local", "valid", "false"),
			resource.TestMatchResourceAttr("data.ansible_controller_runtime.local", "reason", regexp.MustCompile(`not supported on native Windows`)),
			attr("data.ansible_controller_runtime.receptor", "valid", "false"),
		),
	}))
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: `
data "ansible_controller_runtime" "local" {
  execution_target = "local"
  require_valid    = true
}`,
		ExpectError: regexp.MustCompile(`not supported on native Windows`),
	}))
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config:      `data "ansible_controller_runtime" "x" { execution_target = "ssh" }`,
		ExpectError: regexp.MustCompile(`Invalid execution_target`),
	}))
}
