package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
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
