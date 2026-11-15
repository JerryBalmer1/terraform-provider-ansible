package receptor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

func TestNotSupported(t *testing.T) {
	cfg := Config{Endpoint: "tcp://receptor:27199", Node: "n1"}

	tgt, err := NewTarget(cfg)
	if tgt != nil {
		t.Errorf("NewTarget returned a target: %#v", tgt)
	}
	if !errors.Is(err, ErrNotSupported) || !errors.Is(err, exec.ErrNotImplemented) {
		t.Errorf("NewTarget error = %v, want ErrNotSupported wrapping exec.ErrNotImplemented", err)
	}
	if err == nil || !strings.Contains(err.Error(), "receptor target is not supported yet") {
		t.Errorf("NewTarget error text = %v", err)
	}

	if c, err := NewClient(context.Background(), cfg); c != nil || !errors.Is(err, ErrNotSupported) {
		t.Errorf("NewClient = %v, %v; want nil, ErrNotSupported", c, err)
	}

	zero := &Target{Config: cfg}
	if code, err := zero.Run(context.Background(), strings.NewReader(""), &strings.Builder{}, exec.RunOpts{}); code != -1 || !errors.Is(err, ErrNotSupported) {
		t.Errorf("Run = %d, %v; want -1, ErrNotSupported", code, err)
	}
	if err := zero.Cancel(context.Background(), "root"); !errors.Is(err, ErrNotSupported) {
		t.Errorf("Cancel = %v; want ErrNotSupported", err)
	}
}
