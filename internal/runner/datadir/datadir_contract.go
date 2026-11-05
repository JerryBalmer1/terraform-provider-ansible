// Package datadir builds an ansible-runner private data directory in memory.
//
// CONTRACT FILE (owned by Lane A). Lane B implements Files in other files of
// this package.
//
// Secrets rule: secrets never go into env/envvars or env/extravars. They go
// into env/passwords (prompt regex -> answer), a vault password file, or
// env/ssh_key. Settings.SuppressEnvFiles is always written as true.
//
// Correction (build pass 1, measured on ansible-runner 2.4.3):
// suppress_env_files in env/settings has no effect; runner reads it only as
// the transmit kwarg (stream.Encode always sends it), and even then it only
// stops runner writing kwargs-supplied secrets into env/. It does NOT stop the
// worker environment leaking into the "starting" status and
// artifacts/<ident>/command, so callers must never persist either.
package datadir

import "io/fs"

// DataDir is the in-memory private data dir.
type DataDir struct {
	// Project is the project/ tree (playbooks, roles, collections).
	Project fs.FS
	// Inventory is written as inventory/hosts.
	Inventory []byte
	// EnvVars -> env/envvars. Never secrets.
	EnvVars map[string]any
	// ExtraVars -> env/extravars.
	ExtraVars map[string]any
	// Passwords -> env/passwords (prompt regex -> response).
	Passwords map[string]string
	// SSHKey -> env/ssh_key.
	SSHKey []byte
	// Cmdline -> env/cmdline (extra ansible-playbook arguments).
	Cmdline []string
	// Settings -> env/settings.
	Settings Settings

	// Fields below were added by Lane A at contract time (not in the brief);
	// the transmit header and vault handling need them.

	// Ident is the runner ident (artifacts/<ident>/).
	Ident string
	// Playbook is the playbook path relative to project/.
	Playbook string
	// VaultPassword, if set, is written to a file in the data dir (never
	// env/envvars) and referenced with --vault-id <VaultID>@<file> (VaultID
	// defaults to "default").
	VaultPassword []byte
	VaultID       string
	// Kwargs are extra runner.run() kwargs sent in the transmit header
	// (limit, tags, skip_tags, forks, verbosity, ...).
	Kwargs map[string]any
}

// Settings maps to env/settings.
type Settings struct {
	IdleTimeout        int  `json:"idle_timeout,omitempty"`
	JobTimeout         int  `json:"job_timeout,omitempty"`
	PexpectTimeout     int  `json:"pexpect_timeout,omitempty"`
	SuppressAnsiOutput bool `json:"suppress_ansi_output,omitempty"`
	SuppressOutputFile bool `json:"suppress_output_file,omitempty"`
	// SuppressEnvFiles is always written as true regardless of this value
	// (it has no effect from env/settings in runner 2.4.3; see package doc).
	SuppressEnvFiles bool `json:"suppress_env_files"`
}

// FilesFunc is the signature of DataDir.Files: the private data dir as a
// forward-slash path -> bytes map relative to the data dir root.
type FilesFunc func(DataDir) (map[string][]byte, error)

var _ FilesFunc = DataDir.Files
