// Throwaway provider for experiment 02 (WriteOnly on an action attribute).
// Not part of the real provider: own go.mod.
//
//	action "exp02_secret" {
//	  config {
//	    secret = "..."   # WriteOnly
//	    normal = "..."   # plain Optional
//	  }
//	}
//
// Invoke writes sha256(secret) and sha256(normal) plus the lengths to the file
// named by $EXP02_PROOF (if set), so the experiment can prove the provider got
// the value without the value itself appearing anywhere new. The progress
// message carries only lengths.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/action"
	aschema "github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	pschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6/tf6server"
)

func main() {
	if os.Getenv("EXP02_BYPASS") == "1" {
		// Serve the framework provider through a wrapper that drops the framework's own
		// "WriteOnly Attribute Not Allowed" diagnostic from ValidateActionConfig, so the
		// experiment can see what Terraform core does with the value.
		inner := providerserver.NewProtocol6(&p{})().(tfprotov6.ProviderServerWithActions)
		err := tf6server.Serve("registry.terraform.io/jerrybalmer1/exp02", func() tfprotov6.ProviderServer {
			return &bypass{ProviderServerWithActions: inner}
		})
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	err := providerserver.Serve(context.Background(), func() provider.Provider { return &p{} }, providerserver.ServeOpts{
		Address: "registry.terraform.io/jerrybalmer1/exp02",
	})
	if err != nil {
		log.Fatal(err)
	}
}

type bypass struct {
	tfprotov6.ProviderServerWithActions
}

func (b *bypass) ValidateActionConfig(ctx context.Context, req *tfprotov6.ValidateActionConfigRequest) (*tfprotov6.ValidateActionConfigResponse, error) {
	resp, err := b.ProviderServerWithActions.ValidateActionConfig(ctx, req)
	if err != nil || resp == nil {
		return resp, err
	}
	kept := resp.Diagnostics[:0]
	for _, d := range resp.Diagnostics {
		if d.Summary == "WriteOnly Attribute Not Allowed" {
			continue
		}
		kept = append(kept, d)
	}
	resp.Diagnostics = kept
	return resp, nil
}

type p struct{}

var _ provider.ProviderWithActions = (*p)(nil)

func (*p) Metadata(_ context.Context, _ provider.MetadataRequest, r *provider.MetadataResponse) {
	r.TypeName = "exp02"
}
func (*p) Schema(_ context.Context, _ provider.SchemaRequest, r *provider.SchemaResponse) {
	r.Schema = pschema.Schema{}
}
func (*p) Configure(context.Context, provider.ConfigureRequest, *provider.ConfigureResponse) {}
func (*p) DataSources(context.Context) []func() datasource.DataSource                        { return nil }
func (*p) Resources(context.Context) []func() resource.Resource                              { return nil }
func (*p) Actions(context.Context) []func() action.Action {
	return []func() action.Action{func() action.Action { return &secretAction{} }}
}

type secretModel struct {
	Secret types.String `tfsdk:"secret"`
	Normal types.String `tfsdk:"normal"`
}

type secretAction struct{}

func (*secretAction) Metadata(_ context.Context, req action.MetadataRequest, r *action.MetadataResponse) {
	r.TypeName = req.ProviderTypeName + "_secret"
}
func (*secretAction) Schema(_ context.Context, _ action.SchemaRequest, r *action.SchemaResponse) {
	r.Schema = aschema.Schema{Attributes: map[string]aschema.Attribute{
		"secret": aschema.StringAttribute{Optional: true, WriteOnly: true},
		"normal": aschema.StringAttribute{Optional: true},
	}}
}

func sum(s types.String) string {
	h := sha256.Sum256([]byte(s.ValueString()))
	return hex.EncodeToString(h[:])
}

func (*secretAction) Invoke(ctx context.Context, req action.InvokeRequest, r *action.InvokeResponse) {
	var m secretModel
	r.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if r.Diagnostics.HasError() {
		return
	}
	line := fmt.Sprintf("secret null=%v unknown=%v len=%d sha256=%s; normal null=%v len=%d sha256=%s\n",
		m.Secret.IsNull(), m.Secret.IsUnknown(), len(m.Secret.ValueString()), sum(m.Secret),
		m.Normal.IsNull(), len(m.Normal.ValueString()), sum(m.Normal))
	if f := os.Getenv("EXP02_PROOF"); f != "" {
		fh, err := os.OpenFile(f, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fh.WriteString(line)
			_ = fh.Close()
		}
	}
	r.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("secret len=%d normal len=%d", len(m.Secret.ValueString()), len(m.Normal.ValueString()))})
}
