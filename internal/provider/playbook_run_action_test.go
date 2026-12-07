package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec/container"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/lineage"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/datadir"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/stream"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

const testImage = "registry.example/ee@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// playbookRunConfig wraps an action config body in a terraform_data trigger.
func playbookRunConfig(body string) string {
	return fmt.Sprintf(`
action "ansible_playbook_run" "test" {
  config {
%s
  }
}

resource "terraform_data" "trigger" {
  input = "x"
  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.ansible_playbook_run.test]
    }
  }
}
`, body)
}

func runTestCase(steps ...resource.TestStep) resource.TestCase {
	return resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		Steps:                    steps,
	}
}

func useFakes(t *testing.T, tgt *fakeTarget) *fakeRecorder {
	t.Helper()
	rec := &fakeRecorder{}
	tgt.rec = rec
	withRunDeps(t, func(d *runDeps) {
		d.encode = rec.encode
		d.decode = fakeDecode
		d.newTarget = func(c runTargetConfig) (exec.Target, error) {
			rec.mu.Lock()
			rec.target = c
			rec.mu.Unlock()
			return tgt, nil
		}
		d.localPlugin = func(context.Context, string) (bool, error) { return false, nil }
	})
	return rec
}

func TestPlaybookRunActionSuccess(t *testing.T) {
	const secret = "s3cr3t-token-value"
	tgt := &fakeTarget{output: scenario(false, secret)}
	rec := useFakes(t, tgt)
	content := writeProject(t)
	artifacts := t.TempDir()

	body := fmt.Sprintf(`
    content       = %q
    playbook      = "site.yml"
    inventory     = "all:\n  hosts:\n    h1:\n    h2:\n"
    run_id        = "web-1"
    artifacts_dir = %q
    target = {
      container = {
        image       = %q
        engine_host = "tcp://127.0.0.1:2375"
        network     = "lab"
      }
    }
    extra_vars        = { app = "web", replicas = 3, nested = { a = [1, 2] } }
    secret_extra_vars = { token = %q }
    become_password   = "hunter2-become"
    ssh_private_key   = "FAKE-ssh-private-key-for-tests\nline-2-without-trailing-newline"
    vault_password    = "vault-pass-123"
    vault_id          = "prod"
    limit             = "web"
    tags              = ["a", "b"]
    skip_tags         = ["slow"]
    start_at_task     = "say hi"
    check_mode        = true
    diff_mode         = true
    forks             = 7
    verbosity         = 2
    host_key_checking = false
    timeouts = { idle = "5m", job = "1h" }
    host_secrets = { h1 = { ansible_password = "host-secret-pw" } }
`, hclPath(content), hclPath(artifacts), testImage, secret)

	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: playbookRunConfig(body),
		Check: func(_ *terraform.State) error {
			return checkSuccessRun(rec, secret, filepath.Join(artifacts, "web-1"))
		},
	}))
}

func checkSuccessRun(rec *fakeRecorder, secret, dir string) error {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	dd := rec.dd
	var errs []error
	check := func(ok bool, format string, args ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf(format, args...))
		}
	}
	check(rec.runs == 1, "runs = %d", rec.runs)
	check(rec.target.Kind == runTargetContainer && rec.target.Network == "lab", "target %+v", rec.target)
	check(rec.opts.Image == testImage && rec.opts.EngineHost == "tcp://127.0.0.1:2375", "opts %+v", rec.opts)
	check(rec.opts.Env[exec.RunIDEnv] == "web-1", "worker env %v", rec.opts.Env)
	check(rec.opts.IdleTimeout > 5*60e9 && rec.opts.JobTimeout > 3600e9, "timeouts %v %v", rec.opts.IdleTimeout, rec.opts.JobTimeout)
	check(dd.Ident == "web-1" && dd.Playbook == "site.yml", "ident/playbook %q %q", dd.Ident, dd.Playbook)
	check(string(dd.Inventory) == "all:\n  hosts:\n    h1:\n    h2:\n", "inventory %q", dd.Inventory)
	check(dd.ExtraVars["app"] == "web" && dd.ExtraVars["replicas"] == int64(3), "extravars %v", dd.ExtraVars)
	_, leaked := dd.ExtraVars["token"]
	check(!leaked, "secret in extravars")
	for k, v := range dd.EnvVars {
		check(!strings.Contains(fmt.Sprint(v), secret) && !strings.Contains(fmt.Sprint(v), "hunter2"), "secret in envvars %s", k)
	}
	check(dd.EnvVars[exec.RunIDEnv] == "web-1" && dd.EnvVars["ANSIBLE_HOST_KEY_CHECKING"] == "false", "envvars %v", dd.EnvVars)
	check(dd.Passwords[runBecomePrompt] == "hunter2-become", "passwords %v", len(dd.Passwords))
	check(strings.HasSuffix(string(dd.SSHKey), "line-2-without-trailing-newline\n"), "ssh key not newline-terminated")
	check(string(dd.VaultPassword) == "vault-pass-123" && dd.VaultID == "prod", "vault")
	check(dd.Kwargs["tags"] == "a,b" && dd.Kwargs["skip_tags"] == "slow" && dd.Kwargs["limit"] == "web" &&
		dd.Kwargs["forks"] == int64(7) && dd.Kwargs["verbosity"] == int64(2), "kwargs %v", dd.Kwargs)
	for _, want := range []string{"--check", "--diff", "--start-at-task", "say hi", "--ask-become-pass", "-e", "@" + runSecretVarsFile} {
		check(slices.Contains(dd.Cmdline, want), "cmdline %q missing %q", dd.Cmdline, want)
	}
	check(dd.Settings.SuppressEnvFiles && dd.Settings.IdleTimeout == 300 && dd.Settings.JobTimeout == 3600, "settings %+v", dd.Settings)
	check(strings.Contains(rec.project[runSecretVarsFile], secret), "secret vars file missing from project: %v", keys(rec.project))
	check(rec.project["site.yml"] != "", "site.yml missing from project")
	check(strings.Contains(rec.project["host_vars/h1/zz-terraform-host-secrets.json"], "host-secret-pw"), "host_secrets file missing: %v", keys(rec.project))
	for k, v := range dd.EnvVars {
		check(!strings.Contains(fmt.Sprint(v), "host-secret-pw"), "host secret in envvars %s", k)
	}

	// Artifacts kept, secrets masked.
	for _, name := range []string{"status", "rc", "stdout"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		check(err == nil, "artifact %s: %v", name, err)
		check(!strings.Contains(string(b), secret), "secret left in artifact %s", name)
	}
	stdout, _ := os.ReadFile(filepath.Join(dir, "stdout"))
	check(strings.Contains(string(stdout), runSecretMask), "stdout not masked: %q", stdout)
	evs, err := lineage.ReadRawEvents(dir)
	check(err == nil && len(evs) > 5, "events %d %v", len(evs), err)
	for _, e := range evs {
		check(!strings.Contains(string(e), secret), "secret left in job event")
	}
	l, x, err := lineage.ReadExtra(dir)
	check(err == nil && l.Status == "successful" && x.Source == lineage.SourceArtifacts, "lineage %+v %v", l, err)
	return errors.Join(errs...)
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestPlaybookRunActionFailure(t *testing.T) {
	useFakes(t, &fakeTarget{output: scenario(true, "nothing-secret"), code: 2})
	content := writeProject(t)
	body := fmt.Sprintf(`
    content       = %q
    playbook      = "site.yml"
    run_id        = "fail-1"
    artifacts_dir = %q
    target = { container = { image = %q } }
`, hclPath(content), hclPath(t.TempDir()), testImage)
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config:      playbookRunConfig(body),
		ExpectError: regexp.MustCompile(`(?s)Playbook run failed.*Failed hosts: h2.*failed: \[h2\] TASK \[fail on h2\]: boom on h2`),
	}))
}

// TestPlaybookRunActionLabels checks that every run hands the target the
// root-run lineage labels, so Cancel can find the worker by root run id.
// It also checks a normal (failed) completion never calls Cancel.
func TestPlaybookRunActionLabels(t *testing.T) {
	tgt := &fakeTarget{output: scenario(true, ""), code: 2}
	rec := useFakes(t, tgt)
	body := fmt.Sprintf(`
    content       = %q
    playbook      = "site.yml"
    run_id        = "lbl-1"
    artifacts_dir = %q
    target = { container = { image = %q } }
`, hclPath(writeProject(t)), hclPath(t.TempDir()), testImage)
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config:      playbookRunConfig(body),
		ExpectError: regexp.MustCompile(`Playbook run failed`),
	}))

	rec.mu.Lock()
	got := rec.opts.Labels
	rec.mu.Unlock()
	want := map[string]string{
		exec.LabelRunID:       "lbl-1",
		exec.LabelRootRunID:   "lbl-1",
		exec.LabelParentRunID: "",
		exec.LabelDepth:       "0",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("labels = %v, want %v", got, want)
	}
	if c := tgt.cancelled(); len(c) != 0 {
		t.Fatalf("Cancel called on a normal completion: %v", c)
	}
}

// runLineageCase runs the action with the fakes and returns the encoded data
// dir's extra vars and the run envelope's payload from events.jsonl.
func runLineageCase(t *testing.T, runID, extra string) (map[string]any, event.RunPayload) {
	t.Helper()
	rec := useFakes(t, &fakeTarget{output: scenario(false, "")})
	artifacts := t.TempDir()
	body := fmt.Sprintf(`
    content       = %q
    playbook      = "site.yml"
    run_id        = %q
    artifacts_dir = %q
    target = { container = { image = %q } }
    extra_vars = { app = "web" }
%s
`, hclPath(writeProject(t)), runID, hclPath(artifacts), testImage, extra)
	resource.UnitTest(t, runTestCase(resource.TestStep{Config: playbookRunConfig(body)}))

	rec.mu.Lock()
	vars := maps.Clone(rec.dd.ExtraVars)
	rec.mu.Unlock()

	f, err := os.Open(filepath.Join(artifacts, runID, runEventStreamFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var e event.Envelope
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("envelope %q: %v", sc.Text(), err)
		}
		if e.Kind != event.KindRun {
			continue
		}
		if e.RunID != runID || e.RootRunID != runID || e.ParentRunID != "" || e.ParentID != "" {
			t.Fatalf("run envelope lineage %+v", e)
		}
		p, err := e.Run()
		if err != nil {
			t.Fatal(err)
		}
		return vars, p
	}
	t.Fatalf("no run envelope in %s (scan error %v)", runEventStreamFile, sc.Err())
	return nil, event.RunPayload{}
}

// TestPlaybookRunActionLineageDefaults checks a root run with max_depth and
// budget unset: the lineage extra vars carry the defaults next to the user's
// extra_vars, and the run envelope carries max_depth and budget.
func TestPlaybookRunActionLineageDefaults(t *testing.T) {
	vars, p := runLineageCase(t, "lin-1", "")
	want := map[string]any{
		exec.ExtraVarRunID:       "lin-1",
		exec.ExtraVarRootRunID:   "lin-1",
		exec.ExtraVarParentRunID: "",
		exec.ExtraVarDepth:       0,
		exec.ExtraVarMaxDepth:    runDefaultMaxDepth,
		exec.ExtraVarBudget:      runDefaultBudget,
		"app":                    "web",
	}
	if !maps.Equal(vars, want) {
		t.Fatalf("extra vars = %v, want %v", vars, want)
	}
	if runDefaultMaxDepth != 3 || runDefaultBudget != 10 {
		t.Fatalf("defaults changed: max_depth %d budget %d", runDefaultMaxDepth, runDefaultBudget)
	}
	if p.Depth != 0 || p.MaxDepth != 3 || p.Budget != 10 || p.Playbook != "site.yml" {
		t.Fatalf("run payload %+v", p)
	}
}

// TestPlaybookRunActionLineageExplicit checks explicit max_depth and budget
// reach the extra vars and the run envelope.
func TestPlaybookRunActionLineageExplicit(t *testing.T) {
	vars, p := runLineageCase(t, "lin-2", "max_depth = 5\n    budget = 2")
	if vars[exec.ExtraVarMaxDepth] != 5 || vars[exec.ExtraVarBudget] != 2 || vars[exec.ExtraVarDepth] != 0 || vars["app"] != "web" {
		t.Fatalf("extra vars = %v", vars)
	}
	if p.MaxDepth != 5 || p.Budget != 2 {
		t.Fatalf("run payload %+v", p)
	}
}

// TestPlaybookRunExecuteCancel checks when execute calls target.Cancel: on a
// target timeout and on context cancellation (with the root run id), never on
// a normal success or failure, and that a failing Cancel is only a warning.
func TestPlaybookRunExecuteCancel(t *testing.T) {
	lin := exec.Lineage{RunID: "c1", RootRunID: "c1", MaxDepth: runDefaultMaxDepth, Budget: runDefaultBudget}
	labels := lin.Labels()
	cases := map[string]struct {
		tgt         *fakeTarget
		cancelCtx   bool
		wantCancels []string
		wantError   string
		wantWarning string
	}{
		"success": {tgt: &fakeTarget{output: scenario(false, "")}},
		"failure": {tgt: &fakeTarget{output: scenario(true, ""), code: 2}, wantError: "Playbook run failed"},
		"timeout": {
			tgt:         &fakeTarget{code: -1, err: &exec.TimeoutError{Kind: exec.TimeoutJob, After: time.Second}},
			wantCancels: []string{"c1"}, wantError: "Playbook run timed out",
		},
		"context cancelled": {
			tgt:       &fakeTarget{block: true},
			cancelCtx: true, wantCancels: []string{"c1"}, wantError: "Playbook run cancelled",
		},
		"cancel fails": {
			tgt:         &fakeTarget{code: -1, err: &exec.TimeoutError{Kind: exec.TimeoutIdle, After: time.Second}, cancelErr: errors.New("engine gone")},
			wantCancels: []string{"c1"}, wantError: "Playbook run timed out", wantWarning: "Could not cancel the aborted run",
		},
		"cancel not implemented": {
			tgt:         &fakeTarget{code: -1, err: &exec.TimeoutError{Kind: exec.TimeoutIdle, After: time.Second}, cancelErr: exec.ErrNotImplemented},
			wantCancels: []string{"c1"}, wantError: "Playbook run timed out",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := &fakeRecorder{}
			tc.tgt.rec = rec
			a := &playbookRunAction{deps: runDependencies}
			a.deps.encode = rec.encode
			a.deps.decode = fakeDecode
			a.deps.newTarget = func(runTargetConfig) (exec.Target, error) { return tc.tgt, nil }

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancelCtx {
				tc.tgt.started = make(chan struct{})
				go func() {
					<-tc.tgt.started
					cancel()
				}()
			}
			resp := &action.InvokeResponse{}
			a.execute(ctx, &runPlan{
				runID: "c1", dir: filepath.Join(t.TempDir(), "c1"),
				dd:      datadir.DataDir{Project: os.DirFS(writeProject(t))},
				opts:    exec.RunOpts{Labels: labels},
				lineage: lin,
				target:  runTargetConfig{Kind: runTargetContainer}, scrub: newRunScrubber(nil),
			}, resp)

			if got := tc.tgt.cancelled(); !slices.Equal(got, tc.wantCancels) {
				t.Errorf("Cancel calls = %v, want %v", got, tc.wantCancels)
			}
			switch {
			case tc.wantError == "" && resp.Diagnostics.HasError():
				t.Errorf("unexpected error: %v", resp.Diagnostics)
			case tc.wantError != "" && (!resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != tc.wantError):
				t.Errorf("first error = %v, want %q", resp.Diagnostics.Errors(), tc.wantError)
			}
			var warned bool
			for _, w := range resp.Diagnostics.Warnings() {
				warned = warned || w.Summary() == "Could not cancel the aborted run"
			}
			if warned != (tc.wantWarning != "") {
				t.Errorf("cancel warning = %v, want %v: %v", warned, tc.wantWarning != "", resp.Diagnostics.Warnings())
			}
		})
	}
}

// TestPlaybookRunReportNamesRootForChild checks that a failed run's read-back
// hint names root_run_id for a spawned child (data "ansible_run" needs it to
// find the child under <artifacts_dir>/<root_run_id>/) and not for the root.
func TestPlaybookRunReportNamesRootForChild(t *testing.T) {
	cases := map[string]struct {
		lin  exec.Lineage
		want string
	}{
		"root": {
			lin:  exec.Lineage{RunID: "top", RootRunID: "top"},
			want: `Read the result with data "ansible_run" (run_id = "top").`,
		},
		"child": {
			lin:  exec.Lineage{RunID: "kid", ParentRunID: "top", RootRunID: "top", Depth: 1},
			want: `Read the result with data "ansible_run" (run_id = "kid", root_run_id = "top").`,
		},
		"grandchild": {
			lin:  exec.Lineage{RunID: "grandkid", ParentRunID: "kid", RootRunID: "top", Depth: 2},
			want: `Read the result with data "ansible_run" (run_id = "grandkid", root_run_id = "top").`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tgt := &fakeTarget{output: scenario(true, ""), code: 2, rec: &fakeRecorder{}}
			a := &playbookRunAction{deps: runDependencies}
			a.deps.encode = tgt.rec.encode
			a.deps.decode = fakeDecode
			a.deps.newTarget = func(runTargetConfig) (exec.Target, error) { return tgt, nil }
			resp := &action.InvokeResponse{}
			status := a.executeRun(context.Background(), &runPlan{
				runID: tc.lin.RunID, dir: filepath.Join(t.TempDir(), "top", tc.lin.RunID),
				dd:      datadir.DataDir{Project: os.DirFS(writeProject(t))},
				opts:    exec.RunOpts{Labels: tc.lin.Labels()},
				lineage: tc.lin,
				target:  runTargetConfig{Kind: runTargetContainer}, scrub: newRunScrubber(nil),
			}, resp)
			if status != "failed" || !resp.Diagnostics.HasError() {
				t.Fatalf("status %q, diagnostics %v", status, resp.Diagnostics)
			}
			d := resp.Diagnostics.Errors()[0]
			if d.Summary() != "Playbook run failed" || !strings.Contains(d.Detail(), tc.want) {
				t.Errorf("error %q: %s\nwant it to contain %s", d.Summary(), d.Detail(), tc.want)
			}
			if name == "root" && strings.Contains(d.Detail(), "root_run_id") {
				t.Errorf("root run's hint names root_run_id: %s", d.Detail())
			}
		})
	}
}

func TestPlaybookRunActionValidation(t *testing.T) {
	withRunDeps(t, func(d *runDeps) { d.goos = "windows" })
	content := hclPath(writeProject(t))
	cases := map[string]struct{ body, want string }{
		"local on windows": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    target = { local = {} }`, content),
			want: `local target is not supported on Windows`,
		},
		"receptor": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    target = { receptor = { endpoint = "tcp://r:1" } }`, content),
			want: `receptor target is not supported yet`,
		},
		"two targets": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    target = { container = { image = %q }, local = {} }`, content, testImage),
			want: `exactly one of target.container`,
		},
		"missing run_id": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    target = { container = { image = %q } }`, content, testImage),
			want: `The argument "run_id" is required`,
		},
		"bad run_id": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "../x"
    target = { container = { image = %q } }`, content, testImage),
			want: `Invalid run_id`,
		},
		"escaping playbook": {
			body: fmt.Sprintf(`content = %q
    playbook = "../site.yml"
    run_id = "t"
    target = { container = { image = %q } }`, content, testImage),
			want: `Invalid playbook path`,
		},
		"bad timeout": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    timeouts = { idle = "soon" }
    target = { container = { image = %q } }`, content, testImage),
			want: `Invalid timeout`,
		},
		"extra_vars not an object": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    extra_vars = ["a"]
    target = { container = { image = %q } }`, content, testImage),
			want: `extra_vars must be an object`,
		},
		"reserved extra_vars key": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    extra_vars = { app = "web", tfansible_budget = 99 }
    target = { container = { image = %q } }`, content, testImage),
			want: `(?s)Reserved variable name in extra_vars.*tfansible_budget`,
		},
		"reserved secret_extra_vars key": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    secret_extra_vars = { tfansible_run_id = "x" }
    target = { container = { image = %q } }`, content, testImage),
			want: `(?s)Reserved variable name in secret_extra_vars.*tfansible_run_id`,
		},
		"negative max_depth": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    max_depth = -1
    target = { container = { image = %q } }`, content, testImage),
			want: `(?s)max_depth.*at least 0`,
		},
		"registry_auth password without username": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    target = { container = { image = %q, registry_auth = { password = "pw-1" } } }`, content, testImage),
			want: `(?s)Missing registry username`,
		},
		"registry_auth username without password": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    target = { container = { image = %q, registry_auth = { username = "ci" } } }`, content, testImage),
			want: `(?s)Missing registry password`,
		},
		"registry_auth server_address only": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    target = { container = { image = %q, registry_auth = { server_address = "registry.example" } } }`, content, testImage),
			want: `(?s)Incomplete registry_auth`,
		},
		"registry_auth empty block": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    target = { container = { image = %q, registry_auth = {} } }`, content, testImage),
			want: `(?s)Incomplete registry_auth`,
		},
		"registry_auth empty username": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    target = { container = { image = %q, registry_auth = { username = "", password = "pw-1" } } }`, content, testImage),
			want: `(?s)Empty registry_auth value.*username must not be empty`,
		},
		"registry_auth empty password": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    target = { container = { image = %q, registry_auth = { username = "ci", password = "" } } }`, content, testImage),
			want: `(?s)Empty registry_auth value.*password must not be empty`,
		},
		"negative budget": {
			body: fmt.Sprintf(`content = %q
    playbook = "site.yml"
    run_id = "t"
    budget = -1
    target = { container = { image = %q } }`, content, testImage),
			want: `(?s)budget.*at least 0`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, runTestCase(resource.TestStep{
				Config:      playbookRunConfig(tc.body),
				ExpectError: regexp.MustCompile(tc.want),
			}))
		})
	}
}

func TestPlaybookRunActionOverlappingVars(t *testing.T) {
	useFakes(t, &fakeTarget{output: scenario(false, "")})
	body := fmt.Sprintf(`
    content  = %q
    playbook = "site.yml"
    run_id   = "overlap"
    artifacts_dir = %q
    extra_vars        = { token = "x" }
    secret_extra_vars = { token = "y-secret" }
    target = { container = { image = %q } }
`, hclPath(writeProject(t)), hclPath(t.TempDir()), testImage)
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config:      playbookRunConfig(body),
		ExpectError: regexp.MustCompile(`set in both extra_vars and secret_extra_vars: token`),
	}))
}

// TestPlaybookRunActionRealCodec drives the real Lane B codec with a
// captured ansible-runner 2.4.3 worker stream (testdata/worker-ok.stream).
func TestPlaybookRunActionRealCodec(t *testing.T) {
	if _, err := stream.Encode(context.Background(), datadir.DataDir{Ident: "probe", Playbook: "x.yml"}); err != nil && strings.Contains(err.Error(), "not implemented") {
		t.Skip("stream codec not implemented yet (Lane B)")
	}
	out, err := os.ReadFile("testdata/worker-ok.stream")
	if err != nil {
		t.Fatal(err)
	}
	tgt := &fakeTarget{output: out}
	withRunDeps(t, func(d *runDeps) {
		d.newTarget = func(runTargetConfig) (exec.Target, error) { return tgt, nil }
	})
	artifacts := t.TempDir()
	body := fmt.Sprintf(`
    content       = %q
    playbook      = "site.yml"
    run_id        = "real-1"
    artifacts_dir = %q
    target = { container = { image = %q } }
`, hclPath(writeProject(t)), hclPath(artifacts), testImage)
	resource.UnitTest(t, runTestCase(resource.TestStep{
		Config: playbookRunConfig(body),
		Check: func(_ *terraform.State) error {
			l, x, err := lineage.ReadExtra(filepath.Join(artifacts, "real-1"))
			if err != nil {
				return err
			}
			if l.Status != "successful" || x.Source != lineage.SourcePlugin || l.RunID != "ok-run" {
				return fmt.Errorf("lineage %+v %+v", l, x)
			}
			return nil
		},
	}))
}

// TestPlaybookRunExecuteProgress calls execute directly to see the progress
// lines (resource.UnitTest does not expose them).
func TestPlaybookRunExecuteProgress(t *testing.T) {
	const secret = "progress-secret"
	tgt := &fakeTarget{output: scenario(true, secret), code: 2}
	rec := &fakeRecorder{}
	tgt.rec = rec
	a := &playbookRunAction{deps: runDependencies}
	a.deps.encode = rec.encode
	a.deps.decode = fakeDecode
	a.deps.newTarget = func(runTargetConfig) (exec.Target, error) { return tgt, nil }

	var progress []string
	resp := &action.InvokeResponse{SendProgress: func(e action.InvokeProgressEvent) { progress = append(progress, e.Message) }}
	p := &runPlan{
		runID:  "p1",
		dir:    filepath.Join(t.TempDir(), "p1"),
		dd:     datadir.DataDir{Ident: "p1", Playbook: "site.yml", Project: os.DirFS(writeProject(t))},
		target: runTargetConfig{Kind: runTargetContainer},
		scrub:  newRunScrubber([]string{secret}),
	}
	a.execute(context.Background(), p, resp)

	for _, want := range []string{"PLAY [all]", "TASK [say hi]", "ok: [h1]", "changed: [h2]", "skipping: [h1]", "failed: [h2]", "PLAY RECAP"} {
		if !slices.Contains(progress, want) {
			t.Errorf("progress missing %q: %q", want, progress)
		}
	}
	for _, line := range progress {
		if strings.Contains(line, secret) {
			t.Errorf("secret in progress: %q", line)
		}
	}
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected an error diagnostic")
	}
	d := resp.Diagnostics.Errors()[0]
	if !strings.Contains(d.Detail(), "failed: [h2] TASK [fail on h2]: boom on h2") || strings.Contains(d.Detail(), secret) {
		t.Fatalf("detail: %s", d.Detail())
	}
	// No lineage plugin in the fake run: a warning, not an error.
	var warned bool
	for _, w := range resp.Diagnostics.Warnings() {
		warned = warned || w.Summary() == "Run lineage unavailable"
	}
	if !warned {
		t.Fatal("missing lineage warning")
	}
}

func TestPlaybookRunExecuteTargetErrors(t *testing.T) {
	cases := map[string]struct {
		err  error
		want string
	}{
		"timeout": {&exec.TimeoutError{Kind: exec.TimeoutIdle, After: 1}, "Playbook run timed out"},
		"broken":  {errors.New("engine exploded"), "Cannot read the worker output stream"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			// The target fails before producing any output.
			tgt := &fakeTarget{output: nil, code: -1, err: tc.err}
			a := &playbookRunAction{deps: runDependencies}
			rec := &fakeRecorder{}
			a.deps.encode = rec.encode
			a.deps.decode = fakeDecode
			a.deps.newTarget = func(runTargetConfig) (exec.Target, error) { return tgt, nil }
			resp := &action.InvokeResponse{}
			a.execute(context.Background(), &runPlan{
				runID: "e1", dir: filepath.Join(t.TempDir(), "e1"),
				dd:     datadir.DataDir{Project: os.DirFS(writeProject(t))},
				target: runTargetConfig{Kind: runTargetContainer}, scrub: newRunScrubber(nil),
			}, resp)
			if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != tc.want {
				t.Fatalf("diags: %v", resp.Diagnostics)
			}
		})
	}
}

func TestRunScrubberAndOverlay(t *testing.T) {
	s := newRunScrubber([]string{"abc", `pa"ss\word`, "-----BEGIN KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n-----END KEY-----"})
	got := s.String(`x pa"ss\word y {"m":"pa\"ss\\word"} MIIEvQIBADANBgkqhkiG9w0BAQEFAASC abc`)
	if strings.Contains(got, "pa") || strings.Contains(got, "MIIEv") || !strings.Contains(got, "abc") {
		t.Fatalf("scrubbed: %q", got)
	}
	fsys := newRunOverlayFS(os.DirFS(writeProject(t)), map[string][]byte{".secret.json": []byte(`{}`)})
	f, err := fsys.Open(".secret.json")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	_ = f.Close()
	if string(b) != "{}" {
		t.Fatal(string(b))
	}
	// Nested extra files merge into existing and missing directories.
	base := writeProject(t)
	if err := os.MkdirAll(filepath.Join(base, "host_vars"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "host_vars", "web.yml"), []byte("a: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := newRunOverlayFS(os.DirFS(base), map[string][]byte{runHostVarsPath("site.yml", "web"): []byte("{}")})
	var walked []string
	if err := fs.WalkDir(nested, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			walked = append(walked, p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{"host_vars/web/zz-terraform-host-secrets.json", "host_vars/web.yml", "site.yml"}
	if !slices.Equal(walked, want) {
		t.Fatalf("walked %q, want %q", walked, want)
	}
}

// TestPlaybookRunRegistryAuthReachesContainerTarget checks that registry_auth ends up on the
// container target the action builds, and that its password stays out of the error text.
func TestPlaybookRunRegistryAuthReachesContainerTarget(t *testing.T) {
	const pw = "reg-pass-s3cr3t"
	cases := map[string]struct {
		auth string
		want *container.RegistryAuth
	}{
		"set": {
			auth: fmt.Sprintf(`registry_auth = { server_address = "registry.example", username = "ci", password = %q }`, pw),
			want: &container.RegistryAuth{ServerAddress: "registry.example", Username: "ci", Password: pw},
		},
		"unset": {auth: "", want: nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ct := &container.Target{}
			withRunDeps(t, func(d *runDeps) {
				d.newTarget = func(runTargetConfig) (exec.Target, error) { return ct, nil }
			})
			// Nothing listens on port 1, so the run stops at the engine: only the wiring is under test.
			body := fmt.Sprintf(`
    content  = %q
    playbook = "site.yml"
    run_id   = "reg-auth"
    artifacts_dir = %q
    target = { container = { image = %q, engine_host = "tcp://127.0.0.1:1", %s } }`,
				hclPath(writeProject(t)), hclPath(t.TempDir()), testImage, tc.auth)
			resource.UnitTest(t, runTestCase(resource.TestStep{
				Config:      playbookRunConfig(body),
				ExpectError: regexp.MustCompile(`(?s)container target`),
			}))
			if tc.want == nil {
				if ct.RegistryAuth != nil {
					t.Fatalf("RegistryAuth = %+v, want nil", ct.RegistryAuth)
				}
				return
			}
			if ct.RegistryAuth == nil || *ct.RegistryAuth != *tc.want {
				t.Fatalf("RegistryAuth = %+v, want %+v", ct.RegistryAuth, tc.want)
			}
		})
	}
}

// A pull error with the loopback hint is several paragraphs. Both diagnostics that carry a target
// error keep them apart and keep the artifacts line out of the last command.
func TestPlaybookRunTargetErrorHintRendering(t *testing.T) {
	const ref = "127.0.0.1:59007/team/ee:1"
	cause := errors.New(`Error response from daemon: Get "http://127.0.0.1:59007/v2/": dial tcp 127.0.0.1:59007: connect: connection refused`)
	hint := container.LoopbackHint(container.EngineDockerDesktop, ref, cause)
	if hint == "" {
		t.Fatal("no hint for a refused loopback pull")
	}
	targetErr := fmt.Errorf("container target: pull image %s: %w\n\n%s", ref, cause, hint)
	lastCommand := "  'Engine side:'; docker run --rm --network host busybox netstat -tln"
	cases := map[string]struct {
		output  []byte
		summary string
		prefix  string
	}{
		// The stream is empty, as when the pull fails before the worker starts.
		"no output": {nil, "Cannot read the worker output stream", "Run e1 (worker exit code -1): container target: pull image " + ref},
		// A complete stream, then the target reports the error.
		"complete stream": {[]byte(`{"eof": true}` + "\n"), "Playbook run failed to execute", "Run e1 on the container target: container target: pull image " + ref},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tgt := &fakeTarget{output: tc.output, code: -1, err: targetErr}
			a := &playbookRunAction{deps: runDependencies}
			rec := &fakeRecorder{}
			a.deps.encode = rec.encode
			a.deps.decode = fakeDecode
			a.deps.newTarget = func(runTargetConfig) (exec.Target, error) { return tgt, nil }
			resp := &action.InvokeResponse{}
			a.execute(context.Background(), &runPlan{
				runID: "e1", dir: filepath.Join(t.TempDir(), "e1"),
				dd:     datadir.DataDir{Project: os.DirFS(writeProject(t))},
				target: runTargetConfig{Kind: runTargetContainer}, scrub: newRunScrubber(nil),
			}, resp)
			errs := resp.Diagnostics.Errors()
			if len(errs) != 1 || errs[0].Summary() != tc.summary {
				t.Fatalf("diags: %v", resp.Diagnostics)
			}
			detail := errs[0].Detail()
			if !strings.Contains(detail, tc.prefix) {
				t.Errorf("detail lacks %q:\n%s", tc.prefix, detail)
			}
			if !strings.Contains(detail, "connection refused.\n\nHint: the Docker Engine tried to connect to 127.0.0.1:59007") {
				t.Errorf("the hint does not start its own paragraph after the engine error:\n%s", detail)
			}
			if !strings.Contains(detail, lastCommand+"\n\nArtifacts: ") {
				t.Errorf("the artifacts line does not follow the last command after a blank line:\n%s", detail)
			}
			if n := strings.Count(detail, "Hint: "); n != 1 {
				t.Errorf("the hint appears %d times, want once:\n%s", n, detail)
			}
			t.Logf("detail:\n%s", detail)
		})
	}
}
