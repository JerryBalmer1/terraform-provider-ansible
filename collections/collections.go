// Package collections embeds the provider-owned Ansible collections so
// ansible_execution_environment can install them into an EE build context.
//
// CONTRACT (build pass 2): HarnessFiles returns the tfansible.harness
// collection tree, rooted at the collection root (galaxy.yml at the FS root).
// Lane C owns the collection content.
package collections

import (
	"embed"
	"io/fs"
)

//go:embed all:ansible_collections/tfansible/harness
var harness embed.FS

// HarnessDir is the collection's path inside this package.
const HarnessDir = "ansible_collections/tfansible/harness"

// HarnessFiles returns the tfansible.harness collection tree.
func HarnessFiles() (fs.FS, error) { return fs.Sub(harness, HarnessDir) }
