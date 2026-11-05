package content

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLocal(t *testing.T) {
	src := t.TempDir()
	writeFiles(t, src, map[string]string{
		"project/site.yml":           "- hosts: all\n",
		"project/roles/x/tasks/main": "---\n",
		"project/.git/HEAD":          "ignored\n",
		"other.txt":                  "outside subdir\n",
	})
	dest := filepath.Join(t.TempDir(), "c1")
	f := &Fetcher{}
	res, err := f.Materialize(context.Background(), Source{Type: TypeLocal, URI: src, Subdir: "project"}, dest)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dest, "site.yml")); got != "- hosts: all\n" {
		t.Fatalf("site.yml = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dest, ".git")); !os.IsNotExist(err) {
		t.Fatal(".git was copied")
	}
	if _, err := os.Stat(filepath.Join(dest, "other.txt")); !os.IsNotExist(err) {
		t.Fatal("file outside subdir copied")
	}
	ld, err := LocalDigest(Source{Type: TypeLocal, URI: src, Subdir: "project"})
	if err != nil || ld != res.Digest {
		t.Fatalf("LocalDigest %s %v != %s", ld, err, res.Digest)
	}
	if d, err := Check(dest); err != nil || d != res.Digest {
		t.Fatalf("Check %s %v", d, err)
	}
	// Change the source: the digest changes and re-materialising replaces it.
	writeFiles(t, src, map[string]string{"project/site.yml": "- hosts: web\n"})
	ld2, _ := LocalDigest(Source{Type: TypeLocal, URI: src, Subdir: "project"})
	if ld2 == res.Digest {
		t.Fatal("digest did not change")
	}
	res2, err := f.Materialize(context.Background(), Source{Type: TypeLocal, URI: src, Subdir: "project"}, dest)
	if err != nil || res2.Digest != ld2 {
		t.Fatalf("rematerialise: %v %s", err, res2.Digest)
	}
	if _, err := f.Materialize(context.Background(), Source{Type: TypeLocal, URI: src, Subdir: "../x"}, dest); err == nil {
		t.Fatal("expected subdir error")
	}
	if err := os.RemoveAll(dest); err != nil {
		t.Fatal(err)
	}
	if _, err := Check(dest); !errors.Is(err, ErrNotMaterialised) {
		t.Fatalf("Check after removal: %v", err)
	}
}

func TestDigestStable(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	files := map[string]string{"x/a.txt": "1", "b.txt": "2"}
	writeFiles(t, a, files)
	writeFiles(t, b, files)
	if err := os.MkdirAll(filepath.Join(b, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	da, _ := Digest(a)
	db, _ := Digest(b)
	if da != db {
		t.Fatal("empty directory changed the digest")
	}
}

// makeRepo creates a repository with go-git: commit 1 on master tagged v1
// (annotated), commit 2 on master, branch "feature" at commit 1 plus one
// commit. It returns the path of a bare copy and the commit hashes.
func makeRepo(t *testing.T) (bare string, c1, c2, c3 plumbing.Hash) {
	t.Helper()
	work := t.TempDir()
	repo, err := git.PlainInit(work, false)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	sig := &object.Signature{Name: "t", Email: "t@example.com", When: time.Unix(1700000000, 0)}
	commit := func(files map[string]string, msg string) plumbing.Hash {
		writeFiles(t, work, files)
		for p := range files {
			if _, err := wt.Add(p); err != nil {
				t.Fatal(err)
			}
		}
		h, err := wt.Commit(msg, &git.CommitOptions{Author: sig, Committer: sig})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	c1 = commit(map[string]string{"site.yml": "v1\n", "collections/ns/a/galaxy.yml": "a\n"}, "one")
	if _, err := repo.CreateTag("v1", c1, &git.CreateTagOptions{Tagger: sig, Message: "v1"}); err != nil {
		t.Fatal(err)
	}
	c2 = commit(map[string]string{"site.yml": "v2\n"}, "two")
	if err := wt.Checkout(&git.CheckoutOptions{Hash: c1, Branch: plumbing.NewBranchReferenceName("feature"), Create: true}); err != nil {
		t.Fatal(err)
	}
	c3 = commit(map[string]string{"site.yml": "feature\n"}, "three")
	if err := wt.Checkout(&git.CheckoutOptions{Branch: plumbing.NewBranchReferenceName("master")}); err != nil {
		t.Fatal(err)
	}
	bare = filepath.Join(t.TempDir(), "repo.git")
	if err := os.CopyFS(bare, os.DirFS(filepath.Join(work, ".git"))); err != nil {
		t.Fatal(err)
	}
	return bare, c1, c2, c3
}

func TestGit(t *testing.T) {
	bare, c1, c2, c3 := makeRepo(t)
	f := &Fetcher{}
	for _, tc := range []struct {
		ref, want string
		hash      plumbing.Hash
	}{
		{"", "v2\n", c2},
		{"master", "v2\n", c2},
		{"feature", "feature\n", c3},
		{"v1", "v1\n", c1},
		{c1.String(), "v1\n", c1},
	} {
		t.Run("ref="+tc.ref, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "c")
			res, err := f.Materialize(context.Background(), Source{Type: TypeGit, URI: bare, Ref: tc.ref}, dest)
			if err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, filepath.Join(dest, "site.yml")); got != tc.want {
				t.Fatalf("site.yml = %q", got)
			}
			if res.ResolvedRef != tc.hash.String() {
				t.Fatalf("resolved %s, want %s", res.ResolvedRef, tc.hash)
			}
		})
	}
	dest := filepath.Join(t.TempDir(), "sub")
	res, err := f.Materialize(context.Background(), Source{Type: TypeGit, URI: "file://" + filepath.ToSlash(bare), Ref: "v1", Subdir: "collections/ns/a"}, dest)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dest, "galaxy.yml")); got != "a\n" || res.ResolvedRef != c1.String() {
		t.Fatalf("subdir: %q %s", got, res.ResolvedRef)
	}
	if _, err := f.Materialize(context.Background(), Source{Type: TypeGit, URI: bare, Ref: "nope"}, dest); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("want not found, got %v", err)
	}
}

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, c := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(c)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(c)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestTarball(t *testing.T) {
	archive := tarGz(t, map[string]string{"proj-1.0/site.yml": "tar\n", "proj-1.0/roles/r/x": "r\n"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/proj.tar.gz" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(archive)
	}))
	defer srv.Close()
	f := &Fetcher{HTTPClient: srv.Client()}
	dest := filepath.Join(t.TempDir(), "t")
	res, err := f.Materialize(context.Background(), Source{Type: TypeTarball, URI: srv.URL + "/proj.tar.gz", SHA256: shaHex(archive)}, dest)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dest, "site.yml")); got != "tar\n" {
		t.Fatalf("single root not stripped: %q", got)
	}
	if res.ResolvedRef != "sha256:"+shaHex(archive) {
		t.Fatalf("resolved_ref %s", res.ResolvedRef)
	}
	if _, err := f.Materialize(context.Background(), Source{Type: TypeTarball, URI: srv.URL + "/proj.tar.gz", SHA256: strings.Repeat("0", 64)}, dest); err == nil {
		t.Fatal("want sha mismatch")
	}
	// The failed attempt left the previous content in place.
	if got := readFile(t, filepath.Join(dest, "site.yml")); got != "tar\n" {
		t.Fatal("failed materialise destroyed content")
	}
	if _, err := f.Materialize(context.Background(), Source{Type: TypeTarball, URI: srv.URL + "/missing.tar.gz"}, dest); err == nil {
		t.Fatal("want 404 error")
	}
	evil := tarGz(t, map[string]string{"../evil": "x"})
	p := filepath.Join(t.TempDir(), "evil.tar.gz")
	if err := os.WriteFile(p, evil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Materialize(context.Background(), Source{Type: TypeTarball, URI: p}, dest); err == nil {
		t.Fatal("want traversal error")
	}
}

func TestGalaxy(t *testing.T) {
	artifact := tarGz(t, map[string]string{"MANIFEST.json": "{}", "plugins/modules/m.py": "#\n"})
	mux := http.NewServeMux()
	var srvURL string
	mux.HandleFunc("/api/v3/plugin/ansible/content/published/collections/index/acme/demo/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"highest_version": {"version": "1.2.3"}}`)
	})
	mux.HandleFunc("/api/v3/plugin/ansible/content/published/collections/index/acme/demo/versions/1.2.3/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"version": "1.2.3", "download_url": "%s/download/acme-demo-1.2.3.tar.gz", "artifact": {"sha256": "%s"}}`, srvURL, shaHex(artifact))
	})
	mux.HandleFunc("/download/acme-demo-1.2.3.tar.gz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(artifact) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	srvURL = srv.URL
	f := &Fetcher{HTTPClient: srv.Client()}
	dest := filepath.Join(t.TempDir(), "g")
	res, err := f.Materialize(context.Background(), Source{Type: TypeGalaxy, URI: "acme.demo", Server: srv.URL + "/api/"}, dest)
	if err != nil {
		t.Fatal(err)
	}
	if res.ResolvedRef != "1.2.3" {
		t.Fatalf("resolved %s", res.ResolvedRef)
	}
	if got := readFile(t, filepath.Join(dest, "MANIFEST.json")); got != "{}" {
		t.Fatalf("MANIFEST.json = %q", got)
	}
	if _, err := f.Materialize(context.Background(), Source{Type: TypeGalaxy, URI: "acme.demo", Ref: "9.9.9", Server: srv.URL + "/api/"}, dest); err == nil {
		t.Fatal("want missing version error")
	}
	if _, err := f.Materialize(context.Background(), Source{Type: TypeGalaxy, URI: "nodot", Server: srv.URL + "/api/"}, dest); err == nil {
		t.Fatal("want name error")
	}
}
