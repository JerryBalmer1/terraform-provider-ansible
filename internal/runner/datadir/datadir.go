package datadir

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"
)

// Paths of the files Files renders, relative to the private data dir root.
const (
	SettingsFile      = "env/settings"
	EnvVarsFile       = "env/envvars"
	ExtraVarsFile     = "env/extravars"
	PasswordsFile     = "env/passwords"
	SSHKeyFile        = "env/ssh_key"
	CmdlineFile       = "env/cmdline"
	VaultPasswordFile = "env/vault_password"
	InventoryFile     = "inventory/hosts"
	ProjectDir        = "project"

	// vaultPasswordFromProject is VaultPasswordFile as seen from the
	// ansible-playbook working directory. ansible-runner runs playbooks with
	// cwd = <private_data_dir>/project (verified: artifacts/<ident>/command
	// "cwd": "/runner/project"), so the reference does not depend on where
	// the worker unpacks the private data dir.
	vaultPasswordFromProject = "../" + VaultPasswordFile

	// DefaultVaultID is used when VaultPassword is set and VaultID is empty.
	DefaultVaultID = "default"
)

// ModTime is the modification time stamped on every entry of the rendered
// data dir (and therefore on every zip entry Encode writes). A fixed value
// keeps the transmit stream deterministic.
var ModTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// File modes used for the rendered tree. ansible-runner's worker restores
// these modes when it unpacks the stream.
const (
	DirMode    fs.FileMode = 0o755
	FileMode   fs.FileMode = 0o644
	ExecMode   fs.FileMode = 0o755
	SecretMode fs.FileMode = 0o600
)

// secretFiles are written with SecretMode.
var secretFiles = map[string]bool{
	PasswordsFile:     true,
	SSHKeyFile:        true,
	VaultPasswordFile: true,
}

// Entry is one node of the rendered private data dir.
type Entry struct {
	// Path is forward-slash, relative to the data dir root, without a
	// trailing slash (also for directories).
	Path string
	// Mode is the permission bits, plus fs.ModeDir for directories.
	Mode fs.FileMode
	// Data is the file content (nil for directories).
	Data []byte
}

// IsDir reports whether e is a directory.
func (e Entry) IsDir() bool { return e.Mode&fs.ModeDir != 0 }

// Files renders the private data dir as a path -> content map (regular
// files only; directories are implied).
func (d DataDir) Files() (map[string][]byte, error) {
	entries, err := d.Entries()
	if err != nil {
		return nil, err
	}
	out := make(map[string][]byte, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			out[e.Path] = e.Data
		}
	}
	return out, nil
}

// Entries renders the private data dir including directories and modes, in
// the order ansible-runner's transmit (stream_dir) archives a directory
// tree when its walk is sorted: each directory is visited top-down and
// depth-first; on a visit its files are emitted sorted by name, then its
// subdirectories (as directory entries) sorted by name; then each
// subdirectory is visited in that order. The root itself is not an entry.
func (d DataDir) Entries() ([]Entry, error) {
	files := map[string]Entry{}
	dirs := map[string]bool{}

	add := func(p string, data []byte, mode fs.FileMode) error {
		if !fs.ValidPath(p) || p == "." {
			return fmt.Errorf("datadir: invalid path %q", p)
		}
		if _, dup := files[p]; dup {
			return fmt.Errorf("datadir: duplicate path %q", p)
		}
		if dirs[p] {
			return fmt.Errorf("datadir: %q is both a file and a directory", p)
		}
		files[p] = Entry{Path: p, Mode: mode, Data: data}
		return nil
	}

	settings := d.Settings
	settings.SuppressEnvFiles = true
	b, err := json.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("datadir: settings: %w", err)
	}
	if err := add(SettingsFile, append(b, '\n'), FileMode); err != nil {
		return nil, err
	}

	for _, m := range []struct {
		name string
		v    any
		n    int
	}{
		{EnvVarsFile, d.EnvVars, len(d.EnvVars)},
		{ExtraVarsFile, d.ExtraVars, len(d.ExtraVars)},
		{PasswordsFile, d.Passwords, len(d.Passwords)},
	} {
		if m.n == 0 {
			continue
		}
		b, err := marshalJSONLine(m.v)
		if err != nil {
			return nil, fmt.Errorf("datadir: %s: %w", m.name, err)
		}
		if err := add(m.name, b, modeFor(m.name)); err != nil {
			return nil, err
		}
	}

	if len(d.SSHKey) > 0 {
		if err := add(SSHKeyFile, d.SSHKey, SecretMode); err != nil {
			return nil, err
		}
	}

	cmdline := append([]string(nil), d.Cmdline...)
	if len(d.VaultPassword) > 0 {
		id := d.VaultID
		if id == "" {
			id = DefaultVaultID
		}
		if strings.ContainsAny(id, "@ \t\r\n") {
			return nil, fmt.Errorf("datadir: invalid vault id %q", id)
		}
		if err := add(VaultPasswordFile, d.VaultPassword, SecretMode); err != nil {
			return nil, err
		}
		cmdline = append(cmdline, "--vault-id", id+"@"+vaultPasswordFromProject)
	} else if d.VaultID != "" {
		return nil, errors.New("datadir: VaultID set without VaultPassword")
	}
	if len(cmdline) > 0 {
		if err := add(CmdlineFile, []byte(ShellJoin(cmdline)+"\n"), FileMode); err != nil {
			return nil, err
		}
	}

	if len(d.Inventory) > 0 {
		if err := add(InventoryFile, d.Inventory, FileMode); err != nil {
			return nil, err
		}
	}

	if d.Playbook != "" {
		if !fs.ValidPath(d.Playbook) || d.Playbook == "." {
			return nil, fmt.Errorf("datadir: playbook %q must be a relative path inside project/", d.Playbook)
		}
	}
	if d.Ident != "" && (strings.ContainsAny(d.Ident, `/\`) || d.Ident == "." || d.Ident == "..") {
		return nil, fmt.Errorf("datadir: invalid ident %q", d.Ident)
	}

	if d.Project != nil {
		dirs[ProjectDir] = true
		err := fs.WalkDir(d.Project, ".", func(p string, de fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if p == "." {
				return nil
			}
			full := ProjectDir + "/" + p
			if de.IsDir() {
				dirs[full] = true
				return nil
			}
			info, err := fs.Stat(d.Project, p) // follows symlinks
			if err != nil {
				return err
			}
			switch {
			case info.Mode().IsRegular():
			case info.IsDir():
				return fmt.Errorf("datadir: project/%s: symlinked directories are not supported", p)
			default:
				return fmt.Errorf("datadir: project/%s: unsupported file type %v", p, info.Mode().Type())
			}
			data, err := fs.ReadFile(d.Project, p)
			if err != nil {
				return err
			}
			mode := FileMode
			if info.Mode().Perm()&0o111 != 0 {
				mode = ExecMode
			}
			return add(full, data, mode)
		})
		if err != nil {
			return nil, fmt.Errorf("datadir: project: %w", err)
		}
	}

	// Every parent of a file is a directory.
	for p := range files {
		for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	for p := range dirs {
		if _, clash := files[p]; clash {
			return nil, fmt.Errorf("datadir: %q is both a file and a directory", p)
		}
	}

	// children[dir] lists direct children names of dir ("" is the root).
	type children struct{ files, dirs []string }
	tree := map[string]*children{"": {}}
	get := func(dir string) *children {
		c := tree[dir]
		if c == nil {
			c = &children{}
			tree[dir] = c
		}
		return c
	}
	parent := func(p string) string {
		if dir := path.Dir(p); dir != "." {
			return dir
		}
		return ""
	}
	for p := range files {
		c := get(parent(p))
		c.files = append(c.files, p)
	}
	for p := range dirs {
		c := get(parent(p))
		c.dirs = append(c.dirs, p)
		get(p)
	}

	out := make([]Entry, 0, len(files)+len(dirs))
	var visit func(dir string)
	visit = func(dir string) {
		c := tree[dir]
		sort.Strings(c.files)
		sort.Strings(c.dirs)
		for _, f := range c.files {
			out = append(out, files[f])
		}
		for _, sd := range c.dirs {
			out = append(out, Entry{Path: sd, Mode: fs.ModeDir | DirMode})
		}
		for _, sd := range c.dirs {
			visit(sd)
		}
	}
	visit("")
	return out, nil
}

func modeFor(p string) fs.FileMode {
	if secretFiles[p] {
		return SecretMode
	}
	return FileMode
}

// marshalJSONLine renders v as compact JSON (map keys sorted, no HTML
// escaping) followed by a newline. ansible-runner loads env/* files with a
// YAML/JSON loader, so JSON is always accepted.
func marshalJSONLine(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ShellJoin quotes args like Python's shlex.quote and joins them with
// spaces; ansible-runner splits env/cmdline with shlex.split.
func ShellJoin(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = shellQuote(a)
	}
	return strings.Join(q, " ")
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@%+=:,./-_", r)
		if !ok {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
