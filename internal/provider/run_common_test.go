package provider

import (
	"errors"
	"testing"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec/receptor"
)

// A receptor target config that gets past validation still never runs:
// runNewTarget refuses it with the same message the validation error uses.
func TestRunNewTargetReceptorNotSupported(t *testing.T) {
	tgt, err := runNewTarget(runTargetConfig{Kind: runTargetReceptor, Endpoint: "tcp://receptor:27199"})
	if tgt != nil {
		t.Fatalf("runNewTarget returned a receptor target: %#v", tgt)
	}
	if !errors.Is(err, receptor.ErrNotSupported) {
		t.Fatalf("runNewTarget error = %v, want receptor.ErrNotSupported", err)
	}
	if got, want := err.Error(), receptor.NotSupportedMessage; len(got) < len(want) || got[:len(want)] != want {
		t.Errorf("error %q does not start with %q", got, want)
	}
}
