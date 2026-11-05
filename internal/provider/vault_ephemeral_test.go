package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/echoprovider"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/inventory/vault"
)

// echoFactories adds the echo provider, which copies an ephemeral value into
// the state of an `echo` resource so tests can assert on it.
func echoFactories() map[string]func() (tfprotov6.ProviderServer, error) {
	f := map[string]func() (tfprotov6.ProviderServer, error){"echo": echoprovider.NewProviderServer()}
	for k, v := range protoV6Factories {
		f[k] = v
	}
	return f
}

func vaultTestdata(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "inventory", "vault", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return hclPath(p)
}

var ephemeralVersionChecks = []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_10_0)}

func TestAccVault_realAnsibleFile(t *testing.T) {
	for _, file := range []string{"vault11.yml", "vault12.yml"} {
		t.Run(file, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				TerraformVersionChecks:   ephemeralVersionChecks,
				ProtoV6ProviderFactories: echoFactories(),
				Steps: []resource.TestStep{{
					Config: fmt.Sprintf(`
ephemeral "ansible_vault" "v" {
  vault_file          = %q
  vault_password_file = %q
  vault_id            = "prod"
}

provider "echo" {
  data = {
    yaml = ephemeral.ansible_vault.v.yaml
    data = ephemeral.ansible_vault.v.data
  }
}

resource "echo" "test" {}
`, vaultTestdata(t, file), vaultTestdata(t, "password.txt")),
					ConfigStateChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue("echo.test", tfjsonpath.New("data").AtMapKey("data").AtMapKey("db_password"), knownvalue.StringExact("s3cr3t")),
						statecheck.ExpectKnownValue("echo.test", tfjsonpath.New("data").AtMapKey("data").AtMapKey("port"), knownvalue.Int64Exact(5432)),
						statecheck.ExpectKnownValue("echo.test", tfjsonpath.New("data").AtMapKey("data").AtMapKey("users"),
							knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("alice"), knownvalue.StringExact("bob")})),
						statecheck.ExpectKnownValue("echo.test", tfjsonpath.New("data").AtMapKey("yaml"),
							knownvalue.StringRegexp(regexp.MustCompile(`^db_password: s3cr3t\n`))),
					},
				}},
			})
		})
	}
}

func TestAccVaultString_realEncryptString(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "inventory", "vault", "testdata", "string11.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// `my_secret: !vault |` + indented block, exactly as ansible-vault printed it.
	block := regexp.MustCompile(`^my_secret:\s*`).ReplaceAllString(string(raw), "")
	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   ephemeralVersionChecks,
		ProtoV6ProviderFactories: echoFactories(),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
ephemeral "ansible_vault_string" "s" {
  content        = %q
  vault_password = "tf-provider-test-password"
}

provider "echo" {
  data = ephemeral.ansible_vault_string.s.plaintext
}

resource "echo" "test" {}
`, block),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("echo.test", tfjsonpath.New("data"), knownvalue.StringExact("hunter2")),
			},
		}},
	})
}

func TestAccVaultString_goEncryptAndWrongPassword(t *testing.T) {
	ct, err := vault.Encrypt([]byte("from-go"), []byte("pw1"), vault.EncryptOptions{VaultID: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := func(pw string) string {
		return fmt.Sprintf(`
ephemeral "ansible_vault_string" "s" {
  content        = %q
  vault_password = %q
}

provider "echo" {
  data = ephemeral.ansible_vault_string.s.plaintext
}

resource "echo" "test" {}
`, string(ct), pw)
	}
	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   ephemeralVersionChecks,
		ProtoV6ProviderFactories: echoFactories(),
		Steps: []resource.TestStep{
			{
				Config:      cfg("wrong"),
				ExpectError: regexp.MustCompile(`Wrong vault password`),
			},
			{
				Config: cfg("pw1"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("echo.test", tfjsonpath.New("data"), knownvalue.StringExact("from-go")),
				},
			},
		},
	})
}

func TestAccVault_passwordInputsExclusive(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   ephemeralVersionChecks,
		ProtoV6ProviderFactories: echoFactories(),
		Steps: []resource.TestStep{{
			Config: `
ephemeral "ansible_vault_string" "s" {
  content = "$ANSIBLE_VAULT;1.1;AES256\n3030\n"
}

provider "echo" {
  data = ephemeral.ansible_vault_string.s.plaintext
}

resource "echo" "test" {}
`,
			ExpectError: anyError,
		}},
	})
}
