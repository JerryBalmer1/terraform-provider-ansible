// Throwaway provider for experiment 01 (response size). Not part of the real
// provider: it has its own go.mod so `go build ./...` at the repo root never
// sees it.
//
// Types:
//   - data "exp01_blob"     { size = N } -> data = N bytes of "a"   (plan-time read)
//   - resource "exp01_blob" { size = N } -> data = N bytes of "a"   (apply response, then state
//     read: ReadResource echoes the prior state back on the next plan)
//   - action "exp01_progress" { size = N } -> one SendProgress message of N bytes
package main

import (
	"context"
	"log"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/action"
	aschema "github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	pschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func main() {
	err := providerserver.Serve(context.Background(), func() provider.Provider { return &p{} }, providerserver.ServeOpts{
		Address: "registry.terraform.io/jerrybalmer1/exp01",
	})
	if err != nil {
		log.Fatal(err)
	}
}

type p struct{}

var _ provider.ProviderWithActions = (*p)(nil)

func (*p) Metadata(_ context.Context, _ provider.MetadataRequest, r *provider.MetadataResponse) {
	r.TypeName = "exp01"
}
func (*p) Schema(_ context.Context, _ provider.SchemaRequest, r *provider.SchemaResponse) {
	r.Schema = pschema.Schema{}
}
func (*p) Configure(context.Context, provider.ConfigureRequest, *provider.ConfigureResponse) {}
func (*p) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{func() datasource.DataSource { return &blobDS{} }}
}
func (*p) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{func() resource.Resource { return &blobRS{} }}
}
func (*p) Actions(context.Context) []func() action.Action {
	return []func() action.Action{func() action.Action { return &progressAction{} }}
}

type blobModel struct {
	Size types.Int64  `tfsdk:"size"`
	Data types.String `tfsdk:"data"`
}

// ---- data source

type blobDS struct{}

func (*blobDS) Metadata(_ context.Context, req datasource.MetadataRequest, r *datasource.MetadataResponse) {
	r.TypeName = req.ProviderTypeName + "_blob"
}
func (*blobDS) Schema(_ context.Context, _ datasource.SchemaRequest, r *datasource.SchemaResponse) {
	r.Schema = dschema.Schema{Attributes: map[string]dschema.Attribute{
		"size": dschema.Int64Attribute{Required: true},
		"data": dschema.StringAttribute{Computed: true},
	}}
}
func (*blobDS) Read(ctx context.Context, req datasource.ReadRequest, r *datasource.ReadResponse) {
	var m blobModel
	r.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if r.Diagnostics.HasError() {
		return
	}
	m.Data = types.StringValue(strings.Repeat("a", int(m.Size.ValueInt64())))
	r.Diagnostics.Append(r.State.Set(ctx, &m)...)
}

// ---- resource

type blobRS struct{}

func (*blobRS) Metadata(_ context.Context, req resource.MetadataRequest, r *resource.MetadataResponse) {
	r.TypeName = req.ProviderTypeName + "_blob"
}
func (*blobRS) Schema(_ context.Context, _ resource.SchemaRequest, r *resource.SchemaResponse) {
	r.Schema = rschema.Schema{Attributes: map[string]rschema.Attribute{
		"size": rschema.Int64Attribute{Required: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()}},
		"data": rschema.StringAttribute{Computed: true},
	}}
}
func (*blobRS) Create(ctx context.Context, req resource.CreateRequest, r *resource.CreateResponse) {
	var m blobModel
	r.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if r.Diagnostics.HasError() {
		return
	}
	m.Data = types.StringValue(strings.Repeat("a", int(m.Size.ValueInt64())))
	r.Diagnostics.Append(r.State.Set(ctx, &m)...)
}
func (*blobRS) Read(ctx context.Context, req resource.ReadRequest, r *resource.ReadResponse) {
	// Echo prior state: the request and the response both carry the full blob.
	r.State = req.State
}
func (*blobRS) Update(ctx context.Context, req resource.UpdateRequest, r *resource.UpdateResponse) {
	r.State.Raw = req.State.Raw
}
func (*blobRS) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

// ---- action

var pathSize = path.Root("size")

type progressAction struct{}

func (*progressAction) Metadata(_ context.Context, req action.MetadataRequest, r *action.MetadataResponse) {
	r.TypeName = req.ProviderTypeName + "_progress"
}
func (*progressAction) Schema(_ context.Context, _ action.SchemaRequest, r *action.SchemaResponse) {
	r.Schema = aschema.Schema{Attributes: map[string]aschema.Attribute{
		"size": aschema.Int64Attribute{Required: true},
	}}
}
func (*progressAction) Invoke(ctx context.Context, req action.InvokeRequest, r *action.InvokeResponse) {
	var size types.Int64
	r.Diagnostics.Append(req.Config.GetAttribute(ctx, pathSize, &size)...)
	if r.Diagnostics.HasError() {
		return
	}
	r.SendProgress(action.InvokeProgressEvent{Message: strings.Repeat("a", int(size.ValueInt64()))})
}
