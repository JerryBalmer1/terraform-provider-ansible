package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Lane D owns this file: resources ansible_host, ansible_group,
// ansible_group_membership, ansible_inventory; data source ansible_inventory;
// ephemerals ansible_vault, ansible_vault_string, ansible_ssh_identity.

func inventoryResources() []func() resource.Resource {
	return []func() resource.Resource{
		NewHostResource,
		NewGroupResource,
		NewGroupMembershipResource,
		NewInventoryResource,
	}
}

func inventoryDataSources() []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewInventoryDataSource,
	}
}

func inventoryEphemeralResources() []func() ephemeral.EphemeralResource {
	return []func() ephemeral.EphemeralResource{
		NewVaultEphemeral,
		NewVaultStringEphemeral,
		NewSSHIdentityEphemeral,
	}
}
