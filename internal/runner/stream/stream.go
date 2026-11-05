package stream

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"sort"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/datadir"
)

// transmitKwargs is the kwargs object `ansible-runner transmit` (2.4.3)
// sends, in the CLI's order and with the CLI's defaults (see
// testdata/basic/transmit.bin). Encode sends the same keys so the worker
// sees exactly what it sees from the official CLI; DataDir.Kwargs override
// values in place and unknown keys are appended in sorted order.
var transmitKwargs = []pyKV{
	{"ident", nil},
	{"binary", nil},
	{"playbook", nil},
	{"module", nil},
	{"module_args", nil},
	{"host_pattern", nil},
	{"verbosity", nil},
	{"quiet", false},
	{"rotate_artifacts", 0},
	{"json_mode", false},
	{"omit_event_data", false},
	{"only_failed_event_data", false},
	{"inventory", nil},
	{"forks", nil},
	{"project_dir", nil},
	{"artifact_dir", nil},
	{"roles_path", nil},
	{"process_isolation", nil},
	{"process_isolation_executable", nil},
	{"process_isolation_path", nil},
	{"process_isolation_hide_paths", nil},
	{"process_isolation_show_paths", nil},
	{"process_isolation_ro_paths", nil},
	{"container_image", nil},
	{"container_volume_mounts", nil},
	{"container_options", nil},
	{"directory_isolation_base_path", nil},
	{"cmdline", nil},
	{"limit", nil},
	{"suppress_env_files", true},
}

// forbiddenKwargs may not be passed through DataDir.Kwargs: either the data
// belongs in a DataDir field (so it lands in env/ files, never in the
// worker's memory-only kwargs and never in env/envvars), or it is not a
// job kwarg at all.
var forbiddenKwargs = map[string]string{
	"private_data_dir":   "set by the worker (--private-data-dir)",
	"streamer":           "not a job kwarg",
	"_input":             "not a job kwarg",
	"_output":            "not a job kwarg",
	"keepalive_seconds":  "a worker option (--keepalive-seconds); transmit strips it",
	"envvars":            "use DataDir.EnvVars",
	"extravars":          "use DataDir.ExtraVars",
	"passwords":          "use DataDir.Passwords",
	"ssh_key":            "use DataDir.SSHKey",
	"settings":           "use DataDir.Settings",
	"cmdline":            "use DataDir.Cmdline",
	"suppress_env_files": "always true",
	"event_handler":      "not serialisable",
	"status_handler":     "not serialisable",
	"artifacts_handler":  "not serialisable",
	"finished_callback":  "not serialisable",
	"cancel_callback":    "not serialisable",
}

// kwargsObject builds the ordered kwargs object for d.
func kwargsObject(d datadir.DataDir) (pyObject, error) {
	obj := make(pyObject, len(transmitKwargs))
	copy(obj, transmitKwargs)
	index := make(map[string]int, len(obj))
	for i, kv := range obj {
		index[kv.Key] = i
	}
	set := func(k string, v any) {
		if i, ok := index[k]; ok {
			obj[i].Value = v
			return
		}
		index[k] = len(obj)
		obj = append(obj, pyKV{k, v})
	}

	extra := make([]string, 0, len(d.Kwargs))
	for k := range d.Kwargs {
		if why, bad := forbiddenKwargs[k]; bad {
			return nil, fmt.Errorf("stream: kwarg %q not allowed: %s", k, why)
		}
		extra = append(extra, k)
	}
	sort.Strings(extra)
	for _, k := range extra {
		set(k, d.Kwargs[k])
	}
	if d.Ident != "" {
		set("ident", d.Ident)
	}
	if d.Playbook != "" {
		set("playbook", d.Playbook)
	}
	return obj, nil
}

// Encode renders d and returns the byte stream `ansible-runner transmit`
// would write for it:
//
//	{"kwargs": {...}}\n
//	{"zipfile": N}\n
//	<base64 of the N-byte zip, standard alphabet, padded, no newlines>
//	{"eof": true}\n
//
// The stream is built in memory (the zip size must precede the payload).
func Encode(ctx context.Context, d datadir.DataDir) (io.Reader, error) {
	b, err := encode(ctx, d, deflate)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(b), nil
}

func encode(ctx context.Context, d datadir.DataDir, compress compressFunc) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	kw, err := kwargsObject(d)
	if err != nil {
		return nil, err
	}
	entries, err := d.Entries()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	zipBytes, err := writeZip(entries, datadir.ModTime, compress)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	header, err := pyDumps(pyObject{{"kwargs", kw}})
	if err != nil {
		return nil, err
	}
	zipLine, _ := pyDumps(pyObject{{"zipfile", len(zipBytes)}})

	var out bytes.Buffer
	out.Grow(len(header) + len(zipLine) + base64.StdEncoding.EncodedLen(len(zipBytes)) + 32)
	out.Write(header)
	out.WriteByte('\n')
	out.Write(zipLine)
	out.WriteByte('\n')
	enc := base64.NewEncoder(base64.StdEncoding, &out)
	_, _ = enc.Write(zipBytes) // writes to a bytes.Buffer cannot fail
	_ = enc.Close()
	out.WriteString(`{"eof": true}` + "\n")
	return out.Bytes(), nil
}
