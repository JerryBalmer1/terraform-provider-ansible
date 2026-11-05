package stream

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// ErrUnsafePath is returned (wrapped) for zip entries that would land
// outside the artifacts dir.
var ErrUnsafePath = fmt.Errorf("stream: unsafe path in artifacts zip")

// unzipInto extracts an artifacts zip into dir with ansible-runner's
// unstream_dir semantics: entries in central-directory order; an existing
// directory is left alone; files are overwritten; Unix permission bits
// from the external attributes are applied; mtimes are restored. Symlink
// entries are recreated only if their target stays inside dir.
//
// Differences from Python: the DOS timestamp is interpreted as UTC (the
// worker writes it in its own local time, which is UTC in EE containers;
// Python reinterprets it in the processing host's local time), and on
// Windows only the read-only bit of the permissions is meaningful.
func unzipInto(data []byte, dir string) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("stream: artifacts zip: %w", err)
	}
	for _, f := range zr.File {
		if err := extractOne(f, dir); err != nil {
			return err
		}
	}
	return nil
}

func safeTarget(dir, name string) (string, error) {
	clean := strings.TrimSuffix(name, "/")
	if clean == "" || strings.Contains(name, `\`) || strings.HasPrefix(name, "/") || path.Clean(clean) != clean {
		return "", fmt.Errorf("%w: %q", ErrUnsafePath, name)
	}
	local := filepath.FromSlash(clean)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("%w: %q", ErrUnsafePath, name)
	}
	return filepath.Join(dir, local), nil
}

func extractOne(f *zip.File, dir string) error {
	target, err := safeTarget(dir, f.Name)
	if err != nil {
		return err
	}
	mode := f.Mode() // decodes Unix mode for create_system 3
	mtime := time.Date(f.Modified.Year(), f.Modified.Month(), f.Modified.Day(),
		f.Modified.Hour(), f.Modified.Minute(), f.Modified.Second(), 0, time.UTC)

	switch {
	case mode&fs.ModeSymlink != 0:
		link, err := readAll(f)
		if err != nil {
			return err
		}
		dest := string(link)
		resolved := path.Join(path.Dir(strings.TrimSuffix(f.Name, "/")), dest)
		if path.IsAbs(dest) || strings.Contains(dest, `\`) || !filepath.IsLocal(filepath.FromSlash(resolved)) {
			return fmt.Errorf("%w: symlink %q -> %q", ErrUnsafePath, f.Name, dest)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		_ = os.Remove(target)
		if err := os.Symlink(filepath.FromSlash(dest), target); err != nil {
			return fmt.Errorf("stream: create symlink %q: %w", f.Name, err)
		}
		return nil

	case mode.IsDir() || strings.HasSuffix(f.Name, "/"):
		if st, err := os.Lstat(target); err == nil && st.IsDir() {
			return nil // pre-existing dirs keep their mode, like Python
		}
		perm := mode.Perm()
		if perm == 0 {
			perm = 0o755
		}
		if err := os.MkdirAll(target, 0o700); err != nil {
			return err
		}
		_ = os.Chmod(target, perm)
		_ = os.Chtimes(target, mtime, mtime)
		return nil

	default:
		if !mode.IsRegular() {
			return fmt.Errorf("stream: artifacts zip: unsupported entry type %v for %q", mode.Type(), f.Name)
		}
		if st, err := os.Lstat(target); err == nil && !st.Mode().IsRegular() {
			// FIFOs (ssh_key_data) and symlinks are removed first, as in Python.
			if err := os.RemoveAll(target); err != nil {
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("stream: artifacts zip %q: %w", f.Name, err)
		}
		perm := mode.Perm()
		if perm == 0 {
			perm = 0o600
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			rc.Close()
			return err
		}
		_, cerr := io.Copy(out, rc)
		rc.Close()
		if err := out.Close(); cerr == nil {
			cerr = err
		}
		if cerr != nil {
			return fmt.Errorf("stream: artifacts zip %q: %w", f.Name, cerr)
		}
		_ = os.Chmod(target, perm)
		_ = os.Chtimes(target, mtime, mtime)
		return nil
	}
}

func readAll(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, 1<<16))
}
