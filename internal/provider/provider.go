// Package provider implements the ansible Terraform provider on
// terraform-plugin-framework (protocol 6, no mux).
//
// Registration is split by lane so each lane owns the file that lists its
// types: content* in requirements_register.go, inventory* in host_register.go,
// run* in run_register.go, receptor* in receptor_register.go, adhoc* (and
// the other pass-2 primitives) in adhoc_register.go. provider.go only
// concatenates them.
package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/function"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

var (
	_ provider.Provider                       = (*ansibleProvider)(nil)
	_ provider.ProviderWithActions            = (*ansibleProvider)(nil)
	_ provider.ProviderWithListResources      = (*ansibleProvider)(nil)
	_ provider.ProviderWithEphemeralResources = (*ansibleProvider)(nil)
	_ provider.ProviderWithFunctions          = (*ansibleProvider)(nil)
)

type ansibleProvider struct {
	version string
}

// New returns a provider factory for providerserver.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &ansibleProvider{version: version}
	}
}

// ProviderData is passed to every resource, data source, ephemeral, action and
// list resource through Configure. The provider block has no arguments in
// build pass 1.
type ProviderData struct {
	Version string
}

func (p *ansibleProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "ansible"
	resp.Version = p.version
}

func (p *ansibleProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Runs Ansible from Terraform through `ansible-runner` inside an execution environment (EE). " +
			"The provider speaks runner's `transmit`/`worker`/`process` stream protocol in Go, so the controller needs no host " +
			"Ansible and works on Windows. Requires Terraform 1.16.0 or later. The action is Terraform-only; resources, data sources and ephemeral resources " +
			"also load in OpenTofu (see the README). It registers the resources, data sources, ephemeral resources and the action " +
			"`ansible_playbook_run` documented here, and no list resources or functions.\n\n" +
			"Not supported yet: ad-hoc commands, the `receptor` execution target (rejected at plan time), AWX or Automation Controller, " +
			"and Docker Compose and Swarm targets. Runs use the `container` or `local` target.",
		Attributes: map[string]schema.Attribute{},
	}
}

func (p *ansibleProvider) Configure(_ context.Context, _ provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	pd := &ProviderData{Version: p.version}
	resp.DataSourceData = pd
	resp.ResourceData = pd
	resp.EphemeralResourceData = pd
	resp.ActionData = pd
	resp.ListResourceData = pd
}

func (p *ansibleProvider) Resources(_ context.Context) []func() resource.Resource {
	var out []func() resource.Resource
	out = append(out, contentResources()...)
	out = append(out, inventoryResources()...)
	out = append(out, adhocResources()...)
	return out
}

func (p *ansibleProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	var out []func() datasource.DataSource
	out = append(out, contentDataSources()...)
	out = append(out, inventoryDataSources()...)
	out = append(out, runDataSources()...)
	out = append(out, receptorDataSources()...)
	out = append(out, adhocDataSources()...)
	return out
}

func (p *ansibleProvider) EphemeralResources(_ context.Context) []func() ephemeral.EphemeralResource {
	return append(inventoryEphemeralResources(), receptorEphemeralResources()...)
}

// Actions are invoked by Terraform 1.14+; this provider supports 1.16+.
func (p *ansibleProvider) Actions(_ context.Context) []func() action.Action {
	return append(runActions(), adhocActions()...)
}

// ListResources serve `terraform query` (Terraform-only): ansible_runs,
// ansible_host, ansible_group, ansible_receptor_work_units.
func (p *ansibleProvider) ListResources(_ context.Context) []func() list.ListResource {
	out := []func() list.ListResource{}
	out = append(out, runListResources()...)
	out = append(out, adhocListResources()...)
	out = append(out, receptorListResources()...)
	return out
}

// Functions are pure provider-defined functions (ssh_known_host, ssh_args).
func (p *ansibleProvider) Functions(_ context.Context) []func() function.Function {
	return adhocFunctions()
}
