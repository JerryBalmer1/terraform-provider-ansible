package provider

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestRenderRequirements(t *testing.T) {
	in := requirementsInput{
		Collections: []reqCollection{
			{Name: "community.general", Version: ">=10.0.0,<11.0.0"},
			{Name: "ansible.windows", Version: "==3.2.0", Source: "hub", Signatures: []string{"https://s/b.asc", "https://s/a.asc"}},
			{Name: "ansible.windows", Version: "==3.2.0", Source: "hub", Signatures: []string{"https://s/a.asc", "https://s/b.asc"}},
			{Name: "git+https://example.com/acme/col.git", Type: "git", Version: strings.Repeat("a", 40)},
		},
		Roles: []reqRole{{Src: "geerlingguy.java", Version: "2.4.0"}, {Src: "git+https://example.com/r.git", Name: "acme.r", Scm: "git"}},
		Python: []reqPython{
			{Requirement: "pywinrm>=0.4.3"},
			{Requirement: "pypsrp[kerberos]==0.8.1 ; python_version >= '3.9'"},
		},
		System: []reqSystem{
			{Name: "krb5-workstation", Profiles: []string{"platform:rpm"}},
			{Name: "gcc", Profiles: []string{"platform:rpm", "compile"}, Version: "== 11.5"},
		},
		PowerShell: []reqPowerShell{{Name: "Pester", Version: "5.6.1"}, {Name: "Az.Accounts", Version: "[3.0.0,4.0.0)", Repository: "PSGallery"}},
		GalaxyServers: []reqGalaxyServer{
			{ID: "hub", URL: "https://console.redhat.com/api/automation-hub/content/published/", AuthURL: "https://sso.example.com/token"},
			{ID: "galaxy", URL: "https://galaxy.ansible.com/"},
		},
		SignaturePolicy: &reqSignaturePolicy{Keyring: "/etc/keyring.kbx", RequiredValidSignatures: "+1", IgnoreSignatureStatusCodes: []string{"NO_PUBKEY"}},
	}
	out, err := renderRequirements(in)
	if err != nil {
		t.Fatal(err)
	}
	wantYML := `---
collections:
  - name: "ansible.windows"
    version: "==3.2.0"
    source: "hub"
    signatures:
      - "https://s/a.asc"
      - "https://s/b.asc"
  - name: "community.general"
    version: ">=10.0.0,<11.0.0"
  - name: "git+https://example.com/acme/col.git"
    version: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    type: "git"
roles:
  - name: "acme.r"
    src: "git+https://example.com/r.git"
    scm: "git"
  - src: "geerlingguy.java"
    version: "2.4.0"
`
	if out.RequirementsYML != wantYML {
		t.Errorf("requirements_yml:\n%s\nwant:\n%s", out.RequirementsYML, wantYML)
	}
	if want := "pypsrp[kerberos]==0.8.1 ; python_version >= '3.9'\npywinrm>=0.4.3\n"; out.RequirementsTXT != want {
		t.Errorf("requirements_txt %q", out.RequirementsTXT)
	}
	if want := "gcc [platform:rpm compile] ==11.5\nkrb5-workstation [platform:rpm]\n"; out.BindepTXT != want {
		t.Errorf("bindep_txt %q", out.BindepTXT)
	}
	if want := `[{"name":"Az.Accounts","version":"[3.0.0,4.0.0)","repository":"PSGallery"},{"name":"Pester","version":"5.6.1"}]`; out.PowerShellModulesJSON != want {
		t.Errorf("powershell json %s", out.PowerShellModulesJSON)
	}
	if !strings.HasPrefix(out.GalaxyCfg, "[galaxy]\nserver_list = hub, galaxy\n\n[galaxy_server.hub]\n") || strings.Contains(out.GalaxyCfg, "token =") {
		t.Errorf("galaxy_cfg %q", out.GalaxyCfg)
	}
	if got := strings.Join(out.GalaxyInstallArgs, " "); got != "--keyring /etc/keyring.kbx --required-valid-signature-count +1 --ignore-signature-status-code NO_PUBKEY" {
		t.Errorf("install args %q", got)
	}
	if got := strings.Join(out.Unpinned, ","); got != "collection:community.general,powershell:Az.Accounts,python:pywinrm,role:acme.r,system:krb5-workstation" {
		t.Errorf("unpinned %s", got)
	}
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "Pester") {
		t.Errorf("warnings %v", out.Warnings)
	}
	// Order of input does not matter.
	rev := in
	rev.Collections = []reqCollection{in.Collections[3], in.Collections[1], in.Collections[0]}
	rev.Python = []reqPython{in.Python[1], in.Python[0]}
	out2, err := renderRequirements(rev)
	if err != nil {
		t.Fatal(err)
	}
	if out2.ContentHash != out.ContentHash || len(out.ContentHash) != 64 {
		t.Errorf("content_hash not order independent: %s vs %s", out.ContentHash, out2.ContentHash)
	}
	empty, _ := renderRequirements(requirementsInput{})
	if empty.RequirementsYML != "" || empty.PowerShellModulesJSON != "[]" || empty.ContentHash == out.ContentHash {
		t.Errorf("empty: %+v", empty)
	}
}

func TestRenderRequirementsErrors(t *testing.T) {
	for name, in := range map[string]requirementsInput{
		"role range":     {Roles: []reqRole{{Src: "a.b", Version: ">=1"}}},
		"bad fqcn":       {Collections: []reqCollection{{Name: "Not-valid"}}},
		"conflict":       {Collections: []reqCollection{{Name: "a.b", Version: "1.0.0"}, {Name: "a.b", Version: "2.0.0"}}},
		"partial hashes": {Python: []reqPython{{Requirement: "a==1", Hashes: []string{"sha256:00"}}, {Requirement: "b==1"}}},
		"pip option":     {Python: []reqPython{{Requirement: "-r other.txt"}}},
		"bindep version": {System: []reqSystem{{Name: "gcc", Version: "latest"}}},
		"server url":     {GalaxyServers: []reqGalaxyServer{{ID: "x", URL: "ftp://x/"}}},
		"sig count":      {SignaturePolicy: &reqSignaturePolicy{RequiredValidSignatures: "many"}},
	} {
		if _, err := renderRequirements(in); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestAccRequirementsDataSource(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: `
data "ansible_requirements" "r" {
  collection {
    name    = "ansible.windows"
    version = "==3.2.0"
  }
  collection {
    name = "community.general"
  }
  role {
    src     = "geerlingguy.java"
    version = "2.4.0"
  }
  python_package {
    requirement = "pypsrp==0.8.1"
  }
  system_package {
    name     = "krb5-workstation"
    profiles = ["platform:rpm"]
  }
  powershell_module {
    name    = "Pester"
    version = "[5.0.0,6.0.0)"
  }
  galaxy_server {
    id  = "galaxy"
    url = "https://galaxy.ansible.com/"
  }
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.ansible_requirements.r", "requirements_txt", "pypsrp==0.8.1\n"),
					resource.TestCheckResourceAttr("data.ansible_requirements.r", "bindep_txt", "krb5-workstation [platform:rpm]\n"),
					resource.TestCheckResourceAttr("data.ansible_requirements.r", "unpinned.#", "3"),
					resource.TestCheckResourceAttr("data.ansible_requirements.r", "unpinned.0", "collection:community.general"),
					resource.TestCheckResourceAttr("data.ansible_requirements.r", "unpinned.1", "powershell:Pester"),
					resource.TestCheckResourceAttr("data.ansible_requirements.r", "unpinned.2", "system:krb5-workstation"),
					resource.TestCheckResourceAttr("data.ansible_requirements.r", "powershell_modules_json", `[{"name":"Pester","version":"[5.0.0,6.0.0)"}]`),
					resource.TestMatchResourceAttr("data.ansible_requirements.r", "requirements_yml", regexp.MustCompile(`(?s)collections:\n  - name: "ansible.windows".*roles:\n  - src: "geerlingguy.java"`)),
					resource.TestMatchResourceAttr("data.ansible_requirements.r", "content_hash", regexp.MustCompile(`^[0-9a-f]{64}$`)),
					resource.TestCheckResourceAttr("data.ansible_requirements.r", "galaxy_install_args.#", "0"),
				),
			},
			{
				Config: `
data "ansible_requirements" "bad" {
  role {
    src     = "a.b"
    version = ">=1.0"
  }
}
`,
				ExpectError: regexp.MustCompile(`roles do not support version ranges`),
			},
		},
	})
}
