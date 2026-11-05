package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	aschema "github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	pschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// canaryProvider has one action with a WriteOnly attribute and one plain
// attribute that always gets a validation error, so the tests can tell "the
// wrapper dropped the WriteOnly diagnostic" from "the wrapper dropped
// everything".
type canaryProvider struct{}

func (canaryProvider) Metadata(_ context.Context, _ provider.MetadataRequest, r *provider.MetadataResponse) {
	r.TypeName = "canary"
}
func (canaryProvider) Schema(_ context.Context, _ provider.SchemaRequest, r *provider.SchemaResponse) {
	r.Schema = pschema.Schema{}
}
func (canaryProvider) Configure(context.Context, provider.ConfigureRequest, *provider.ConfigureResponse) {
}
func (canaryProvider) Resources(context.Context) []func() resource.Resource       { return nil }
func (canaryProvider) DataSources(context.Context) []func() datasource.DataSource { return nil }
func (canaryProvider) Actions(context.Context) []func() action.Action {
	return []func() action.Action{func() action.Action { return canaryAction{} }}
}

type canaryAction struct{}

func (canaryAction) Metadata(_ context.Context, _ action.MetadataRequest, r *action.MetadataResponse) {
	r.TypeName = "canary_secret"
}
func (canaryAction) Schema(_ context.Context, _ action.SchemaRequest, r *action.SchemaResponse) {
	r.Schema = aschema.Schema{Attributes: map[string]aschema.Attribute{
		"secret": aschema.StringAttribute{Optional: true, WriteOnly: true},
		"other":  aschema.StringAttribute{Optional: true},
	}}
}
func (canaryAction) ValidateConfig(_ context.Context, _ action.ValidateConfigRequest, r *action.ValidateConfigResponse) {
	r.Diagnostics.AddError("canary other diagnostic", "must survive the wrapper")
}
func (canaryAction) Invoke(context.Context, action.InvokeRequest, *action.InvokeResponse) {}

func canaryRequest(t *testing.T) *tfprotov6.ValidateActionConfigRequest {
	t.Helper()
	typ := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"secret": tftypes.String, "other": tftypes.String}}
	dv, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, map[string]tftypes.Value{
		"secret": tftypes.NewValue(tftypes.String, "s3cr3t"),
		"other":  tftypes.NewValue(tftypes.String, nil),
	}))
	if err != nil {
		t.Fatal(err)
	}
	return &tfprotov6.ValidateActionConfigRequest{ActionType: "canary_secret", Config: &dv}
}

func canaryServer(t *testing.T) fullServer {
	t.Helper()
	inner, err := providerserver.NewProtocol6WithError(canaryProvider{})()
	if err != nil {
		t.Fatal(err)
	}
	return inner.(fullServer)
}

func summaries(diags []*tfprotov6.Diagnostic) map[string]bool {
	out := map[string]bool{}
	for _, d := range diags {
		out[d.Summary] = true
	}
	return out
}

// TestFrameworkStillRejectsWriteOnlyActionAttributes is a canary for the
// wrapper in server.go. It fails on the framework release that fixes
// hashicorp/terraform-plugin-framework#1334: when it does, delete
// writeOnlyActionServer, serve providerserver directly from main.go and
// protoV6Factories, and delete this test.
func TestFrameworkStillRejectsWriteOnlyActionAttributes(t *testing.T) {
	resp, err := canaryServer(t).ValidateActionConfig(context.Background(), canaryRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	if !summaries(resp.Diagnostics)[writeOnlyActionSummary] {
		t.Fatalf("the framework no longer emits %q for a WriteOnly action attribute "+
			"(hashicorp/terraform-plugin-framework#1334 is fixed). Remove the wrapper in "+
			"internal/provider/server.go and this test. Diagnostics: %v", writeOnlyActionSummary, summaries(resp.Diagnostics))
	}
}

// TestWriteOnlyActionServerDropsOnlyThatDiagnostic: the wrapper removes the
// framework's WriteOnly diagnostic and keeps every other one.
func TestWriteOnlyActionServerDropsOnlyThatDiagnostic(t *testing.T) {
	resp, err := writeOnlyActionServer{fullServer: canaryServer(t)}.ValidateActionConfig(context.Background(), canaryRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	got := summaries(resp.Diagnostics)
	if got[writeOnlyActionSummary] {
		t.Errorf("wrapper kept %q", writeOnlyActionSummary)
	}
	if !got["canary other diagnostic"] {
		t.Errorf("wrapper dropped an unrelated diagnostic; got %v", got)
	}
}

// TestProtocol6ServerForwardsListResources: tf6server type-asserts list
// resource support separately from actions; the wrapper must keep both.
func TestProtocol6ServerForwardsListResources(t *testing.T) {
	s, err := NewProtocol6Server("test")()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.(tfprotov6.ProviderServerWithListResource); !ok { //nolint:staticcheck // what tf6server asserts
		t.Fatal("wrapped server does not implement ProviderServerWithListResource")
	}
	if _, ok := s.(tfprotov6.ProviderServerWithActions); !ok { //nolint:staticcheck // what tf6server asserts
		t.Fatal("wrapped server does not implement ProviderServerWithActions")
	}
}
