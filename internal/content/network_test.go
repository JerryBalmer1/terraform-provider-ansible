package content

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestNetwork exercises the real Galaxy API and a real HTTPS clone.
// Opt-in: CONTENT_NETWORK=1.
func TestNetwork(t *testing.T) {
	if os.Getenv("CONTENT_NETWORK") == "" {
		t.Skip("set CONTENT_NETWORK=1 to fetch from galaxy.ansible.com and github.com")
	}
	f := &Fetcher{}
	ctx := context.Background()

	dest := filepath.Join(t.TempDir(), "posix")
	res, err := f.Materialize(ctx, Source{Type: TypeGalaxy, URI: "ansible.posix", Ref: "2.0.0"}, dest)
	if err != nil {
		t.Fatal(err)
	}
	if res.ResolvedRef != "2.0.0" {
		t.Fatalf("resolved %s", res.ResolvedRef)
	}
	if _, err := os.Stat(filepath.Join(dest, "MANIFEST.json")); err != nil {
		t.Fatal(err)
	}

	dest = filepath.Join(t.TempDir(), "hello")
	res, err = f.Materialize(ctx, Source{Type: TypeGit, URI: "https://github.com/octocat/Hello-World.git", Ref: "master"}, dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ResolvedRef) != 40 {
		t.Fatalf("resolved %q", res.ResolvedRef)
	}
	if _, err := os.Stat(filepath.Join(dest, "README")); err != nil {
		t.Fatal(err)
	}
}
