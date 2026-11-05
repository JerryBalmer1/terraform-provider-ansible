package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

const hostBasicConfig = `
resource "ansible_host" "web" {
  name   = "web01"
  groups = ["web", "linux"]
  variables = {
    http_port = 8080
    tags      = ["a", "b"]
    nested    = { enabled = true }
  }
  connection_options = {
    type = "ssh"
    host = "10.0.0.1"
    user = "deploy"
  }
}

resource "ansible_inventory" "inv" {
  hosts = [ansible_host.web]
}
`

func TestAccHost_basicRenderAndImport(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: hostBasicConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ansible_host.web", "id", "web01"),
					resource.TestCheckResourceAttrWith("ansible_inventory.inv", "rendered", func(v string) error {
						for _, want := range []string{"ansible_connection: ssh", `ansible_host: "10.0.0.1"`, "ansible_user: deploy", "http_port: 8080", "web01: null"} {
							if !strings.Contains(v, want) {
								return fmt.Errorf("rendered lacks %q:\n%s", want, v)
							}
						}
						return nil
					}),
				),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity("ansible_host.web", map[string]knownvalue.Check{
						"inventory": knownvalue.Null(),
						"name":      knownvalue.StringExact("web01"),
					}),
					statecheck.ExpectKnownValue("ansible_host.web", tfjsonpath.New("variables").AtMapKey("nested").AtMapKey("enabled"), knownvalue.Bool(true)),
				},
			},
			{
				Config: hostBasicConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:                         "ansible_host.web",
				ImportState:                          true,
				ImportStateId:                        "web01",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
				ImportStateVerifyIgnore:              []string{"groups", "variables", "connection_options"},
			},
		},
	})
}

// TestAccHost_noSecretAttributes: ansible_host has no write-only secrets
// (they could never reach a run). A configuration that still sets one fails
// at validate time instead of silently not authenticating. Migration: move
// the value to the run's host_secrets.
func TestAccHost_noSecretAttributes(t *testing.T) {
	for _, attr := range []string{
		"password_wo", "password_wo_version",
		"private_key_wo", "private_key_wo_version",
		"become_password_wo", "become_password_wo_version",
	} {
		t.Run(attr, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6Factories,
				Steps: []resource.TestStep{{
					Config:      fmt.Sprintf("resource \"ansible_host\" \"h\" {\n  name = \"h1\"\n  %s = \"x\"\n}\n", attr),
					ExpectError: regexp.MustCompile(`Unsupported argument`),
				}},
			})
		})
	}
}

func TestAccHost_windowsDefaultsToPSRP(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{{
			Config: `
resource "ansible_host" "win" {
  name       = "win01"
  inventory  = "lab"
  connection_options = {
    windows         = true
    host            = "192.0.2.10"
    port            = 5986
    cert_validation = "ignore"
    protocol        = "https"
    auth            = "ntlm"
  }
}

resource "ansible_inventory" "inv" {
  name  = "lab"
  hosts = [ansible_host.win]
}
`,
			Check: resource.TestCheckResourceAttrWith("ansible_inventory.inv", "rendered", func(v string) error {
				for _, want := range []string{"ansible_connection: psrp", "ansible_port: 5986", "ansible_psrp_cert_validation: ignore", "ansible_psrp_protocol: https", "ansible_psrp_auth: ntlm"} {
					if !strings.Contains(v, want) {
						return fmt.Errorf("rendered lacks %q:\n%s", want, v)
					}
				}
				return nil
			}),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectIdentity("ansible_host.win", map[string]knownvalue.Check{
					"inventory": knownvalue.StringExact("lab"),
					"name":      knownvalue.StringExact("win01"),
				}),
				statecheck.ExpectIdentity("ansible_inventory.inv", map[string]knownvalue.Check{
					"name": knownvalue.StringExact("lab"),
				}),
			},
		}},
	})
}

func TestAccHost_invalidConnection(t *testing.T) {
	for name, body := range map[string]string{
		"transport on ssh": `name = "h1"
  connection_options = { type = "ssh", transport = "ntlm" }`,
		"clash": `name = "h1"
  connection_options = { host = "a" }
  variables  = { ansible_host = "b" }`,
		"bad type": `name = "h1"
  connection_options = { type = "telnet" }`,
		"variables list": `name = "h1"
  variables = ["a"]`,
		"empty name": `name = ""`,
	} {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6Factories,
				Steps: []resource.TestStep{{
					Config:      "resource \"ansible_host\" \"h\" {\n  " + body + "\n}\n",
					ExpectError: anyError,
				}},
			})
		})
	}
}

func TestAccGroup_basicAndImport(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "ansible_group" "prod" {
  name      = "prod"
  children  = ["web", "db"]
  variables = { env = "prod", replicas = 3 }
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ansible_group.prod", "id", "prod"),
					resource.TestCheckResourceAttr("ansible_group.prod", "children.#", "2"),
				),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity("ansible_group.prod", map[string]knownvalue.Check{
						"inventory": knownvalue.Null(),
						"name":      knownvalue.StringExact("prod"),
					}),
				},
			},
			{
				ResourceName:                         "ansible_group.prod",
				ImportState:                          true,
				ImportStateId:                        "prod",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
				ImportStateVerifyIgnore:              []string{"children", "variables"},
			},
		},
	})
}
