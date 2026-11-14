// Package lineage reads the run lineage record written by the provider's
// ansible-runner plugin into the artifacts dir.
//
// CONTRACT FILE (owned by Lane A). Lane C (pass 2) implements Read, Tree and
// the plugin; ansible_execution_environment installs the plugin via
// PluginFiles.
package lineage

import "io/fs"

// FileName is the lineage file inside artifacts/<ident>/.
const FileName = "lineage.json"

// Record is the decoded lineage.json. Extra fields live in Extra (ReadExtra).
//
// Build pass 2 added lineage: ParentRunID ("" for a root), RootRunID (equal
// to RunID for a root), Depth (0 for a root), Budget (what the run was
// given), and Children (run IDs of runs spawned from this one, in spawn
// order). The plugin reads them from the tfansible_* extra variables
// (exec.ExtraVar*), never from the environment.
type Record struct {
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

	ParentRunID string   `json:"parent_run_id"`
	RootRunID   string   `json:"root_run_id"`
	Depth       int      `json:"depth"`
	Budget      int      `json:"budget"`
	Children    []string `json:"children"`
}

// RunTree is one run and its descendants. (The brief named both this type
// and the function "Tree"; Go cannot have both, so the type is RunTree.)
type RunTree struct {
	Record Record `json:"lineage"`
	// Dir is the run's artifacts/<ident> directory on the controller.
	Dir string `json:"dir"`
	// Children in Record.Children order. A child listed in the lineage whose
	// artifacts are missing appears with only Record.RunID set and Missing.
	Children []RunTree `json:"children"`
	Missing  bool      `json:"missing,omitempty"`
}

// Signatures every implementation must keep.
type (
	ReadFunc        func(artifactsDir string) (Record, error)
	PluginFilesFunc func() (fs.FS, error)
	// TreeFunc walks the run rootRunID under artifactsRoot (the directory
	// that holds one sub-directory per run_id, i.e. the action's
	// artifacts_dir) and its descendants.
	TreeFunc func(artifactsRoot, rootRunID string) (RunTree, error)
)

var (
	_ ReadFunc        = Read
	_ PluginFilesFunc = PluginFiles
	_ TreeFunc        = Tree
)
