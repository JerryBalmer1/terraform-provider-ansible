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
