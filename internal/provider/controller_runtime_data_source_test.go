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

// image: the engine's own view of an image, through the inspectImage seam.
func TestAccControllerRuntime_image(t *testing.T) {
	const loopbackReason = "the Docker Engine could not reach the registry for 127.0.0.1:59007/x:1: connection refused\n\nHint: example hint"
	const unsupportedReason = "Podman does not support the registry check for podman.example/x:1, so whether the registry is reachable is unknown"
	var asked []string
	withRunDeps(t, func(d *runDeps) {
		d.goos = "linux"
		d.inspectImage = func(_ context.Context, host, ref string) (container.ImageStatus, error) {
			asked = append(asked, ref)
			switch ref {
			case "present.example/x:1":
				return container.ImageStatus{Present: true}, nil
			case "answers.example/x:1":
				return container.ImageStatus{RegistryChecked: true, RegistryReachable: true}, nil
			case "127.0.0.1:59007/x:1":
				return container.ImageStatus{RegistryChecked: true, Reason: loopbackReason}, nil
			case "podman.example/x:1":
				return container.ImageStatus{RegistryChecked: true, RegistryUnsupported: true, Reason: unsupportedReason}, nil
			}
			return container.ImageStatus{}, errors.New("engine says no")
		}
		d.probeEngine = func(_ context.Context, host string) (container.EngineInfo, error) {
			os := "linux"
			if host == "tcp://windows:1" {
				os = "windows"
			}
			return container.EngineInfo{Version: "29.5.3", APIVersion: "1.54", OS: os}, nil
		}
	})
	attr := resource.TestCheckResourceAttr
	noAttr := resource.TestCheckNoResourceAttr
	const cfg = `
data "ansible_controller_runtime" "no_image" { execution_target = "container" }
data "ansible_controller_runtime" "present" {
  execution_target = "container"
  image            = "present.example/x:1"
}
data "ansible_controller_runtime" "answers" {
  execution_target = "container"
  image            = "answers.example/x:1"
}
data "ansible_controller_runtime" "loopback" {
  execution_target = "container"
  image            = "127.0.0.1:59007/x:1"
}
data "ansible_controller_runtime" "unsupported" {
  execution_target = "container"
  image            = "podman.example/x:1"
}
data "ansible_controller_runtime" "engine_error" {
  execution_target = "container"
  image            = "broken.example/x:1"
}
data "ansible_controller_runtime" "windows" {
  execution_target = "container"
  engine_host      = "tcp://windows:1"
  image            = "never-asked.example/x:1"
}
data "ansible_controller_runtime" "receptor" {
  execution_target = "receptor"
  image            = "ignored.example/x:1"
}
`
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: cfg,
		Check: resource.ComposeAggregateTestCheckFunc(
			noAttr("data.ansible_controller_runtime.no_image", "image_present"),
			noAttr("data.ansible_controller_runtime.no_image", "registry_reachable"),

			attr("data.ansible_controller_runtime.present", "valid", "true"),
			attr("data.ansible_controller_runtime.present", "image_present", "true"),
			noAttr("data.ansible_controller_runtime.present", "registry_reachable"),
			attr("data.ansible_controller_runtime.present", "reason", ""),

			attr("data.ansible_controller_runtime.answers", "image_present", "false"),
			attr("data.ansible_controller_runtime.answers", "registry_reachable", "true"),
			attr("data.ansible_controller_runtime.answers", "reason", ""),

			attr("data.ansible_controller_runtime.loopback", "valid", "true"),
			attr("data.ansible_controller_runtime.loopback", "image_present", "false"),
			attr("data.ansible_controller_runtime.loopback", "registry_reachable", "false"),
			attr("data.ansible_controller_runtime.loopback", "reason", loopbackReason),

			// An engine that cannot do the check: unknown (null), never true or false; the reason says so.
			attr("data.ansible_controller_runtime.unsupported", "valid", "true"),
			attr("data.ansible_controller_runtime.unsupported", "image_present", "false"),
			noAttr("data.ansible_controller_runtime.unsupported", "registry_reachable"),
			attr("data.ansible_controller_runtime.unsupported", "reason", unsupportedReason),

			attr("data.ansible_controller_runtime.engine_error", "valid", "true"),
			noAttr("data.ansible_controller_runtime.engine_error", "image_present"),
			noAttr("data.ansible_controller_runtime.engine_error", "registry_reachable"),
			resource.TestMatchResourceAttr("data.ansible_controller_runtime.engine_error", "reason", regexp.MustCompile(`^cannot ask the Docker Engine about image broken.example/x:1: engine says no$`)),

			attr("data.ansible_controller_runtime.windows", "valid", "false"),
			noAttr("data.ansible_controller_runtime.windows", "image_present"),

			attr("data.ansible_controller_runtime.receptor", "valid", "false"),
			noAttr("data.ansible_controller_runtime.receptor", "image_present"),
		),
	}))
	for _, ref := range asked {
		if ref == "never-asked.example/x:1" || ref == "ignored.example/x:1" {
			t.Errorf("the engine was asked about %s, which the target or the engine rules out", ref)
		}
	}
}
