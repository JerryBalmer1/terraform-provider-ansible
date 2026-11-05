package provider

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

const (
	testPassword       = "pw-NEVER-IN-STATE-1"
	testPasswordRotate = "pw-NEVER-IN-STATE-2"
	testBecomePassword = "become-NEVER-IN-STATE"
	testPrivateKey     = "-----BEGIN OPENSSH PRIVATE KEY-----NEVER-IN-STATE"
)

func hostSecretsConfig(password, version string) string {
	return fmt.Sprintf(`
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
  password_wo                = %[1]q
  password_wo_version        = %[2]q
  private_key_wo             = %[3]q
  private_key_wo_version     = "1"
  become_password_wo         = %[4]q
  become_password_wo_version = "1"
}

resource "ansible_inventory" "inv" {
  hosts = [ansible_host.web]
}
`, password, version, testPrivateKey, testBecomePassword)
}

// checkNoSecretsInState fails if any attribute of any resource in state
// contains one of the write-only test secrets.
func checkNoSecretsInState(secrets ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for _, m := range s.Modules {
			for addr, rs := range m.Resources {
				if rs.Primary == nil {
					continue
				}
				for k, v := range rs.Primary.Attributes {
					for _, secret := range secrets {
						if strings.Contains(v, secret) {
							return fmt.Errorf("%s.%s contains a write-only secret", addr, k)
						}
					}
				}
				for _, k := range []string{"password_wo", "private_key_wo", "become_password_wo"} {
					if v, ok := rs.Primary.Attributes[k]; ok && v != "" {
						return fmt.Errorf("%s.%s is %q in state, want null", addr, k, v)
					}
				}
			}
		}
		return nil
	}
}

func TestAccHost_writeOnlyNeverInState(t *testing.T) {
	secrets := []string{testPassword, testPasswordRotate, testBecomePassword, testPrivateKey}
	sameSHA := statecheck.CompareValue(compare.ValuesSame())
	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: hostSecretsConfig(testPassword, "1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkNoSecretsInState(secrets...),
					resource.TestCheckResourceAttr("ansible_host.web", "id", "web01"),
					resource.TestCheckResourceAttr("ansible_host.web", "password_wo_version", "1"),
					resource.TestCheckNoResourceAttr("ansible_host.web", "password_wo"),
					resource.TestCheckResourceAttrWith("ansible_inventory.inv", "rendered", func(v string) error {
						for _, want := range []string{"ansible_connection: ssh", `ansible_host: "10.0.0.1"`, "ansible_user: deploy", "http_port: 8080", "web01: null"} {
							if !strings.Contains(v, want) {
								return fmt.Errorf("rendered lacks %q:\n%s", want, v)
							}
						}
						if strings.Contains(v, "ansible_password") || strings.Contains(v, "become_password") {
							return fmt.Errorf("rendered mentions a secret variable:\n%s", v)
						}
						return nil
					}),
				),
				ConfigStateChecks: []statecheck.StateCheck{
					sameSHA.AddStateValue("ansible_inventory.inv", tfjsonpath.New("content_sha256")),
					statecheck.ExpectIdentity("ansible_host.web", map[string]knownvalue.Check{
						"inventory": knownvalue.Null(),
						"name":      knownvalue.StringExact("web01"),
					}),
					statecheck.ExpectKnownValue("ansible_host.web", tfjsonpath.New("password_wo"), knownvalue.Null()),
					statecheck.ExpectKnownValue("ansible_host.web", tfjsonpath.New("variables").AtMapKey("nested").AtMapKey("enabled"), knownvalue.Bool(true)),
				},
			},
			{
				// Rotating the secret without bumping the version is invisible.
				Config: hostSecretsConfig(testPasswordRotate, "1"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// Bumping the version updates in place, still without storing it.
				Config: hostSecretsConfig(testPasswordRotate, "2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("ansible_host.web", plancheck.ResourceActionUpdate),
						// The hosts input changed (the version is part of the object), but
						// rendered and content_sha256 stay the same.
						plancheck.ExpectResourceAction("ansible_inventory.inv", plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue("ansible_inventory.inv", tfjsonpath.New("content_sha256"), knownvalue.NotNull()),
					},
				},
				Check:             checkNoSecretsInState(secrets...),
				ConfigStateChecks: []statecheck.StateCheck{sameSHA.AddStateValue("ansible_inventory.inv", tfjsonpath.New("content_sha256"))},
			},
			{
				ResourceName:                         "ansible_host.web",
				ImportState:                          true,
				ImportStateId:                        "web01",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
				ImportStateVerifyIgnore: []string{
					"groups", "variables", "connection_options",
					"password_wo_version", "private_key_wo_version", "become_password_wo_version",
				},
			},
		},
	})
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
		"version without secret": `name = "h1"
  password_wo_version = "1"`,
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
