package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// ansible_group_membership has no ImportState, so there is no import step: Read is a no-op and
// the resource keeps no remote object.
func TestAccGroupMembership_createUpdateReplace(t *testing.T) {
	const cfg = `
resource "ansible_group_membership" "m" {
  group = %q
  hosts = %s
}
`
	step := func(group, hosts string) string { return fmt.Sprintf(cfg, group, hosts) }
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: step("db", `["db01", "db02"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ansible_group_membership.m", "id", "db"),
					resource.TestCheckResourceAttr("ansible_group_membership.m", "group", "db"),
					resource.TestCheckResourceAttr("ansible_group_membership.m", "hosts.#", "2"),
					resource.TestCheckResourceAttr("ansible_group_membership.m", "hosts.0", "db01"),
					resource.TestCheckResourceAttr("ansible_group_membership.m", "hosts.1", "db02"),
				),
			},
			// Read back: nothing drifts.
			{
				Config:   step("db", `["db01", "db02"]`),
				PlanOnly: true,
			},
			// hosts changes in place, id stays.
			{
				Config: step("db", `["db01", "db02", "db03"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("ansible_group_membership.m", plancheck.ResourceActionUpdate),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("ansible_group_membership.m", tfjsonpath.New("id"), knownvalue.StringExact("db")),
					statecheck.ExpectKnownValue("ansible_group_membership.m", tfjsonpath.New("hosts"), knownvalue.ListSizeExact(3)),
				},
			},
			// group changes: replace, and id follows.
			{
				Config: step("cache", `["db01", "db02", "db03"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("ansible_group_membership.m", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("ansible_group_membership.m", tfjsonpath.New("id"), knownvalue.StringExact("cache")),
				},
			},
		},
	})
}

func TestAccGroupMembership_planRejections(t *testing.T) {
	for name, tc := range map[string]struct{ cfg, want string }{
		"duplicate hosts": {`
resource "ansible_group_membership" "m" {
  group = "db"
  hosts = ["a", "a"]
}`, `(?s)duplicate|unique`},
		"empty host name": {`
resource "ansible_group_membership" "m" {
  group = "db"
  hosts = [""]
}`, `(?s)at least 1`},
		"empty group name": {`
resource "ansible_group_membership" "m" {
  group = ""
  hosts = ["a"]
}`, `(?s)group`},
		"missing hosts": {`
resource "ansible_group_membership" "m" {
  group = "db"
}`, `(?s)hosts.*required`},
	} {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6Factories,
				Steps: []resource.TestStep{{
					Config:      tc.cfg,
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}
