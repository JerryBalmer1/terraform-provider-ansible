package builder

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// The rendered context owns exactly these entries of a context directory:
// the instruction file and the _build/ tree. Other files in the directory
// are neither removed nor hashed.
func ownedRoots(containerfileName string) []string {
	return []string{containerfileName, UserContentSubfolder}
}

// SHA256 is the context digest: sha256 over the sorted list of
// "<relative slash path>\x00<sha256 hex of content>\n" lines. File modes are
// not part of it (Windows cannot represent them).
func (c *Context) SHA256() string {
	sums := make(map[string]string, len(c.Files))
	for p, f := range c.Files {
		s := sha256.Sum256(f.Data)
		sums[p] = hex.EncodeToString(s[:])
	}
	return treeDigest(sums)
}

func treeDigest(sums map[string]string) string {
	paths := make([]string, 0, len(sums))
	for p := range sums {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		fmt.Fprintf(h, "%s\x00%s\n", p, sums[p])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// WriteTo writes the context into dir, first removing the instruction file
// and _build/ that a previous render left there, so the directory holds
// exactly this render.
func (c *Context) WriteTo(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := RemoveRendered(dir, c.ContainerfileName); err != nil {
		return err
	}
	for _, p := range c.Paths() {
		f := c.Files[p]
		dst := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		mode := f.Mode
		if mode == 0 {
			mode = 0o644
		}
		if err := os.WriteFile(dst, f.Data, mode); err != nil {
			return err
		}
	}
	return nil
}

// RemoveRendered deletes the instruction file and _build/ from dir.
func RemoveRendered(dir, containerfileName string) error {
	for _, r := range ownedRoots(containerfileName) {
		if err := os.RemoveAll(filepath.Join(dir, r)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// HashDir recomputes SHA256 for a context directory on disk, over the same
// entries WriteTo writes. A missing directory or instruction file returns
// fs.ErrNotExist.
func HashDir(dir, containerfileName string) (string, error) {
	if containerfileName == "" {
		containerfileName = DefaultOutputFilename
	}
	sums := map[string]string{}
	b, err := os.ReadFile(filepath.Join(dir, containerfileName))
	if err != nil {
		return "", err
	}
	s := sha256.Sum256(b)
	sums[containerfileName] = hex.EncodeToString(s[:])
	root := filepath.Join(dir, UserContentSubfolder)
	err = filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == root {
				return fs.SkipDir
			}
			return err
		}
		if de.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s := sha256.Sum256(b)
		sums[path.Clean(strings.ReplaceAll(rel, "\\", "/"))] = hex.EncodeToString(s[:])
		return nil
	})
	if err != nil {
		return "", err
	}
	return treeDigest(sums), nil
}
