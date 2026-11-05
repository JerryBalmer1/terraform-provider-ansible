package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/inventory"
)

var anyError = regexp.MustCompile(`.`)

// hclPath renders a filesystem path for HCL on any OS.
func hclPath(p string) string { return filepath.ToSlash(p) }

const fullInventoryConfig = `
resource "ansible_group" "prod" {
  name      = "prod"
  children  = ["web", "db"]
  variables = { env = "prod" }
}

resource "ansible_host" "web" {
  count     = 2
  name      = "web0${count.index + 1}"
  groups    = ["web"]
  variables = { http_port = 8080 }
}

resource "ansible_host" "db" {
  name       = "db01"
  connection_options = { host = "10.0.0.5", port = 2222 }
}

resource "ansible_group_membership" "db" {
  group = "db"
  hosts = [ansible_host.db.name, "db-external"]
}

resource "ansible_inventory" "test" {
  hosts             = concat(ansible_host.web, [ansible_host.db])
  groups            = [ansible_group.prod]
  group_memberships = [ansible_group_membership.db]
  variables         = { ntp = "pool.ntp.org" }
  sources = [{
    content = <<-EOT
      [legacy]
      old[1:2] ansible_user=root
    EOT
  }]
}
`

const fullInventoryRendered = `all:
  children:
    db:
      hosts:
        db-external: null
        db01: null
    legacy:
      hosts:
        old1: null
        old2: null
    prod:
      children:
        db: null
        web: null
      vars:
        env: prod
    web:
      hosts:
        web01: null
        web02: null
  hosts:
    db-external: null
    db01:
      ansible_connection: ssh
      ansible_host: "10.0.0.5"
      ansible_port: 2222
    old1:
      ansible_user: root
    old2:
      ansible_user: root
    web01:
      http_port: 8080
    web02:
      http_port: 8080
  vars:
    ntp: pool.ntp.org
`

func TestAccInventory_rendersEverything(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: fullInventoryConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					// Everything is known at plan time because id = name.
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue("ansible_inventory.test", tfjsonpath.New("rendered"), knownvalue.StringExact(fullInventoryRendered)),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("ansible_inventory.test", tfjsonpath.New("rendered"), knownvalue.StringExact(fullInventoryRendered)),
					statecheck.ExpectKnownValue("ansible_inventory.test", tfjsonpath.New("content_sha256"), knownvalue.StringExact(inventory.SHA256Hex(fullInventoryRendered))),
					statecheck.ExpectKnownValue("ansible_inventory.test", tfjsonpath.New("id"), knownvalue.StringExact("default")),
				},
			},
			{
				Config:             fullInventoryConfig,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
		},
	})
}

func TestAccInventory_sourceFileDriftIsPlanned(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hosts.ini")
	if err := os.WriteFile(src, []byte("[web]\nweb01\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf(`
resource "ansible_inventory" "test" {
  sources = [{ path = %q }]
}
`, hclPath(src))
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check:  resource.TestCheckResourceAttrWith("ansible_inventory.test", "rendered", contains("web01: null")),
			},
			{
				PreConfig: func() {
					if err := os.WriteFile(src, []byte("[web]\nweb01\nweb02\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				},
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("ansible_inventory.test", plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttrWith("ansible_inventory.test", "rendered", contains("web02: null")),
			},
		},
	})
}

func TestAccInventory_unknownInputsPlanUnknown(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{{
			Config: `
resource "terraform_data" "addr" {
  input = "10.1.1.1"
}

resource "ansible_host" "h" {
  name      = "h1"
  variables = { ip = terraform_data.addr.output }
}

resource "ansible_inventory" "test" {
  hosts = [ansible_host.h]
}
`,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectUnknownValue("ansible_inventory.test", tfjsonpath.New("rendered"))},
			},
			Check: resource.TestCheckResourceAttrWith("ansible_inventory.test", "rendered", contains(`ip: "10.1.1.1"`)),
		}},
	})
}

func TestAccInventory_errors(t *testing.T) {
	for name, cfg := range map[string]string{
		"duplicate host": `resource "ansible_inventory" "t" {
  hosts = ["a", { name = "a" }]
}`,
		"cycle": `resource "ansible_inventory" "t" {
  groups = [{ name = "a", children = ["b"] }, { name = "b", children = ["a"] }]
}`,
		"plugin source": `resource "ansible_inventory" "t" {
  sources = [{ content = "plugin: amazon.aws.aws_ec2\n" }]
}`,
		"both path and content": `resource "ansible_inventory" "t" {
  sources = [{ content = "a", path = "b" }]
}`,
		"membership as string": `resource "ansible_inventory" "t" {
  group_memberships = ["web"]
}`,
		"connection clash": `resource "ansible_inventory" "t" {
  hosts = [{ name = "a", variables = { ansible_port = 1 }, connection_options = { port = 2 } }]
}`,
	} {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6Factories,
				Steps:                    []resource.TestStep{{Config: cfg, ExpectError: anyError}},
			})
		})
	}
}

func contains(want string) resource.CheckResourceAttrWithFunc {
	return func(v string) error {
		if !strings.Contains(v, want) {
			return fmt.Errorf("value lacks %q:\n%s", want, v)
		}
		return nil
	}
}
