package provider

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/builder"
)

// TestExecutionEnvironmentDockerBuild builds a real image from a rendered
// context (UBI 9, Python 3.12, a collection, PowerShell plus a module,
// receptor and a stand-in lineage plugin) and probes it. Opt-in:
// ANSIBLE_EE_BUILD=1. Needs docker and network access
// (registry.access.redhat.com, PyPI, Galaxy, GitHub releases, PSGallery).
// Takes several minutes.
// buildProgressArgs is the progress flag for `docker build`. `--progress=plain` belongs to BuildKit;
// the classic builder, which the Podman CI jobs select with DOCKER_BUILDKIT=0 because Podman's
// compat API has no BuildKit endpoint, rejects it with "unknown flag: --progress" (CI run
// 47877620239). It only changes how the log is printed, so it is left out in that case.
func buildProgressArgs() []string {
	if os.Getenv("DOCKER_BUILDKIT") == "0" {
		return nil
	}
	return []string{"--progress=plain"}
}

func TestExecutionEnvironmentDockerBuild(t *testing.T) {
	if os.Getenv("ANSIBLE_EE_BUILD") == "" {
		t.Skip("set ANSIBLE_EE_BUILD=1 to build an EE image with docker")
	}
	plugin := fstest.MapFS{
		"pyproject.toml": {Data: []byte(`[build-system]
requires = ["setuptools>=61"]
build-backend = "setuptools.build_meta"

[project]
name = "tf-lineage-standin"
version = "0.0.1"

[project.entry-points."ansible_runner.plugins"]
tf_lineage_standin = "tf_lineage_standin"
`)},
		"tf_lineage_standin/__init__.py": {Data: []byte("def status_handler(runner_config, status_data):\n    pass\n\n\ndef event_handler(runner_config, event_data):\n    pass\n")},
	}
	req, err := renderRequirements(requirementsInput{
		Collections: []reqCollection{{Name: "ansible.posix", Version: "==2.0.0"}},
		Python:      []reqPython{{Requirement: "jmespath==1.0.1"}},
		System:      []reqSystem{{Name: "openssh-clients", Profiles: []string{"platform:rpm"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	spec := eeSpec{
		BaseImage:        "registry.access.redhat.com/ubi9/ubi:9.6",
		AnsibleCore:      "ansible-core==2.18.6",
		AnsibleRunner:    "ansible-runner==2.4.1",
		PythonPackageSys: "python3.12",
		PythonPath:       "/usr/bin/python3.12",
		RequirementsYML:  req.RequirementsYML,
		RequirementsTXT:  req.RequirementsTXT,
		BindepTXT:        req.BindepTXT,
		PowerShell:       &eePowerShell{Modules: []eePSModule{{Name: "Pester", Version: "[5.0.0,6.0.0)"}}},
		IncludeLineage:   true,
		IncludeReceptor:  true,
	}
	def, opts, _, err := compileEE(spec, func() (fs.FS, error) { return plugin, nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := builder.Render(def, opts)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "ctx")
	if err := ctx.WriteTo(dir); err != nil {
		t.Fatal(err)
	}
	tag := "tfpa-ee-buildtest:" + ctx.SHA256()[:12]
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	t.Logf("build:\n%s", run(append(append([]string{"build"}, buildProgressArgs()...), "-f", filepath.Join(dir, "Containerfile"), "-t", tag, dir)...))
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "-f", tag).Run() })

	probe := `set -e
id -u
ansible --version | head -1
ansible-runner --version
ansible-galaxy collection list ansible.posix | tail -1
/usr/bin/python3.12 -c "import jmespath, tf_lineage_standin; print('python deps ok')"
/usr/bin/python3.12 -c "from importlib.metadata import entry_points; print(sorted(e.name for e in entry_points(group='ansible_runner.plugins')))"
receptor --version
ssh -V 2>&1
pwsh -NoLogo -NoProfile -Command '$PSVersionTable.PSVersion.ToString(); (Get-InstalledPSResource -Name Pester -Scope AllUsers).Version.ToString()'
`
	// Through the image's entrypoint, which adds the passwd entry and HOME
	// for the non-root UID, as it does for real runs.
	out := run("run", "--rm", tag, "/bin/bash", "-c", probe)
	t.Logf("probe:\n%s", out)
	for _, want := range []string{"1000", "ansible [core 2.18.6]", "2.4.1", "ansible.posix 2.0.0", "python deps ok", "tf_lineage_standin", eeReceptorVersion, "OpenSSH", eePwshDefaultVersion, "5."} {
		if !strings.Contains(out, want) {
			t.Errorf("probe output lacks %q", want)
		}
	}
}
