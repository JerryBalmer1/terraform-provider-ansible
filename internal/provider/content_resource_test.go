package provider

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/content"
)

func checkContentFile(name, rel, want string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s not in state", name)
		}
		p := rs.Primary.Attributes["path"]
		if !filepath.IsAbs(p) {
			return fmt.Errorf("path %q is not absolute", p)
		}
		b, err := os.ReadFile(filepath.Join(p, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		if string(b) != want {
			return fmt.Errorf("%s = %q, want %q", rel, b, want)
		}
		d, err := content.Digest(p)
		if err != nil {
			return err
		}
		if d != rs.Primary.Attributes["digest"] {
			return fmt.Errorf("digest %s, disk %s", rs.Primary.Attributes["digest"], d)
		}
		return nil
	}
}

func TestAccContentLocal(t *testing.T) {
	src := t.TempDir()
	dest := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(c string) {
		if err := os.WriteFile(filepath.Join(src, "project", "site.yml"), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("v1\n")
	cfg := fmt.Sprintf(`
resource "ansible_content" "c" {
  destination = %q
  source {
    type   = "local"
    uri    = %q
    subdir = "project"
  }
}
`, slash(dest), slash(src))
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkContentFile("ansible_content.c", "site.yml", "v1\n"),
					resource.TestMatchResourceAttr("ansible_content.c", "digest", regexp.MustCompile(`^[0-9a-f]{64}$`)),
					resource.TestMatchResourceAttr("ansible_content.c", "path", regexp.MustCompile(regexp.QuoteMeta(filepath.Base(dest)))),
				),
			},
			{Config: cfg, PlanOnly: true},
			// The source changed: plan shows an update, apply copies it.
			{PreConfig: func() { write("v2\n") }, Config: cfg, PlanOnly: true, ExpectNonEmptyPlan: true},
			{Config: cfg, Check: checkContentFile("ansible_content.c", "site.yml", "v2\n")},
			// The materialised copy was edited: refresh plans a re-create.
			{
				PreConfig: func() {
					var p string
					entries, _ := os.ReadDir(dest)
					for _, e := range entries {
						if e.IsDir() {
							p = filepath.Join(dest, e.Name(), "site.yml")
						}
					}
					if err := os.WriteFile(p, []byte("edited\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				},
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: cfg, Check: checkContentFile("ansible_content.c", "site.yml", "v2\n")},
		},
	})
}

func TestAccContentInvalid(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "ansible_content" "bad" {
  source {
    type = "local"
    uri  = "x"
    ref  = "main"
  }
}
`,
				ExpectError: regexp.MustCompile(`ref does not apply`),
			},
		},
	})
}

func TestAccContentGit(t *testing.T) {
	work := t.TempDir()
	repo, err := git.PlainInit(work, false)
	if err != nil {
		t.Fatal(err)
	}
	wt, _ := repo.Worktree()
	if err := os.WriteFile(filepath.Join(work, "site.yml"), []byte("from git\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Add("site.yml"); err != nil {
		t.Fatal(err)
	}
	sig := &object.Signature{Name: "t", Email: "t@example.com", When: time.Unix(1700000000, 0)}
	h, err := wt.Commit("one", &git.CommitOptions{Author: sig, Committer: sig})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateTag("v1.0.0", h, nil); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(t.TempDir(), "repo.git")
	if err := os.CopyFS(bare, os.DirFS(filepath.Join(work, ".git"))); err != nil {
		t.Fatal(err)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "ansible_content" "g" {
  destination = %q
  source {
    type = "git"
    uri  = %q
    ref  = "v1.0.0"
  }
}
`, slash(t.TempDir()), slash(bare)),
			Check: resource.ComposeAggregateTestCheckFunc(
				checkContentFile("ansible_content.g", "site.yml", "from git\n"),
				resource.TestCheckResourceAttr("ansible_content.g", "resolved_ref", h.String()),
			),
		}},
	})
}

func TestAccContentTarball(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := "from tarball\n"
	_ = tw.WriteHeader(&tar.Header{Name: "proj/site.yml", Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte(body))
	_ = tw.Close()
	_ = gz.Close()
	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive) }))
	defer srv.Close()
	cfg := func(sha string) string {
		return fmt.Sprintf(`
resource "ansible_content" "t" {
  destination = %q
  source {
    type   = "tarball"
    uri    = "%s/proj.tar.gz"
    sha256 = %q
  }
}
`, slash(t.TempDir()), srv.URL, sha)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: cfg(hex.EncodeToString(sum[:])),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkContentFile("ansible_content.t", "site.yml", body),
					resource.TestCheckResourceAttr("ansible_content.t", "resolved_ref", "sha256:"+hex.EncodeToString(sum[:])),
				),
			},
			{Config: cfg(fmt.Sprintf("%064d", 0)), ExpectError: regexp.MustCompile(`sha256 is`)},
		},
	})
}
