package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/list"
)

// Lane E owns this file: action ansible_playbook_run, data sources ansible_run
// and ansible_controller_runtime.

func runDataSources() []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewRunDataSource,
		NewControllerRuntimeDataSource,
	}
}

func runActions() []func() action.Action {
	return []func() action.Action{
		NewPlaybookRunAction,
	}
}

// runListResources: list ansible_runs (build pass 2, Lane C).
func runListResources() []func() list.ListResource { return nil }
