package lineage

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/events"
)

// ErrNotImplemented is kept for callers written against the pre-Lane-E stub.
var ErrNotImplemented = errors.New("lineage: not implemented")

// ErrNoRun is returned (wrapped, and matching fs.ErrNotExist) when a
// directory holds neither lineage.json nor runner artifacts.
var ErrNoRun = fmt.Errorf("lineage: no run artifacts found: %w", fs.ErrNotExist)

// Sources recorded in Record.Source.
const (
	// SourcePlugin: lineage.json written by the runner plugin.
	SourcePlugin = "plugin"
	// SourceArtifacts: rebuilt from status, rc and job_events because the
	// plugin was not installed where the worker ran.
	SourceArtifacts = "artifacts"
)

// Version is the lineage_version the plugin in this tree writes.
const Version = 1

// FailedTask is one failed or unreachable host result. Msg is bounded (512
// bytes) by the plugin and by the fallback reader.
type FailedTask struct {
	Host        string `json:"host"`
	Task        string `json:"task"`
	Unreachable bool   `json:"unreachable"`
	Msg         string `json:"msg"`
}

// Extra holds the fields Lane E added to the contract's Record. They are
// decoded from the same lineage.json object.
type Extra struct {
	LineageVersion   int            `json:"lineage_version"`
	Source           string         `json:"source"`
	UnreachableHosts []string       `json:"unreachable_hosts"`
	FailedTasks      []FailedTask   `json:"failed_tasks"`
	ArtifactData     map[string]any `json:"artifact_data,omitempty"`
	RunnerVersion    string         `json:"runner_version,omitempty"`
	// MaxDepth is the tfansible_max_depth the run was given (0 when unknown).
	// The plugin writes it next to the contract's depth and budget.
	MaxDepth int `json:"max_depth,omitempty"`
	// Spawns lists the child runs this run spawned, in spawn order, one per
	// tfansible_spawn result. Record.Children holds the same run IDs.
	Spawns []SpawnRecord `json:"spawns"`
	// Dir is the artifacts/<ident> directory the lineage was read from (not
	// part of lineage.json).
	Dir string `json:"-"`
}

// Counter names in Record.Stats[host]. The plugin writes ansible's "dark"
// as "unreachable".
var Counters = []string{"ok", "changed", "failures", "unreachable", "skipped", "rescued", "ignored"}

const maxMsg = 512

// The embed names the shipped files one by one so nothing else under plugin/
// (the test-only testee/ image recipe, editor droppings) reaches user EEs.
// all: is needed for the package directory because of __init__.py; tests
// never write __pycache__ into the source tree (TestPluginFiles checks it).
//
//go:embed plugin/pyproject.toml all:plugin/ansible_runner_lineage
var pluginFS embed.FS

// PluginFiles returns the runner plugin's Python package tree,
// pip-installable from the root of the returned FS (pyproject.toml at the
// root, package ansible_runner_lineage/).
func PluginFiles() (fs.FS, error) {
	return fs.Sub(pluginFS, "plugin")
}

// Read reads the lineage of one run.
//
// artifactsDir is the run's artifact directory (artifacts/<ident>/, the
// directory holding status, rc and job_events). For convenience Read also
// accepts its parent when that parent holds exactly one run directory, so a
// directory produced by the stream decoder works either way.
//
// When lineage.json is present it is decoded; the rc and status artifact files
// override the plugin's rc/status because runner writes them after the
// plugin's last hook. When lineage.json is absent (no plugin in the EE, or
// the local target without the plugin) the lineage is rebuilt from the status
// and rc files and job_events, and Source is SourceArtifacts.
func Read(artifactsDir string) (Record, error) {
	l, _, err := ReadExtra(artifactsDir)
	return l, err
}

// ReadExtra is Read plus the fields beyond the contract's Record.
func ReadExtra(artifactsDir string) (Record, Extra, error) {
	dir, err := resolveDir(artifactsDir)
	if err != nil {
		return Record{}, Extra{}, err
	}
	var (
		l Record
		x Extra
	)
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &l); err != nil {
			return Record{}, Extra{}, fmt.Errorf("lineage: decode %s: %w", filepath.Join(dir, FileName), err)
		}
		if err := json.Unmarshal(raw, &x); err != nil {
			return Record{}, Extra{}, fmt.Errorf("lineage: decode %s: %w", filepath.Join(dir, FileName), err)
		}
		if x.Source == "" {
			x.Source = SourcePlugin
		}
	case errors.Is(err, fs.ErrNotExist):
		l, x, err = rebuild(dir)
		if err != nil {
			return Record{}, Extra{}, err
		}
	default:
		return Record{}, Extra{}, fmt.Errorf("lineage: %w", err)
	}

	if s, ok := readTrim(filepath.Join(dir, "status")); ok {
		l.Status = s
	}
	if s, ok := readTrim(filepath.Join(dir, "rc")); ok {
		if rc, err := strconv.Atoi(s); err == nil {
			l.RC = rc
		}
	}
	if l.Ident == "" {
		l.Ident = filepath.Base(dir)
	}
	if l.RunID == "" {
		l.RunID = l.Ident
	}
	normalise(&l, &x)
	x.Dir = dir
	return l, x, nil
}

// resolveDir returns the run directory: dir itself when it has run files,
// else its only child that does.
func resolveDir(dir string) (string, error) {
	if isRunDir(dir) {
		return dir, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: %s", ErrNoRun, dir)
		}
		return "", fmt.Errorf("lineage: %w", err)
	}
	var runs []string
	for _, e := range entries {
		if e.IsDir() && isRunDir(filepath.Join(dir, e.Name())) {
			runs = append(runs, filepath.Join(dir, e.Name()))
		}
	}
	switch len(runs) {
	case 0:
		return "", fmt.Errorf("%w: %s", ErrNoRun, dir)
	case 1:
		return runs[0], nil
	default:
		return "", fmt.Errorf("lineage: %s holds %d runs; point at one artifacts/<ident> directory", dir, len(runs))
	}
}

func isRunDir(dir string) bool {
	for _, name := range []string{FileName, "status", "rc", "job_events"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

func readTrim(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	s := strings.TrimSpace(string(b))
	return s, s != ""
}

// ReadEvents returns the run's job events sorted by counter. Partial and
// temporary files are skipped.
func ReadEvents(dir string) ([]events.Event, error) {
	raw, err := ReadRawEvents(dir)
	if err != nil {
		return nil, err
	}
	out := make([]events.Event, 0, len(raw))
	for _, r := range raw {
		var ev events.Event
		if err := json.Unmarshal(r, &ev); err != nil {
			continue
		}
		out = append(out, ev)
	}
	return out, nil
}

// ReadRawEvents returns each job event file's JSON, sorted by counter.
func ReadRawEvents(dir string) ([]json.RawMessage, error) {
	evDir := filepath.Join(dir, "job_events")
	entries, err := os.ReadDir(evDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lineage: %w", err)
	}
	type item struct {
		counter int
		name    string
		raw     json.RawMessage
	}
	var items []item
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, "-partial.json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(evDir, name))
		if err != nil {
			return nil, fmt.Errorf("lineage: %w", err)
		}
		b = bytes.TrimSpace(b)
		if !json.Valid(b) {
			continue
		}
		var head struct {
			Counter int `json:"counter"`
		}
		_ = json.Unmarshal(b, &head)
		items = append(items, item{counter: head.Counter, name: name, raw: b})
	}
	slices.SortFunc(items, func(a, b item) int {
		if a.counter != b.counter {
			return a.counter - b.counter
		}
		return strings.Compare(a.name, b.name)
	})
	out := make([]json.RawMessage, len(items))
	for i, it := range items {
		out[i] = it.raw
	}
	return out, nil
}

// eventData is the subset of event_data the fallback reader needs.
type eventData struct {
	Host         string          `json:"host"`
	Task         string          `json:"task"`
	Playbook     string          `json:"playbook"`
	IgnoreErrors bool            `json:"ignore_errors"`
	Res          json.RawMessage `json:"res"`
	ArtifactData map[string]any  `json:"artifact_data"`
	TaskUUID     string          `json:"task_uuid"`
	TaskAction   string          `json:"task_action"`
	PlayUUID     string          `json:"play_uuid"`
}

var statsKeys = map[string]string{
	"ok": "ok", "changed": "changed", "failures": "failures", "dark": "unreachable",
	"skipped": "skipped", "rescued": "rescued", "ignored": "ignored", "processed": "",
}

func rebuild(dir string) (Record, Extra, error) {
	evs, err := ReadEvents(dir)
	if err != nil {
		return Record{}, Extra{}, err
	}
	l := Record{Ident: filepath.Base(dir), Stats: map[string]map[string]int{}}
	x := Extra{LineageVersion: Version, Source: SourceArtifacts}
	for _, ev := range evs {
		if l.Started == "" && ev.Created != "" {
			l.Started = ev.Created
		}
		if ev.Created != "" {
			l.Finished = ev.Created
		}
		var ed eventData
		if len(ev.EventData) > 0 {
			_ = json.Unmarshal(ev.EventData, &ed)
		}
		if l.Playbook == "" && ed.Playbook != "" {
			l.Playbook = ed.Playbook
		}
		switch ev.Event {
		case "playbook_on_stats":
			var m map[string]json.RawMessage
			_ = json.Unmarshal(ev.EventData, &m)
			for key, out := range statsKeys {
				var counts map[string]int
				if err := json.Unmarshal(m[key], &counts); err != nil {
					continue
				}
				for host, n := range counts {
					if l.Stats[host] == nil {
						l.Stats[host] = map[string]int{}
					}
					if out != "" {
						l.Stats[host][out] = n
					}
				}
			}
			x.ArtifactData = ed.ArtifactData
		case "runner_on_ok", "runner_on_failed", "runner_on_unreachable":
			if ev.Event != "runner_on_unreachable" {
				for _, sp := range spawnsFromResult(ed.Res) {
					sp.Task, sp.TaskUUID, sp.TaskAction, sp.PlayUUID, sp.Host = ed.Task, ed.TaskUUID, ed.TaskAction, ed.PlayUUID, ed.Host
					addSpawn(&l, &x, sp)
				}
			}
			if ev.Event == "runner_on_ok" {
				continue
			}
			if ed.IgnoreErrors || len(x.FailedTasks) >= 50 {
				continue
			}
			x.FailedTasks = append(x.FailedTasks, FailedTask{
				Host: ed.Host, Task: ed.Task, Unreachable: ev.Event == "runner_on_unreachable",
				Msg: FailureMsg(ed.Res),
			})
		}
	}
	_, hasStatus := readTrim(filepath.Join(dir, "status"))
	if !hasStatus && len(evs) == 0 {
		return Record{}, Extra{}, fmt.Errorf("%w: %s", ErrNoRun, dir)
	}
	return l, x, nil
}

// FailureMsg extracts a bounded message from a runner_on_failed /
// runner_on_unreachable res object, honouring no_log censoring.
func FailureMsg(res json.RawMessage) string {
	var m map[string]any
	if len(res) == 0 || json.Unmarshal(res, &m) != nil {
		return ""
	}
	if c, ok := m["censored"]; ok {
		return Bound(fmt.Sprint(c))
	}
	for _, k := range []string{"msg", "reason", "stderr", "module_stderr"} {
		switch v := m[k].(type) {
		case nil:
		case string:
			if v != "" {
				return Bound(v)
			}
		default:
			b, _ := json.Marshal(v)
			return Bound(string(b))
		}
	}
	return ""
}

// Bound truncates s to the lineage's message limit.
func Bound(s string) string {
	if len(s) <= maxMsg {
		return s
	}
	cut := maxMsg - 3
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// normalise fills every counter for every host and recomputes the host lists
// from the stats, so plugin and fallback lineages look the same.
func normalise(l *Record, x *Extra) {
	if l.Stats == nil {
		l.Stats = map[string]map[string]int{}
	}
	for host, c := range l.Stats {
		if c == nil {
			c = map[string]int{}
			l.Stats[host] = c
		}
		for _, k := range Counters {
			if _, ok := c[k]; !ok {
				c[k] = 0
			}
		}
	}
	hosts := slices.Sorted(maps.Keys(l.Stats))
	pick := func(counter string) []string {
		out := []string{}
		for _, h := range hosts {
			if l.Stats[h][counter] > 0 {
				out = append(out, h)
			}
		}
		return out
	}
	l.ChangedHosts = pick("changed")
	l.FailedHosts = pick("failures")
	x.UnreachableHosts = pick("unreachable")
	if x.FailedTasks == nil {
		x.FailedTasks = []FailedTask{}
	}
	if x.LineageVersion == 0 {
		x.LineageVersion = Version
	}
	if x.Spawns == nil {
		x.Spawns = []SpawnRecord{}
	}
	// A record written before spawn statuses existed is an accepted spawn.
	for i := range x.Spawns {
		if x.Spawns[i].Status == "" {
			x.Spawns[i].Status = SpawnStatusOK
		}
	}
}
