package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/function"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Lane D (build pass 2) owns this file: action ansible_adhoc, resource
// ansible_known_hosts, data source ansible_modules, list resources
// ansible_host and ansible_group, functions ssh_known_host and ssh_args.

func adhocActions() []func() action.Action { return nil }

func adhocResources() []func() resource.Resource { return nil }

func adhocDataSources() []func() datasource.DataSource { return nil }

func adhocListResources() []func() list.ListResource { return nil }

func adhocFunctions() []func() function.Function { return nil }
