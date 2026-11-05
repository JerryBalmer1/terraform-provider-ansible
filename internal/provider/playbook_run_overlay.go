package provider

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing/fstest"
	"time"
)

// runOverlayFS is the project tree plus extra in-memory files (the secret
// extra vars file, host_secrets host_vars files). Extra files may sit in
// directories the project lacks or already has; directory listings merge
// both. Encoders that walk with fs.WalkDir / fs.ReadDir see the extra files;
// nothing is written to the controller disk.
type runOverlayFS struct {
	base  fs.FS
	extra fstest.MapFS
}

var (
	_ fs.ReadDirFS = runOverlayFS{}
	_ fs.StatFS    = runOverlayFS{}
)

func newRunOverlayFS(base fs.FS, files map[string][]byte) fs.FS {
	if len(files) == 0 {
		return base
	}
	m := fstest.MapFS{}
	for name, data := range files {
		m[name] = &fstest.MapFile{Data: data, Mode: 0o600, ModTime: time.Now()}
	}
	return runOverlayFS{base: base, extra: m}
}

// inExtra reports whether name is an extra file or a directory holding one.
func (o runOverlayFS) inExtra(name string) bool {
	if _, ok := o.extra[name]; ok {
		return true
	}
	if name == "." {
		return true
	}
	for n := range o.extra {
		if strings.HasPrefix(n, name+"/") {
			return true
		}
	}
	return false
}

func (o runOverlayFS) Open(name string) (fs.File, error) {
	if _, ok := o.extra[name]; ok {
		return o.extra.Open(name)
	}
	f, err := o.base.Open(name)
	if err != nil && errors.Is(err, fs.ErrNotExist) && o.inExtra(name) {
		return o.extra.Open(name)
	}
	return f, err
}

func (o runOverlayFS) Stat(name string) (fs.FileInfo, error) {
	if _, ok := o.extra[name]; ok {
		return fs.Stat(o.extra, name)
	}
	info, err := fs.Stat(o.base, name)
	if err != nil && errors.Is(err, fs.ErrNotExist) && o.inExtra(name) {
		return fs.Stat(o.extra, name)
	}
	return info, err
}

func (o runOverlayFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(o.base, name)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) || !o.inExtra(name) {
			return nil, err
		}
		entries = nil
	}
	if !o.inExtra(name) {
		return entries, nil
	}
	extra, err := fs.ReadDir(o.extra, name)
	if err != nil {
		return nil, err
	}
	for _, e := range extra {
		idx := slices.IndexFunc(entries, func(b fs.DirEntry) bool { return b.Name() == e.Name() })
		switch {
		case idx < 0:
			entries = append(entries, e)
		case !e.IsDir():
			entries[idx] = e // an extra file replaces a same-named project file
		}
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}

// runHostVarsPath is where host_secrets for host go: host_vars/<host>/ next
// to the playbook (ansible loads playbook-adjacent host_vars, and a
// host_vars/<host>/ directory merges with any host_vars/<host>.yml file).
func runHostVarsPath(playbook, host string) string {
	return path.Join(path.Dir(playbook), "host_vars", host, "zz-terraform-host-secrets.json")
}
