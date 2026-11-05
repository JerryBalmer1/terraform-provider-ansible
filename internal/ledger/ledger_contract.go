// Package ledger reads the run ledger written by the provider's
// ansible-runner plugin into the artifacts dir.
//
// CONTRACT FILE (owned by Lane A). Lane E implements Read and owns the plugin
// source; Lane C installs the plugin into the EE using PluginFiles.
package ledger

import "io/fs"

// FileName is the ledger file inside artifacts/<ident>/.
const FileName = "ledger.json"

// Ledger is the decoded ledger.json. Lane E may add fields.
type Ledger struct {
	RunID        string                    `json:"run_id"`
	Ident        string                    `json:"ident"`
	Playbook     string                    `json:"playbook"`
	Status       string                    `json:"status"`
	RC           int                       `json:"rc"`
	Started      string                    `json:"started"`
	Finished     string                    `json:"finished"`
	Stats        map[string]map[string]int `json:"stats"`
	ChangedHosts []string                  `json:"changed_hosts"`
	FailedHosts  []string                  `json:"failed_hosts"`
}

// Signatures every implementation must keep.
type (
	ReadFunc        func(artifactsDir string) (Ledger, error)
	PluginFilesFunc func() (fs.FS, error)
)

var (
	_ ReadFunc        = Read
	_ PluginFilesFunc = PluginFiles
)
