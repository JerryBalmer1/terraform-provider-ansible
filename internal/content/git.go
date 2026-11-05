package content

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// isLocalRepo reports whether uri names a repository on this machine. Local
// repositories are opened directly (no transport, so no git-upload-pack
// subprocess, which go-git's file:// transport would otherwise start).
func isLocalRepo(uri string) (string, bool) {
	if strings.HasPrefix(uri, "file://") {
		p := strings.TrimPrefix(uri, "file://")
		// file:///C:/x -> C:/x on Windows.
		if len(p) > 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		return filepath.FromSlash(p), true
	}
	if strings.Contains(uri, "://") || strings.HasPrefix(uri, "git@") {
		return "", false
	}
	if st, err := os.Stat(uri); err == nil && st.IsDir() {
		return uri, true
	}
	return "", false
}

func (f *Fetcher) git(ctx context.Context, src Source, stage string, res *Result) error {
	var repo *git.Repository
	var remote bool
	if p, ok := isLocalRepo(src.URI); ok {
		r, err := git.PlainOpenWithOptions(p, &git.PlainOpenOptions{EnableDotGitCommonDir: true})
		if err != nil {
			return fmt.Errorf("open git repository %s: %w", p, err)
		}
		repo = r
	} else {
		tmp, err := os.MkdirTemp("", "tfpa-git-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		r, err := git.PlainCloneContext(ctx, tmp, true, &git.CloneOptions{
			URL:  src.URI,
			Tags: git.AllTags,
		})
		if err != nil {
			return fmt.Errorf("clone %s: %w", src.URI, err)
		}
		repo, remote = r, true
	}
	commit, err := resolveCommit(repo, src.Ref, remote)
	if err != nil {
		return err
	}
	res.ResolvedRef = commit.Hash.String()
	tree, err := commit.Tree()
	if err != nil {
		return err
	}
	if sd := cleanSubdir(src.Subdir); sd != "" {
		tree, err = tree.Tree(sd)
		if err != nil {
			return fmt.Errorf("subdir %q at %s: %w", sd, res.ResolvedRef, err)
		}
	}
	return exportTree(tree, stage, res)
}

// resolveCommit resolves ref as a branch, then a tag, then any revision
// (commit hash). An empty ref is HEAD.
func resolveCommit(repo *git.Repository, ref string, remote bool) (*object.Commit, error) {
	var candidates []string
	if ref == "" {
		candidates = []string{"HEAD"}
	} else {
		if remote {
			candidates = append(candidates, "refs/remotes/origin/"+ref)
		}
		candidates = append(candidates, "refs/heads/"+ref, "refs/tags/"+ref, ref)
	}
	var lastErr error
	for _, c := range candidates {
		h, err := repo.ResolveRevision(plumbing.Revision(c))
		if err != nil {
			lastErr = err
			continue
		}
		if commit, err := repo.CommitObject(*h); err == nil {
			return commit, nil
		}
		if tag, err := repo.TagObject(*h); err == nil {
			if commit, err := tag.Commit(); err == nil {
				return commit, nil
			}
		}
		lastErr = fmt.Errorf("%s does not name a commit", c)
	}
	if ref == "" {
		ref = "HEAD"
	}
	return nil, fmt.Errorf("git ref %q not found as a branch, tag or commit: %w", ref, lastErr)
}

func exportTree(tree *object.Tree, stage string, res *Result) error {
	walker := object.NewTreeWalker(tree, true, nil)
	defer walker.Close()
	for {
		name, entry, err := walker.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch entry.Mode {
		case filemode.Dir:
			continue
		case filemode.Regular, filemode.Deprecated, filemode.Executable:
		default:
			// Symlinks and submodules are not materialised.
			res.Skipped = append(res.Skipped, name)
			continue
		}
		if strings.Contains(name, "..") && hasDotDotPart(name) {
			return fmt.Errorf("refusing tree entry %q", name)
		}
		e := entry
		file, err := tree.TreeEntryFile(&e)
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		r, err := file.Reader()
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if entry.Mode == filemode.Executable {
			mode = 0o755
		}
		err = writeFile(filepath.Join(stage, filepath.FromSlash(name)), r, mode)
		r.Close()
		if err != nil {
			return err
		}
	}
}

func hasDotDotPart(p string) bool {
	for _, part := range strings.Split(path.Clean(p), "/") {
		if part == ".." {
			return true
		}
	}
	return false
}
