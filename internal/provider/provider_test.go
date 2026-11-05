package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/go-version"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// protoV6Factories serves the provider in-process under the bare name
// "ansible" for resource.UnitTest / resource.Test. Test configs carry no
// required_providers block.
var protoV6Factories = map[string]func() (tfprotov6.ProviderServer, error){
	"ansible": NewProtocol6Server("test"),
}

// version1_16_0 is the supported Terraform floor. terraform-plugin-testing
// v1.16.0 has constants only up to tfversion.Version1_15_0.
var version1_16_0 = version.Must(version.NewVersion("1.16.0"))

// TestProviderServes starts the provider under the terraform CLI on PATH and
// applies an empty configuration, so a broken schema or registration fails
// here before any type-specific test runs.
func TestProviderServes(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(version1_16_0),
		},
		Steps: []resource.TestStep{
			{
				Config: `
provider "ansible" {}

resource "terraform_data" "probe" {}
`,
			},
		},
	})
}

func TestProviderSchemaValid(t *testing.T) {
	p := New("test")()
	resp := &provider.SchemaResponse{}
	p.Schema(context.Background(), provider.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
}
