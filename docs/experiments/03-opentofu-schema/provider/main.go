// Throwaway provider for experiment 03 (OpenTofu vs a schema with actions and
// list resources). Not part of the real provider: own go.mod.
//
// Schema: resource exp03_thing (with identity), list resource exp03_thing,
// data source exp03_echo, ephemeral exp03_token, action exp03_ping.
package main

import (
	"context"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/action"
	aschema "github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	eschema "github.com/hashicorp/terraform-plugin-framework/ephemeral/schema"
	"github.com/hashicorp/terraform-plugin-framework/list"
	lschema "github.com/hashicorp/terraform-plugin-framework/list/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	pschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func main() {
	err := providerserver.Serve(context.Background(), func() provider.Provider { return &p{} }, providerserver.ServeOpts{
		Address: "registry.terraform.io/jerrybalmer1/exp03",
	})
	if err != nil {
		log.Fatal(err)
	}
}

type p struct{}

var (
	_ provider.ProviderWithActions            = (*p)(nil)
	_ provider.ProviderWithListResources      = (*p)(nil)
	_ provider.ProviderWithEphemeralResources = (*p)(nil)
)

func (*p) Metadata(_ context.Context, _ provider.MetadataRequest, r *provider.MetadataResponse) {
	r.TypeName = "exp03"
}
func (*p) Schema(_ context.Context, _ provider.SchemaRequest, r *provider.SchemaResponse) {
	r.Schema = pschema.Schema{}
}
func (*p) Configure(context.Context, provider.ConfigureRequest, *provider.ConfigureResponse) {}
func (*p) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{func() resource.Resource { return &thing{} }}
}
func (*p) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{func() datasource.DataSource { return &echo{} }}
}
func (*p) EphemeralResources(context.Context) []func() ephemeral.EphemeralResource {
	return []func() ephemeral.EphemeralResource{func() ephemeral.EphemeralResource { return &token{} }}
}
func (*p) Actions(context.Context) []func() action.Action {
	return []func() action.Action{func() action.Action { return &ping{} }}
}
func (*p) ListResources(context.Context) []func() list.ListResource {
	return []func() list.ListResource{func() list.ListResource { return &thing{} }}
}

// ---- resource exp03_thing (with identity) + list resource exp03_thing

type thing struct{}

type thingModel struct {
	Name types.String `tfsdk:"name"`
}

var (
	_ resource.ResourceWithIdentity = (*thing)(nil)
	_ list.ListResource             = (*thing)(nil)
)

func (*thing) Metadata(_ context.Context, req resource.MetadataRequest, r *resource.MetadataResponse) {
	r.TypeName = req.ProviderTypeName + "_thing"
}
func (*thing) Schema(_ context.Context, _ resource.SchemaRequest, r *resource.SchemaResponse) {
	r.Schema = rschema.Schema{Attributes: map[string]rschema.Attribute{
		"name": rschema.StringAttribute{Required: true},
	}}
}
func (*thing) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, r *resource.IdentitySchemaResponse) {
	r.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"name": identityschema.StringAttribute{RequiredForImport: true},
	}}
}
func (*thing) Create(ctx context.Context, req resource.CreateRequest, r *resource.CreateResponse) {
	var m thingModel
	r.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	r.Diagnostics.Append(r.State.Set(ctx, &m)...)
	r.Diagnostics.Append(r.Identity.SetAttribute(ctx, path.Root("name"), m.Name)...)
}
func (*thing) Read(_ context.Context, req resource.ReadRequest, r *resource.ReadResponse) {
	r.State = req.State
	if req.Identity != nil {
		r.Identity = req.Identity
	}
}
func (*thing) Update(ctx context.Context, req resource.UpdateRequest, r *resource.UpdateResponse) {
	var m thingModel
	r.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	r.Diagnostics.Append(r.State.Set(ctx, &m)...)
}
func (*thing) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (*thing) ListResourceConfigSchema(_ context.Context, _ list.ListResourceSchemaRequest, r *list.ListResourceSchemaResponse) {
	r.Schema = lschema.Schema{Attributes: map[string]lschema.Attribute{
		"prefix": lschema.StringAttribute{Optional: true},
	}}
}
func (*thing) List(ctx context.Context, req list.ListRequest, s *list.ListResultsStream) {
	s.Results = func(push func(list.ListResult) bool) {
		for _, n := range []string{"one", "two"} {
			res := req.NewListResult(ctx)
			res.DisplayName = n
			res.Diagnostics.Append(res.Identity.SetAttribute(ctx, path.Root("name"), n)...)
			if req.IncludeResource {
				res.Diagnostics.Append(res.Resource.SetAttribute(ctx, path.Root("name"), n)...)
			}
			if !push(res) {
				return
			}
		}
	}
}

// ---- data source exp03_echo

type echo struct{}

type echoModel struct {
	In  types.String `tfsdk:"in"`
	Out types.String `tfsdk:"out"`
}

func (*echo) Metadata(_ context.Context, req datasource.MetadataRequest, r *datasource.MetadataResponse) {
	r.TypeName = req.ProviderTypeName + "_echo"
}
func (*echo) Schema(_ context.Context, _ datasource.SchemaRequest, r *datasource.SchemaResponse) {
	r.Schema = dschema.Schema{Attributes: map[string]dschema.Attribute{
		"in":  dschema.StringAttribute{Required: true},
		"out": dschema.StringAttribute{Computed: true},
	}}
}
func (*echo) Read(ctx context.Context, req datasource.ReadRequest, r *datasource.ReadResponse) {
	var m echoModel
	r.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	m.Out = m.In
	r.Diagnostics.Append(r.State.Set(ctx, &m)...)
}

// ---- ephemeral exp03_token

type token struct{}

type tokenModel struct {
	Value types.String `tfsdk:"value"`
}

func (*token) Metadata(_ context.Context, req ephemeral.MetadataRequest, r *ephemeral.MetadataResponse) {
	r.TypeName = req.ProviderTypeName + "_token"
}
func (*token) Schema(_ context.Context, _ ephemeral.SchemaRequest, r *ephemeral.SchemaResponse) {
	r.Schema = eschema.Schema{Attributes: map[string]eschema.Attribute{
		"value": eschema.StringAttribute{Computed: true, Sensitive: true},
	}}
}
func (*token) Open(ctx context.Context, _ ephemeral.OpenRequest, r *ephemeral.OpenResponse) {
	r.Diagnostics.Append(r.Result.Set(ctx, &tokenModel{Value: types.StringValue("ephemeral-token")})...)
}

// ---- action exp03_ping

type ping struct{}

func (*ping) Metadata(_ context.Context, req action.MetadataRequest, r *action.MetadataResponse) {
	r.TypeName = req.ProviderTypeName + "_ping"
}
func (*ping) Schema(_ context.Context, _ action.SchemaRequest, r *action.SchemaResponse) {
	r.Schema = aschema.Schema{Attributes: map[string]aschema.Attribute{
		"message": aschema.StringAttribute{Optional: true},
	}}
}
func (*ping) Invoke(_ context.Context, _ action.InvokeRequest, r *action.InvokeResponse) {
	r.SendProgress(action.InvokeProgressEvent{Message: "pong"})
}
