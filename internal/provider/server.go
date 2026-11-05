package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// writeOnlyActionSummary is the summary of the diagnostic that
// terraform-plugin-framework v1.19.0 raises for any non-null WriteOnly action
// attribute: internal/fwserver/server_validateactionconfig.go hard-codes
// WriteOnlyAttributesAllowed: false for action schemas (still true on the
// framework's main branch on 2026-11-04). docs/experiments/02-writeonly-action.md
// shows that Terraform 1.16/1.17 core itself accepts ephemeral values in
// WriteOnly action attributes and keeps them out of the plan file, state and
// logs.
const writeOnlyActionSummary = "WriteOnly Attribute Not Allowed"

// fullServer is everything tf6server type-asserts on the downstream server
// that this provider implements. The wrapper must forward all of it, or
// optional capabilities (list resources) silently disappear.
//
// The With* interfaces are deprecated in plugin-go v0.31.0, but tf6server
// v0.31.0 still type-asserts on them, so they are what must be forwarded.
type fullServer interface {
	tfprotov6.ProviderServerWithActions      //nolint:staticcheck // see above
	tfprotov6.ProviderServerWithListResource //nolint:staticcheck // see above
}

// writeOnlyActionServer (hashicorp/terraform-plugin-framework#1334) drops
// exactly the framework's WriteOnly diagnostic from
// ValidateActionConfig and forwards every other RPC unchanged. This is not a
// mux: there is one framework server underneath. Remove it once the framework
// allows WriteOnly action attributes.
type writeOnlyActionServer struct {
	fullServer
}

func (s writeOnlyActionServer) ValidateActionConfig(ctx context.Context, req *tfprotov6.ValidateActionConfigRequest) (*tfprotov6.ValidateActionConfigResponse, error) {
	resp, err := s.fullServer.ValidateActionConfig(ctx, req)
	if err != nil || resp == nil {
		return resp, err
	}
	kept := resp.Diagnostics[:0]
	for _, d := range resp.Diagnostics {
		if d != nil && d.Summary == writeOnlyActionSummary {
			continue
		}
		kept = append(kept, d)
	}
	resp.Diagnostics = kept
	return resp, nil
}

// NewProtocol6Server returns the provider's protocol 6 server factory: the
// framework server wrapped by writeOnlyActionServer. main.go serves it and
// tests use it through protoV6Factories.
func NewProtocol6Server(version string) func() (tfprotov6.ProviderServer, error) {
	return func() (tfprotov6.ProviderServer, error) {
		inner, err := providerserver.NewProtocol6WithError(New(version)())()
		if err != nil {
			return nil, err
		}
		full, ok := inner.(fullServer)
		if !ok {
			return nil, fmt.Errorf("provider: framework server %T lacks action or list resource RPCs", inner)
		}
		return writeOnlyActionServer{fullServer: full}, nil
	}
}
