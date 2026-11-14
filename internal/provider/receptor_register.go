package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/list"
)

// Lane B (build pass 2) owns this file: data sources
// ansible_receptor_node_config and ansible_receptor_mesh, ephemeral
// ansible_receptor_work_signing_key, list ansible_receptor_work_units.

func receptorDataSources() []func() datasource.DataSource { return nil }

func receptorEphemeralResources() []func() ephemeral.EphemeralResource { return nil }

func receptorListResources() []func() list.ListResource { return nil }
