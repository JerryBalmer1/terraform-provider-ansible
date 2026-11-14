package provider

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/builder"
)

func fakeLineage(t *testing.T, fsys fs.FS, err error) {
	t.Helper()
	old := eeLineagePluginFiles
	eeLineagePluginFiles = func() (fs.FS, error) { return fsys, err }
	t.Cleanup(func() { eeLineagePluginFiles = old })
}

var fakeLineageFS = fstest.MapFS{
	"pyproject.toml":         {Data: []byte("[project]\nname = \"tf-lineage\"\nversion = \"0.0.0\"\n")},
	"tf_lineage/__init__.py": {Data: []byte("def status_handler(c, s): pass\ndef event_handler(c, e): pass\n")},
}

func slash(p string) string { return filepath.ToSlash(p) }

// checkContextOnDisk asserts the files exist and context_sha256 matches the
// tree on disk.
func checkContextOnDisk(name string, files ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s not in state", name)
		}
		dir := rs.Primary.Attributes["context_path"]
		for _, f := range files {
			if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
				return fmt.Errorf("missing %s: %w", f, err)
			}
		}
		got, err := builder.HashDir(dir, "Containerfile")
		if err != nil {
			return err
		}
		if want := rs.Primary.Attributes["context_sha256"]; got != want {
			return fmt.Errorf("context_sha256 %s, disk %s", want, got)
		}
		cf, err := os.ReadFile(filepath.Join(dir, "Containerfile"))
		if err != nil {
			return err
		}
		if string(cf) != rs.Primary.Attributes["containerfile"] {
			return errors.New("Containerfile on disk differs from the containerfile attribute")
		}
		if _, err := builder.ParseDefinition([]byte(rs.Primary.Attributes["definition_yaml"])); err != nil {
			return fmt.Errorf("definition_yaml does not parse as v3: %w", err)
		}
		return nil
	}
}

func TestAccExecutionEnvironmentBasic(t *testing.T) {
	ctxDir := filepath.Join(t.TempDir(), "ctx")
	cfg := fmt.Sprintf(`
data "ansible_requirements" "r" {
  collection {
    name    = "ansible.windows"
    version = "==3.2.0"
  }
  python_package {
    requirement = "pypsrp==0.8.1"
  }
  system_package {
    name     = "krb5-workstation"
    profiles = ["platform:rpm"]
  }
}

resource "ansible_execution_environment" "ee" {
  base_image     = "registry.access.redhat.com/ubi9/ubi:9.6"
  ansible_core   = "ansible-core==2.18.6"
  ansible_runner = "ansible-runner==2.4.1"
  python_interpreter = {
    package_system = "python3.12"
    python_path    = "/usr/bin/python3.12"
  }
  requirements = data.ansible_requirements.r
  additional_build_steps = {
    append_final = ["RUN echo user-step"]
  }
  context_path = %q
}
`, slash(ctxDir))
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkContextOnDisk("ansible_execution_environment.ee", "_build/requirements.yml", "_build/requirements.txt", "_build/bindep.txt", "_build/scripts/assemble"),
					resource.TestMatchResourceAttr("ansible_execution_environment.ee", "containerfile", regexp.MustCompile(`(?s)FROM base AS galaxy.*RUN echo user-step\nRUN rm -rf /output`)),
					resource.TestMatchResourceAttr("ansible_execution_environment.ee", "context_sha256", regexp.MustCompile(`^[0-9a-f]{64}$`)),
					resource.TestCheckResourceAttr("ansible_execution_environment.ee", "warnings.#", "0"),
				),
			},
			// Unchanged config: empty plan.
			{Config: cfg, PlanOnly: true},
			// Drift: an edit under context_path is detected on refresh and
			// re-rendered.
			{
				PreConfig: func() {
					if err := os.WriteFile(filepath.Join(ctxDir, "_build", "requirements.txt"), []byte("tampered\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				},
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: cfg,
				Check:  checkContextOnDisk("ansible_execution_environment.ee", "_build/requirements.txt"),
			},
			// Deleted context: re-created.
			{
				PreConfig: func() {
					if err := os.RemoveAll(ctxDir); err != nil {
						t.Fatal(err)
					}
				},
				Config: cfg,
				Check:  checkContextOnDisk("ansible_execution_environment.ee", "_build/requirements.yml"),
			},
		},
	})
	if _, err := os.Stat(filepath.Join(ctxDir, "Containerfile")); !os.IsNotExist(err) {
		t.Fatalf("destroy left the Containerfile: %v", err)
	}
}

func TestAccExecutionEnvironmentExtensions(t *testing.T) {
	fakeLineage(t, fakeLineageFS, nil)
	ctxDir := filepath.Join(t.TempDir(), "ctx")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "ansible_execution_environment" "ee" {
  base_image     = "registry.access.redhat.com/ubi9/ubi-minimal:9.6"
  ansible_core   = "ansible-core==2.18.6"
  ansible_runner = "ansible-runner==2.4.1"
  options = {
    package_manager_path = "/usr/bin/microdnf"
  }
  powershell = {
    modules = [
      { name = "Pester", version = "[5.0.0,6.0.0)" },
    ]
    modules_json = jsonencode([{ name = "PSScriptAnalyzer", version = "1.23.0" }])
  }
  include_lineage_plugin = true
  include_receptor      = true
  additional_build_steps = {
    append_final = ["RUN pwsh -Version"]
  }
  context_path = %q
}
`, slash(ctxDir)),
			Check: resource.ComposeAggregateTestCheckFunc(
				checkContextOnDisk("ansible_execution_environment.ee",
					"_build/tf-ee/powershell/install-pwsh.sh", "_build/tf-ee/powershell/install-modules.ps1",
					"_build/tf-ee/powershell/modules.json", "_build/tf-ee/receptor/install-receptor.sh",
					"_build/lineage_plugin/pyproject.toml", "_build/lineage_plugin/tf_lineage/__init__.py"),
				resource.TestMatchResourceAttr("ansible_execution_environment.ee", "containerfile", regexp.MustCompile(
					`(?s)RUN \$PYCMD -m pip install --no-cache-dir 'dumb-init==1\.2\.5'\n`+
						`COPY _build/tf-ee/powershell/ /tmp/tf-ee-powershell/\n`+
						`RUN /bin/bash /tmp/tf-ee-powershell/install-pwsh\.sh && rm -rf /tmp/tf-ee-powershell\n`+
						`COPY _build/tf-ee/receptor/install-receptor\.sh /tmp/tf-ee-install-receptor\.sh\n`+
						`RUN /bin/bash /tmp/tf-ee-install-receptor\.sh && rm -f /tmp/tf-ee-install-receptor\.sh\n`+
						`COPY _build/lineage_plugin/ /tmp/tf-ee-lineage-plugin/\n`+
						`RUN \$PYCMD -m pip install --no-cache-dir /tmp/tf-ee-lineage-plugin && rm -rf /tmp/tf-ee-lineage-plugin\n`+
						`RUN pwsh -Version\nRUN rm -rf /output\n`)),
				resource.TestMatchResourceAttr("ansible_execution_environment.ee", "definition_yaml", regexp.MustCompile(`src: \.terraform-provider-ansible/lineage_plugin`)),
				func(s *terraform.State) error {
					b, err := os.ReadFile(filepath.Join(ctxDir, "_build", "tf-ee", "powershell", "modules.json"))
					if err != nil {
						return err
					}
					if !strings.Contains(string(b), `"name": "PSScriptAnalyzer"`) || !strings.Contains(string(b), `"repository": "PSGallery"`) {
						return fmt.Errorf("modules.json: %s", b)
					}
					sh, _ := os.ReadFile(filepath.Join(ctxDir, "_build", "tf-ee", "powershell", "install-pwsh.sh"))
					if !strings.Contains(string(sh), eePwshSHA256X64) || !strings.Contains(string(sh), `PWSH_VERSION="7.6.9"`) {
						return fmt.Errorf("install-pwsh.sh not pinned:\n%s", sh)
					}
					return nil
				},
			),
		}},
	})
}

func TestAccExecutionEnvironmentRenderOnly(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{{
			Config: `
resource "ansible_execution_environment" "ee" {
  base_image     = "quay.io/centos/centos:stream9"
  ansible_core   = "ansible-core==2.18.6"
  ansible_runner = "ansible-runner==2.4.1"
  render_only    = true
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("ansible_execution_environment.ee", "context_path"),
				resource.TestMatchResourceAttr("ansible_execution_environment.ee", "containerfile", regexp.MustCompile(`ARG EE_BASE_IMAGE="quay.io/centos/centos:stream9"`)),
				resource.TestMatchResourceAttr("ansible_execution_environment.ee", "definition_yaml", regexp.MustCompile(`(?s)^---\nversion: 3\nimages:\n  base_image:\n    name: quay.io/centos/centos:stream9\n`)),
			),
		}},
	})
}

func TestAccExecutionEnvironmentErrors(t *testing.T) {
	fakeLineage(t, nil, errors.New("lineage: not implemented"))
	base := `
resource "ansible_execution_environment" "ee" {
  base_image     = %q
  ansible_core   = "ansible-core==2.18.6"
  ansible_runner = "ansible-runner==2.4.1"
  render_only    = true
  %s
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{Config: fmt.Sprintf(base, "docker.io/library/ubuntu:24.04", ""), ExpectError: regexp.MustCompile(`Ubuntu-based`)},
			{Config: fmt.Sprintf(base, "python:3.12-slim", ""), ExpectError: regexp.MustCompile(`RPM/dnf`)},
			{Config: fmt.Sprintf(base, "registry.access.redhat.com/ubi9/ubi", ""), ExpectError: regexp.MustCompile(`requires a tag`)},
			{Config: fmt.Sprintf(base, "registry.access.redhat.com/ubi9/ubi:9.6", "include_lineage_plugin = true"), ExpectError: regexp.MustCompile(`(?s)lineage plugin files.*not\s+implemented`)},
			{Config: fmt.Sprintf(base, "registry.access.redhat.com/ubi9/ubi:9.6", `build_arg_defaults = { NOPE = "x" }`), ExpectError: regexp.MustCompile(`NOPE`)},
			{Config: fmt.Sprintf(base, "registry.access.redhat.com/ubi9/ubi:9.6", `additional_build_files = [{ src = "x", dest = "../up" }]`), ExpectError: regexp.MustCompile(`must not be an absolute path`)},
			{Config: fmt.Sprintf(base, "registry.access.redhat.com/ubi9/ubi:9.6", `powershell = { version = "7.6.9", sha256_x64 = "nothex" }`), ExpectError: regexp.MustCompile(`64 lower-case hex`)},
		},
	})
}

func TestCompileEEUnrecognisedBaseWarns(t *testing.T) {
	_, _, w, err := compileEE(eeSpec{BaseImage: "example.com/custom:1", AnsibleCore: "ansible-core", AnsibleRunner: "ansible-runner"}, nil)
	if err != nil || len(w) != 1 || !strings.Contains(w[0], "not a recognised RPM/dnf image") {
		t.Fatalf("w=%v err=%v", w, err)
	}
	for _, img := range []string{"registry.access.redhat.com/ubi9/ubi:9.6", "quay.io/rockylinux/rockylinux:9", "registry.fedoraproject.org/fedora:41",
		"quay.io/ansible/awx-ee:24.6.1", "registry.redhat.io/ansible-automation-platform-25/ee-minimal-rhel9:latest", "ubi9@sha256:" + strings.Repeat("a", 64)} {
		if w, err := checkBaseImage(img); err != nil || w != "" {
			t.Errorf("%s: w=%q err=%v", img, w, err)
		}
	}
}
