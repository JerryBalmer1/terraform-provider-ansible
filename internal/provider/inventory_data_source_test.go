package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const dataINI = `lonely

[web]
web[01:02] ansible_user=deploy http_port=8080

[prod:children]
web

[prod:vars]
env="prod"
`

func TestAccInventoryDataSource_iniFile(t *testing.T) {
	src := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(src, []byte(dataINI), 0o600); err != nil {
		t.Fatal(err)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
data "ansible_inventory" "test" {
  source = %q
}

output "web02_port" {
  value = data.ansible_inventory.test.hosts["web02"].variables.http_port
}
`, hclPath(src)),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.ansible_inventory.test", tfjsonpath.New("hosts").AtMapKey("web01").AtMapKey("groups"),
					knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("web")})),
				statecheck.ExpectKnownValue("data.ansible_inventory.test", tfjsonpath.New("hosts").AtMapKey("lonely").AtMapKey("groups"),
					knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("ungrouped")})),
				statecheck.ExpectKnownValue("data.ansible_inventory.test", tfjsonpath.New("groups").AtMapKey("prod").AtMapKey("children"),
					knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("web")})),
				statecheck.ExpectKnownValue("data.ansible_inventory.test", tfjsonpath.New("groups").AtMapKey("prod").AtMapKey("variables").AtMapKey("env"),
					knownvalue.StringExact("prod")),
				statecheck.ExpectKnownOutputValue("web02_port", knownvalue.Int64Exact(8080)),
			},
		}},
	})
}

func TestAccInventoryDataSource_yamlContent(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{{
			Config: `
data "ansible_inventory" "test" {
  content = yamlencode({
    all = {
      children = {
        db = { hosts = { "db[1:2]" = { ansible_port = 5432 } } }
      }
    }
  })
}
`,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.ansible_inventory.test", tfjsonpath.New("hosts").AtMapKey("db2").AtMapKey("variables").AtMapKey("ansible_port"),
					knownvalue.Int64Exact(5432)),
				statecheck.ExpectKnownValue("data.ansible_inventory.test", tfjsonpath.New("groups").AtMapKey("db").AtMapKey("hosts"),
					knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("db1"), knownvalue.StringExact("db2")})),
			},
		}},
	})
}

// The ansible/ansible v1.5.0 block form keeps working, and `json` keeps its
// top-level-groups shape.
func TestAccInventoryDataSource_upstreamBlocks(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{{
			Config: `
data "ansible_inventory" "test" {
  group {
    name = "web"
    vars = { tier = "frontend" }
    host {
      name               = "web01"
      ansible_host       = "10.0.0.1"
      ansible_port       = 22
      ansible_become     = false
      ansible_password   = "pw"
    }
    group {
      name = "canary"
      host {
        name = "web02"
      }
    }
  }
}
`,
			Check: resource.TestCheckResourceAttrWith("data.ansible_inventory.test", "json", func(v string) error {
				var got map[string]any
				if err := json.Unmarshal([]byte(v), &got); err != nil {
					return err
				}
				want := map[string]any{
					"web": map[string]any{
						"vars":  map[string]any{"tier": "frontend"},
						"hosts": map[string]any{"web01": map[string]any{"ansible_host": "10.0.0.1", "ansible_port": 22.0, "ansible_password": "pw"}},
						"children": map[string]any{
							"canary": map[string]any{"hosts": map[string]any{"web02": map[string]any{}}, "children": map[string]any{}},
						},
					},
				}
				if fmt.Sprint(got) != fmt.Sprint(want) {
					return fmt.Errorf("json = %s", v)
				}
				return nil
			}),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.ansible_inventory.test", tfjsonpath.New("groups").AtMapKey("web").AtMapKey("children"),
					knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("canary")})),
			},
		}},
	})
}

func TestAccInventoryDataSource_conflict(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{{
			Config: `
data "ansible_inventory" "test" {
  content = "a"
  source  = "b"
}
`,
			ExpectError: anyError,
		}},
	})
}
