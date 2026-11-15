package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/itchyny/gojq"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/lineage"
)

// runDataSource is ansible_run: a bounded read-back of a past run from the
// lineage and artifacts on the controller.
type runDataSource struct{}

var (
	_ datasource.DataSource                   = (*runDataSource)(nil)
	_ datasource.DataSourceWithValidateConfig = (*runDataSource)(nil)
)

// NewRunDataSource returns the ansible_run data source.
func NewRunDataSource() datasource.DataSource { return &runDataSource{} }

// runMaxQueryResult caps query_result so a careless query cannot blow up
// the state.
const runMaxQueryResult = 1 << 20

var runStatsType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"ok": types.Int64Type, "changed": types.Int64Type, "failures": types.Int64Type, "unreachable": types.Int64Type,
	"skipped": types.Int64Type, "rescued": types.Int64Type, "ignored": types.Int64Type,
}}

type runDataSourceModel struct {
	RunID            types.String `tfsdk:"run_id"`
	RootRunID        types.String `tfsdk:"root_run_id"`
	ArtifactsDir     types.String `tfsdk:"artifacts_dir"`
	Query            types.String `tfsdk:"query"`
	Found            types.Bool   `tfsdk:"found"`
	Dir              types.String `tfsdk:"dir"`
	Status           types.String `tfsdk:"status"`
	RC               types.Int64  `tfsdk:"rc"`
	Playbook         types.String `tfsdk:"playbook"`
	Started          types.String `tfsdk:"started"`
	Finished         types.String `tfsdk:"finished"`
	LineageSource    types.String `tfsdk:"lineage_source"`
	EventStream      types.String `tfsdk:"event_stream"`
	Stats            types.Map    `tfsdk:"stats"`
	ChangedHosts     types.List   `tfsdk:"changed_hosts"`
	FailedHosts      types.List   `tfsdk:"failed_hosts"`
	UnreachableHosts types.List   `tfsdk:"unreachable_hosts"`
	Lineage          types.String `tfsdk:"lineage"`
	ArtifactData     types.String `tfsdk:"artifact_data"`
	QueryResult      types.String `tfsdk:"query_result"`
}

func (d *runDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_run"
}

func (d *runDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads back a past `ansible_playbook_run` from its artifacts on this controller: status, rc, " +
			"per-host stats and host lists from the run lineage record (`lineage.json`, written by the provider's runner plugin). " +
			"Without a lineage record it rebuilds the same fields from runner's `status` and `rc` files and `job_events`. " +
			"With `root_run_id` it reads any run of a run tree, including the child runs a playbook spawned.\n\n" +
			"Data sources read during plan, before actions run, so this shows the run from the **previous** apply. " +
			"A run that does not exist yet is not an error: `found` is false and the other outputs are null.\n\n" +
			"Outputs derived from event content (`lineage`, `artifact_data`, `query_result`) are sensitive, because tasks can " +
			"put secrets in messages and `set_stats`. Wrap them in `nonsensitive()` when you know they are safe.",
		Attributes: map[string]schema.Attribute{
			"run_id": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "The action's `run_id`. The run is read from `<artifacts_dir>/<run_id>`. " +
					"Set `run_id`, `artifacts_dir`, or both. With `root_run_id`, any run of that run tree: the root, " +
					"or a child or grandchild run the root's playbook spawned.",
			},
			"root_run_id": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "The `run_id` of the run tree's root run (the action's `run_id`). With it, `run_id` names " +
					"any run in that tree (the root itself, a child, a grandchild): the tree is walked from " +
					"`<artifacts_dir>/<root_run_id>` along each run's lineage `children`, and a spawned run is read from " +
					"`<artifacts_dir>/<root_run_id>/<run_id>` (where the action writes it), falling back to " +
					"`<artifacts_dir>/<run_id>`. A run that is not in the tree, or is listed but left no artifacts, is " +
					"`found = false`. Requires `run_id`. Without it, `run_id` is read from `<artifacts_dir>/<run_id>`.",
			},
			"artifacts_dir": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "With `run_id`: the action's `artifacts_dir` (default `.terraform/ansible/runs`). " +
					"Without `run_id`: the run's own directory (`artifacts/<ident>`, holding `status`, `rc`, `job_events`).",
			},
			"query": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "A jq program (gojq) run over the array of the run's job events, sorted by counter. " +
					"`query_result` is a JSON array of every value the program emits. Example: " +
					"`[.[] | select(.event == \"runner_on_ok\") | .event_data.host] | unique`.",
			},
			"found":          schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the run's artifacts exist."},
			"dir":            schema.StringAttribute{Computed: true, MarkdownDescription: "The run directory that was read."},
			"status":         schema.StringAttribute{Computed: true, MarkdownDescription: "`successful`, `failed`, `timeout`, `canceled` or `error`."},
			"rc":             schema.Int64Attribute{Computed: true, MarkdownDescription: "ansible-playbook exit code (254 on timeout or cancel)."},
			"playbook":       schema.StringAttribute{Computed: true, MarkdownDescription: "Playbook path relative to the project."},
			"started":        schema.StringAttribute{Computed: true, MarkdownDescription: "Start time (RFC 3339)."},
			"finished":       schema.StringAttribute{Computed: true, MarkdownDescription: "End time (RFC 3339)."},
			"lineage_source": schema.StringAttribute{Computed: true, MarkdownDescription: "`plugin` (lineage.json) or `artifacts` (rebuilt)."},
			"event_stream": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "Path of the run's event stream, `events.jsonl` in the run directory: one versioned event " +
					"envelope per line (the public `sdk/event` types, JSON Schema in `schema/`) for the run, its plays and its " +
					"tasks. `ansible_playbook_run` writes it; null when the run has none (for example a run from an older " +
					"provider version).",
			},
			"stats": schema.MapAttribute{
				Computed: true, ElementType: runStatsType,
				MarkdownDescription: "Per-host counts from the play recap: `ok`, `changed`, `failures`, `unreachable`, `skipped`, `rescued`, `ignored`.",
			},
			"changed_hosts":     schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Hosts with at least one change."},
			"failed_hosts":      schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Hosts with at least one failed task."},
			"unreachable_hosts": schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Hosts that were unreachable."},
			"lineage": schema.StringAttribute{
				Computed: true, Sensitive: true,
				MarkdownDescription: "The whole lineage as JSON, including `failed_tasks` (host, task, bounded message). Sensitive.",
			},
			"artifact_data": schema.StringAttribute{
				Computed: true, Sensitive: true,
				MarkdownDescription: "Data the playbook published with `ansible.builtin.set_stats`, as JSON (`null` when none). Sensitive.",
			},
			"query_result": schema.StringAttribute{
				Computed: true, Sensitive: true,
				MarkdownDescription: "JSON array of the values `query` emitted (null without `query`). Capped at 1 MiB. Sensitive.",
			},
		},
	}
}

func (d *runDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var m runDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if m.RunID.IsNull() && m.ArtifactsDir.IsNull() {
		resp.Diagnostics.AddError("Missing run selector", "Set run_id, artifacts_dir, or both.")
	}
	if s := m.RunID; !s.IsNull() && !s.IsUnknown() && !runIDPattern.MatchString(s.ValueString()) {
		resp.Diagnostics.AddAttributeError(tfpath.Root("run_id"), "Invalid run_id",
			fmt.Sprintf("run_id must match %s; got %q.", runIDPattern, s.ValueString()))
	}
	if s := m.RootRunID; !s.IsNull() && !s.IsUnknown() && !runIDPattern.MatchString(s.ValueString()) {
		resp.Diagnostics.AddAttributeError(tfpath.Root("root_run_id"), "Invalid root_run_id",
			fmt.Sprintf("root_run_id must match %s; got %q.", runIDPattern, s.ValueString()))
	}
	if r := m.RootRunID; !r.IsNull() && !r.IsUnknown() && m.RunID.IsNull() {
		resp.Diagnostics.AddAttributeError(tfpath.Root("root_run_id"), "root_run_id requires run_id",
			"root_run_id selects a run tree; set run_id to the run of that tree to read (root_run_id itself for the root).")
	}
	if q := m.Query; !q.IsNull() && !q.IsUnknown() {
		if _, err := gojq.Parse(q.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(tfpath.Root("query"), "Invalid jq query", err.Error())
		}
	}
}

func (d *runDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m runDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	dir := m.ArtifactsDir.ValueString()
	if id := m.RunID.ValueString(); id != "" {
		dir = runDir(dir, id)
	}

	strList := types.ListNull(types.StringType)
	m.Dir = types.StringValue(dir)
	m.Found = types.BoolValue(false)
	m.Status, m.Playbook, m.Started, m.Finished, m.LineageSource = types.StringNull(), types.StringNull(), types.StringNull(), types.StringNull(), types.StringNull()
	m.EventStream = types.StringNull()
	m.RC = types.Int64Null()
	m.Stats = types.MapNull(runStatsType)
	m.ChangedHosts, m.FailedHosts, m.UnreachableHosts = strList, strList, strList
	m.Lineage, m.ArtifactData, m.QueryResult = types.StringNull(), types.StringNull(), types.StringNull()

	var (
		l   lineage.Record
		x   lineage.Extra
		err error
	)
	if root := m.RootRunID.ValueString(); root != "" {
		var found bool
		l, x, found, dir, err = runReadTreeNode(m.ArtifactsDir.ValueString(), root, m.RunID.ValueString())
		m.Dir = types.StringValue(dir)
		if err != nil {
			resp.Diagnostics.AddError("Cannot read the run tree", err.Error())
			return
		}
		if !found {
			resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
			return
		}
	} else {
		l, x, err = lineage.ReadExtra(dir)
		if errors.Is(err, fs.ErrNotExist) {
			resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
			return
		}
		if err != nil {
			resp.Diagnostics.AddError("Cannot read the run", err.Error())
			return
		}
	}
	resp.Diagnostics.Append(runFillFound(&m, l, x)...)

	if q := m.Query.ValueString(); q != "" {
		out, err := runQuery(ctx, q, x.Dir)
		if err != nil {
			resp.Diagnostics.AddAttributeError(tfpath.Root("query"), "Query failed", err.Error())
			return
		}
		m.QueryResult = types.StringValue(out)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// runFillFound sets the outputs of a run that was found from its lineage
// record and extra fields. query_result is left to the caller.
func runFillFound(m *runDataSourceModel, l lineage.Record, x lineage.Extra) diag.Diagnostics {
	var diags diag.Diagnostics
	m.Found = types.BoolValue(true)
	m.Dir = types.StringValue(x.Dir)
	m.Status = types.StringValue(l.Status)
	m.RC = types.Int64Value(int64(l.RC))
	m.Playbook = types.StringValue(l.Playbook)
	m.Started = types.StringValue(l.Started)
	m.Finished = types.StringValue(l.Finished)
	m.LineageSource = types.StringValue(x.Source)
	if p := filepath.Join(x.Dir, runEventStreamFile); runIsFile(p) {
		m.EventStream = types.StringValue(p)
	}

	stats := map[string]attr.Value{}
	for host, c := range l.Stats {
		vals := map[string]attr.Value{}
		for _, k := range lineage.Counters {
			vals[k] = types.Int64Value(int64(c[k]))
		}
		obj, d := types.ObjectValue(runStatsType.AttrTypes, vals)
		diags.Append(d...)
		stats[host] = obj
	}
	statsVal, d := types.MapValue(runStatsType, stats)
	diags.Append(d...)
	m.Stats = statsVal
	m.ChangedHosts = runStringList(l.ChangedHosts)
	m.FailedHosts = runStringList(l.FailedHosts)
	m.UnreachableHosts = runStringList(x.UnreachableHosts)

	full := map[string]any{
		"lineage_version":   x.LineageVersion,
		"source":            x.Source,
		"run_id":            l.RunID,
		"ident":             l.Ident,
		"playbook":          l.Playbook,
		"status":            l.Status,
		"rc":                l.RC,
		"started":           l.Started,
		"finished":          l.Finished,
		"stats":             l.Stats,
		"changed_hosts":     l.ChangedHosts,
		"failed_hosts":      l.FailedHosts,
		"unreachable_hosts": x.UnreachableHosts,
		"failed_tasks":      x.FailedTasks,
		"artifact_data":     x.ArtifactData,
	}
	b, _ := json.Marshal(full)
	m.Lineage = types.StringValue(string(b))
	ad, _ := json.Marshal(x.ArtifactData)
	m.ArtifactData = types.StringValue(string(ad))
	return diags
}

// runReadTreeNode reads run runID of the run tree rooted at rootRunID under
// artifactsDir (default runDefaultArtifactsDir) with lineage.ReadTree, which
// looks up a spawned run at <artifactsDir>/<rootRunID>/<runID>, then
// <artifactsDir>/<runID>. found is false, with no error, when the root has no
// artifacts, runID is not in the tree, or runID is listed but left no
// artifacts. dir is the run's directory when found; otherwise where it was
// expected: the missing node's Dir, else <artifactsDir>/<rootRunID> for the
// root and <artifactsDir>/<rootRunID>/<runID> for any other run.
func runReadTreeNode(artifactsDir, rootRunID, runID string) (l lineage.Record, x lineage.Extra, found bool, dir string, err error) {
	if artifactsDir == "" {
		artifactsDir = filepath.FromSlash(runDefaultArtifactsDir)
	}
	dir = filepath.Join(artifactsDir, rootRunID)
	if runID != rootRunID {
		dir = filepath.Join(dir, runID)
	}
	tree, extras, err := lineage.ReadTree(artifactsDir, rootRunID)
	if errors.Is(err, fs.ErrNotExist) {
		return l, x, false, dir, nil
	}
	if err != nil {
		return l, x, false, dir, err
	}
	// The root is the run read from <artifactsDir>/<rootRunID>, whatever
	// run_id its record carries (a rebuilt record has none of its own).
	node, ok := tree, runID == rootRunID
	if !ok {
		node, ok = runFindNode(tree, runID)
	}
	if !ok {
		return l, x, false, dir, nil
	}
	x, ok = extras[runID]
	if node.Missing || !ok {
		return l, lineage.Extra{}, false, node.Dir, nil
	}
	return node.Record, x, true, x.Dir, nil
}

// runFindNode returns the node of t whose Record.RunID is runID.
func runFindNode(t lineage.RunTree, runID string) (lineage.RunTree, bool) {
	if t.Record.RunID == runID {
		return t, true
	}
	for _, c := range t.Children {
		if n, ok := runFindNode(c, runID); ok {
			return n, true
		}
	}
	return lineage.RunTree{}, false
}

func runStringList(in []string) types.List {
	vals := make([]attr.Value, 0, len(in))
	for _, s := range in {
		vals = append(vals, types.StringValue(s))
	}
	return types.ListValueMust(types.StringType, vals)
}

// runQuery runs a jq program over the run's job events.
func runQuery(ctx context.Context, program, dir string) (string, error) {
	q, err := gojq.Parse(program)
	if err != nil {
		return "", err
	}
	code, err := gojq.Compile(q)
	if err != nil {
		return "", err
	}
	raw, err := lineage.ReadRawEvents(dir)
	if err != nil {
		return "", err
	}
	input := make([]any, 0, len(raw))
	for _, r := range raw {
		// gojq takes plain JSON values (numbers as float64).
		var v any
		if err := json.Unmarshal(r, &v); err != nil {
			continue
		}
		input = append(input, v)
	}
	results := []any{}
	size := 0
	iter := code.RunWithContext(ctx, input)
	for {
		v, ok := iter.Next()
		if !ok {
			break
		}
		if err, isErr := v.(error); isErr {
			var halt *gojq.HaltError
			if errors.As(err, &halt) && halt.Value() == nil {
				break
			}
			return "", err
		}
		b, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		size += len(b)
		if size > runMaxQueryResult {
			return "", fmt.Errorf("query result exceeds %d bytes; narrow the query", runMaxQueryResult)
		}
		results = append(results, v)
	}
	b, err := json.Marshal(results)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func runIsFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}
