package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Lane C owns this file: resources ansible_content and
// ansible_execution_environment, data source ansible_requirements.

func contentResources() []func() resource.Resource {
	return []func() resource.Resource{
		NewContentResource,
		NewExecutionEnvironmentResource,
	}
}

func contentDataSources() []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewRequirementsDataSource,
	}
}
