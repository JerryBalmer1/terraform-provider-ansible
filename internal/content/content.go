// Package content materialises Ansible project content (playbooks, roles,
// collections) from a local directory, a git repository, a Galaxy collection
// or a tarball into a local directory, and computes a normalised digest of
// the result. Everything runs in-process: git goes through go-git and never
// shells out to a git binary.
package content

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Source types.
const (
	TypeLocal   = "local"
	TypeGit     = "git"
	TypeGalaxy  = "galaxy"
	TypeTarball = "tarball"
)

// Types lists the source types.
var Types = []string{TypeLocal, TypeGit, TypeGalaxy, TypeTarball}

// DefaultGalaxyServer is the public Galaxy API root.
const DefaultGalaxyServer = "https://galaxy.ansible.com/api/"

// Source says where content comes from.
type Source struct {
	Type string
	// URI: local directory; git URL or local repository path; Galaxy
	// collection "namespace.name"; tarball http(s) URL or local file.
	URI string
	// Ref: git branch, tag or commit (default HEAD); Galaxy exact version
	// (default the highest); unused for local and tarball.
	Ref string
	// Subdir selects a directory inside the content (slash-separated).
	Subdir string
	// SHA256 is the expected archive digest (tarball; galaxy checks the
	// server-published digest regardless).
	SHA256 string
	// Server is the Galaxy API root (galaxy only).
	Server string
}

// Result is what Materialize produced.
type Result struct {
	Path        string
	Digest      string
	ResolvedRef string
	// Skipped lists entries that were not materialised (symlinks,
	// submodules), relative to Path.
	Skipped []string
}

// Fetcher materialises sources. The zero value is usable.
type Fetcher struct {
	HTTPClient *http.Client
}

func (f *Fetcher) client() *http.Client {
	if f.HTTPClient != nil {
		return f.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

// DefaultRoot is the default parent directory for materialised content:
// <user cache dir>/terraform-provider-ansible/content.
func DefaultRoot() (string, error) {
	c, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(c, "terraform-provider-ansible", "content"), nil
}

// Materialize fetches src and replaces dest with exactly its content (after
// Subdir selection). dest is created; its parent must be writable. The
// replacement is staged in a sibling directory and swapped in, so a failure
// leaves the previous content in place.
func (f *Fetcher) Materialize(ctx context.Context, src Source, dest string) (*Result, error) {
	if err := validateSubdir(src.Subdir); err != nil {
		return nil, err
	}
	dest, err := filepath.Abs(dest)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(parent, "."+filepath.Base(dest)+".stage-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)

	res := &Result{}
	switch src.Type {
	case TypeLocal:
		err = f.local(src, stage, res)
	case TypeGit:
		err = f.git(ctx, src, stage, res)
	case TypeTarball:
		err = f.tarball(ctx, src, stage, res)
	case TypeGalaxy:
		err = f.galaxy(ctx, src, stage, res)
	default:
		err = fmt.Errorf("unknown source type %q (want one of %s)", src.Type, strings.Join(Types, ", "))
	}
	if err != nil {
		return nil, err
	}
	digest, err := Digest(stage)
	if err != nil {
		return nil, err
	}
	old := dest + ".old"
	_ = os.RemoveAll(old)
	if _, err := os.Stat(dest); err == nil {
		if err := os.Rename(dest, old); err != nil {
			return nil, fmt.Errorf("replace %s: %w", dest, err)
		}
	}
	if err := os.Rename(stage, dest); err != nil {
		_ = os.Rename(old, dest)
		return nil, fmt.Errorf("replace %s: %w", dest, err)
	}
	_ = os.RemoveAll(old)
	res.Path = dest
	res.Digest = digest
	sort.Strings(res.Skipped)
	return res, nil
}

func validateSubdir(s string) error {
	if s == "" {
		return nil
	}
	c := path.Clean(strings.ReplaceAll(s, "\\", "/"))
	if path.IsAbs(c) || c == ".." || strings.HasPrefix(c, "../") || (len(s) > 1 && s[1] == ':') {
		return fmt.Errorf("subdir %q must be a relative path inside the content", s)
	}
	return nil
}

func cleanSubdir(s string) string {
	if s == "" {
		return ""
	}
	c := path.Clean(strings.ReplaceAll(s, "\\", "/"))
	if c == "." {
		return ""
	}
	return c
}

func (f *Fetcher) local(src Source, stage string, res *Result) error {
	root, err := filepath.Abs(src.URI)
	if err != nil {
		return err
	}
	from := root
	if sd := cleanSubdir(src.Subdir); sd != "" {
		from = filepath.Join(root, filepath.FromSlash(sd))
	}
	st, err := os.Stat(from)
	if err != nil {
		return fmt.Errorf("local source: %w", err)
	}
	if !st.IsDir() {
		return fmt.Errorf("local source %s is not a directory", from)
	}
	res.ResolvedRef = root
	return copyTree(from, stage, res)
}

// LocalDigest is the digest the local source would materialise to, read
// without copying. Used at plan time to detect changes in the source.
func LocalDigest(src Source) (string, error) {
	root, err := filepath.Abs(src.URI)
	if err != nil {
		return "", err
	}
	if sd := cleanSubdir(src.Subdir); sd != "" {
		root = filepath.Join(root, filepath.FromSlash(sd))
	}
	return Digest(root)
}

// skipDir reports directories that are never part of content.
func skipDir(name string) bool { return name == ".git" }

func copyTree(from, to string, res *Result) error {
	return filepath.WalkDir(from, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		if de.IsDir() {
			if p != from && skipDir(de.Name()) {
				return fs.SkipDir
			}
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		}
		if !de.Type().IsRegular() {
			res.Skipped = append(res.Skipped, filepath.ToSlash(rel))
			return nil
		}
		info, err := de.Info()
		if err != nil {
			return err
		}
		return copyFile(p, filepath.Join(to, rel), info.Mode().Perm())
	})
}

func copyFile(from, to string, mode fs.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeFile(to, in, mode)
}

func writeFile(to string, r io.Reader, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	if mode == 0 {
		mode = 0o644
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode|0o200)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Digest is the normalised digest of a directory tree: sha256 over the sorted
// "<slash path>\x00<sha256 of content>\n" lines of every regular file,
// excluding .git directories. Modes, timestamps, empty directories and
// symlinks are not part of it, so the same content digests the same on
// Windows and POSIX.
func Digest(dir string) (string, error) {
	type entry struct{ p, sum string }
	var entries []entry
	err := filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if de.IsDir() {
			if p != dir && skipDir(de.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !de.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		fh, err := os.Open(p)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, fh)
		fh.Close()
		if err != nil {
			return err
		}
		entries = append(entries, entry{filepath.ToSlash(rel), hex.EncodeToString(h.Sum(nil))})
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].p < entries[j].p })
	h := sha256.New()
	for _, e := range entries {
		fmt.Fprintf(h, "%s\x00%s\n", e.p, e.sum)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ErrNotMaterialised is returned by Check when the directory is gone.
var ErrNotMaterialised = errors.New("content directory does not exist")

// Check recomputes the digest of a materialised directory.
func Check(dir string) (string, error) {
	st, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ErrNotMaterialised
		}
		return "", err
	}
	if !st.IsDir() {
		return "", ErrNotMaterialised
	}
	return Digest(dir)
}
