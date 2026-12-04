package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec/container"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec/receptor"
)

// A data source has no import, so this test covers the read (state after apply, a refresh that
// leaves the plan empty) and the plan-time rejections.
func TestAccControllerRuntime_reads(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var lineage bool
	withRunDeps(t, func(d *runDeps) {
		d.goos = "linux"
		d.probeEngine = func(_ context.Context, host string) (container.EngineInfo, error) {
			if host == "tcp://down:1" {
				return container.EngineInfo{}, errors.New("connection refused")
			}
			return container.EngineInfo{Version: "29.5.3", APIVersion: "1.54", OS: "linux", Arch: "amd64"}, nil
		}
		d.localPlugin = func(_ context.Context, runnerPath string) (bool, error) {
			if runnerPath != hclPath(self) {
				return false, fmt.Errorf("runner_path %q was not passed through", runnerPath)
			}
			return lineage, nil
		}
	})
	attr := resource.TestCheckResourceAttr
	noAttr := resource.TestCheckNoResourceAttr
	const cfg = `
data "ansible_controller_runtime" "container" { execution_target = "container" }
data "ansible_controller_runtime" "down" {
  execution_target = "container"
  engine_host      = "tcp://down:1"
}
data "ansible_controller_runtime" "local" {
  execution_target = "local"
  runner_path      = %q
}
data "ansible_controller_runtime" "missing" {
  execution_target = "local"
  runner_path      = "no-such-ansible-runner-binary"
}
data "ansible_controller_runtime" "receptor" { execution_target = "receptor" }
`
	lineage = true
	config := fmt.Sprintf(cfg, hclPath(self))
	resource.UnitTest(t, runTestCase(
		resource.TestStep{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				attr("data.ansible_controller_runtime.container", "valid", "true"),
				attr("data.ansible_controller_runtime.container", "reason", ""),
				attr("data.ansible_controller_runtime.container", "os", "linux"),
				attr("data.ansible_controller_runtime.container", "arch", runtime.GOARCH),
				attr("data.ansible_controller_runtime.container", "engine_version", "29.5.3"),
				attr("data.ansible_controller_runtime.container", "engine_api_version", "1.54"),
				attr("data.ansible_controller_runtime.container", "engine_os", "linux"),
				noAttr("data.ansible_controller_runtime.container", "lineage_plugin"),

				attr("data.ansible_controller_runtime.down", "valid", "false"),
				resource.TestMatchResourceAttr("data.ansible_controller_runtime.down", "reason", regexp.MustCompile(`^cannot reach the Docker Engine: connection refused$`)),
				noAttr("data.ansible_controller_runtime.down", "engine_version"),
				noAttr("data.ansible_controller_runtime.down", "engine_api_version"),
				noAttr("data.ansible_controller_runtime.down", "engine_os"),

				attr("data.ansible_controller_runtime.local", "valid", "true"),
				attr("data.ansible_controller_runtime.local", "reason", ""),
				attr("data.ansible_controller_runtime.local", "lineage_plugin", "true"),
				noAttr("data.ansible_controller_runtime.local", "engine_version"),

				attr("data.ansible_controller_runtime.missing", "valid", "false"),
				resource.TestMatchResourceAttr("data.ansible_controller_runtime.missing", "reason", regexp.MustCompile(`^no-such-ansible-runner-binary not found:`)),
				noAttr("data.ansible_controller_runtime.missing", "lineage_plugin"),

				attr("data.ansible_controller_runtime.receptor", "valid", "false"),
				attr("data.ansible_controller_runtime.receptor", "reason", receptor.NotSupportedMessage),
			),
		},
		// Read back: a second run reads the same values and plans nothing.
		resource.TestStep{Config: config, PlanOnly: true},
	))
}

func TestAccControllerRuntime_requireValid(t *testing.T) {
	withRunDeps(t, func(d *runDeps) {
		d.probeEngine = func(context.Context, string) (container.EngineInfo, error) {
			return container.EngineInfo{Version: "29.0.0", APIVersion: "1.54", OS: "windows"}, nil
		}
	})
	resource.UnitTest(t, runTestCase(
		resource.TestStep{
			Config: `
data "ansible_controller_runtime" "c" {
  execution_target = "container"
  require_valid    = true
}`,
			ExpectError: regexp.MustCompile(`(?s)Execution target not usable.*runs windows containers`),
		},
		// Without require_valid the same engine is reported, not rejected.
		resource.TestStep{
			Config: `data "ansible_controller_runtime" "c" { execution_target = "container" }`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.ansible_controller_runtime.c", "valid", "false"),
				resource.TestCheckResourceAttr("data.ansible_controller_runtime.c", "engine_os", "windows"),
				resource.TestCheckResourceAttr("data.ansible_controller_runtime.c", "engine_version", "29.0.0"),
			),
		},
	))
}

func TestAccControllerRuntime_planRejections(t *testing.T) {
	for name, tc := range map[string]struct{ cfg, want string }{
		"unknown target": {`data "ansible_controller_runtime" "x" { execution_target = "ssh" }`,
			`(?s)Invalid execution_target.*container, local or receptor; got "ssh"`},
		"empty target": {`data "ansible_controller_runtime" "x" { execution_target = "" }`,
			`(?s)Invalid execution_target.*got ""`},
		"missing target": {`data "ansible_controller_runtime" "x" {}`,
			`(?s)execution_target.*required`},
	} {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, runTestCase(resource.TestStep{
				Config:      tc.cfg,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(tc.want),
			}))
		})
	}
}
