package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// State written by ansible/ansible must load unchanged after a provider swap:
// v1.5.0 writes schema version 1 (dynamic variables); the SDKv2 era wrote
// version 0 (map(string) variables).
func TestUpstreamStateCompatibility(t *testing.T) {
	ctx := context.Background()
	srv, err := protoV6Factories["ansible"]()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := srv.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, typeName, members string
		version                 int64
		raw                     string
		wantVar                 string
	}{
		{
			name: "host v1 (upstream 1.5.0)", typeName: "ansible_host", members: "groups", version: 1,
			raw:     `{"id":"web01","name":"web01","groups":["web","db"],"variables":{"value":{"port":22,"user":"x"},"type":["object",{"port":"number","user":"string"}]}}`,
			wantVar: "user",
		},
		{
			name: "host v0 (SDKv2)", typeName: "ansible_host", members: "groups", version: 0,
			raw:     `{"id":"web01","name":"web01","groups":["web","db"],"variables":{"user":"x"}}`,
			wantVar: "user",
		},
		{
			name: "group v1", typeName: "ansible_group", members: "children", version: 1,
			raw:     `{"id":"web","name":"web","children":["a","b"],"variables":{"value":{"user":"x"},"type":["object",{"user":"string"}]}}`,
			wantVar: "user",
		},
		{
			name: "group v0", typeName: "ansible_group", members: "children", version: 0,
			raw:     `{"id":"web","name":"web","children":["a","b"],"variables":{"user":"x"}}`,
			wantVar: "user",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := srv.UpgradeResourceState(ctx, &tfprotov6.UpgradeResourceStateRequest{
				TypeName: tc.typeName,
				Version:  tc.version,
				RawState: &tfprotov6.RawState{JSON: []byte(tc.raw)},
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range resp.Diagnostics {
				t.Fatalf("diagnostic: %s: %s", d.Summary, d.Detail)
			}
			typ := schemas.ResourceSchemas[tc.typeName].ValueType()
			val, err := resp.UpgradedState.Unmarshal(typ)
			if err != nil {
				t.Fatal(err)
			}
			var attrs map[string]tftypes.Value
			if err := val.As(&attrs); err != nil {
				t.Fatal(err)
			}
			var members []tftypes.Value
			if err := attrs[tc.members].As(&members); err != nil || len(members) != 2 {
				t.Fatalf("%s = %v (%v)", tc.members, attrs[tc.members], err)
			}
			var vars map[string]tftypes.Value
			if err := attrs["variables"].As(&vars); err != nil {
				t.Fatalf("variables: %v", err)
			}
			if _, ok := vars[tc.wantVar]; !ok {
				t.Fatalf("variables = %v", attrs["variables"])
			}
			if !attrs["inventory"].IsNull() {
				t.Fatal("inventory should be null after upgrade")
			}
		})
	}
}
