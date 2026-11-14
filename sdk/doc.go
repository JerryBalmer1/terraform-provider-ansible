// Package sdk is the public boundary of terraform-provider-ansible: the only
// packages other modules (terraform-provider-claude, VS Code tooling, event hub
// consumers) may import. The provider's internal/ packages stay implementation.
//
//   - event:   the versioned event envelope and its per-kind payloads
//   - lineage: the composite run tree (plan > stage > run > play > task, with
//     spawned runs nested under the task or run that spawned them)
//   - plan:    a structured plan a consumer hands over for execution (types and
//     validation only)
//
// The JSON Schema files in ../schema are generated from these types; regenerate
// them with `go generate` in this directory. A test fails when they drift.
//
// This module imports nothing from the provider's internal/ tree and runs
// headless: no Docker, no network.
package sdk

//go:generate go run ./internal/schemagen/cmd/schemagen -out ../schema
