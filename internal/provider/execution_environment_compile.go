package provider

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
	"testing/fstest"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/builder"
)

// Pinned third-party artefacts the extensions install. Sources and digests
// are the GitHub release assets (digests from the release API, 2026-11-04).
const (
	eePwshDefaultVersion = "7.6.9"
	eePwshSHA256X64      = "1da6d6d6035d651f20e70ddee7c4c15ac6ab8b9fb40ee92240d91263f28a884b"
	eePwshSHA256Arm64    = "02eb9991af447c7e7fe881acde195961afd397c40b8eb1c2b3856b84ec2d85f2"

	eeReceptorVersion     = "1.6.9"
	eeReceptorSHA256Amd64 = "9a745d96eb0c25786d14af692239a16ef8ec47f7debb12af487e288a5c4ad5e1"
	eeReceptorSHA256Arm64 = "d8357cf3977eab9a94a38eaae1eeb183c00f10d2c321061585393499d2f39892"

	eeDefaultPSRepository = "PSGallery"

	// Virtual additional_build_files sources. They are not paths on disk:
	// the provider supplies their content when it renders the context.
	eeVirtualExtensions = ".terraform-provider-ansible/tf-ee"
	eeVirtualLineage    = ".terraform-provider-ansible/lineage_plugin"
	eeExtensionsDest    = "tf-ee"
	eeLineageDest       = "lineage_plugin"
)

// eeSpec is the provider-level EE definition: builder v3 plus the
// powershell, lineage and receptor extensions, before compilation.
type eeSpec struct {
	BaseImage         string
	AnsibleCore       string
	AnsibleRunner     string
	PythonPackageSys  string
	PythonPath        string
	RequirementsYML   string
	RequirementsTXT   string
	BindepTXT         string
	ExcludePython     []string
	ExcludeSystem     []string
	ExcludeCollection []string
	Steps             map[string][]string
	BuildFiles        []builder.BuildFile
	BuildArgDefaults  map[string]string
	Options           *builder.Options
	PowerShell        *eePowerShell
	IncludeLineage    bool
	IncludeReceptor   bool
	BaseDir           string
	GalaxyKeyring     string
	GalaxySigCount    int
	GalaxyIgnoreCodes []string
}

type eePowerShell struct {
	Version       string
	SHA256X64     string
	SHA256Arm64   string
	Repository    string
	RepositoryURI string
	Modules       []eePSModule
}

type eePSModule struct {
	Name       string `json:"name"`
	Version    string `json:"version,omitempty"`
	Repository string `json:"repository,omitempty"`
	Prerelease bool   `json:"prerelease,omitempty"`
}

var (
	nonRPMImages = map[string]string{
		"debian": "Debian", "ubuntu": "Ubuntu", "alpine": "Alpine", "busybox": "BusyBox",
		"archlinux": "Arch Linux", "gentoo": "Gentoo", "leap": "openSUSE", "tumbleweed": "openSUSE",
		"opensuse": "openSUSE", "sles": "SUSE", "distroless": "distroless",
		"python": "Debian (the official python images)", "node": "Debian (the official node images)",
		"golang": "Debian (the official golang images)", "buildpack-deps": "Debian",
	}
	rpmImageHint = regexp.MustCompile(`(?i)(ubi[0-9]*|rhel|redhat|centos|rocky|alma|fedora|oraclelinux|amazonlinux|(^|[/-])ee([/-]|$)|execution-env|ansible-runner|awx-ee|creator-ee)`)
)

// checkBaseImage enforces the RPM/dnf family ansible-builder supports. Known
// non-RPM images are errors; images that cannot be recognised are warnings.
func checkBaseImage(img string) (warning string, err error) {
	ref := img
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	repo := ref
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo = repo[:i]
	}
	base := path.Base(repo)
	if fam, ok := nonRPMImages[strings.ToLower(base)]; ok {
		return "", fmt.Errorf("base_image %q is %s-based. ansible-builder (and so this resource) supports only RPM/dnf base images such as registry.access.redhat.com/ubi9/ubi", img, fam)
	}
	if !rpmImageHint.MatchString(repo) {
		return fmt.Sprintf("base_image %q is not a recognised RPM/dnf image (UBI, RHEL, CentOS Stream, Rocky, Alma, Fedora or an Ansible EE). "+
			"The build fails unless the image has dnf or microdnf (options.package_manager_path) and Python.", img), nil
	}
	return "", nil
}

// compileEE lowers the spec to a pure builder v3 definition plus the render
// options and in-memory files for the extensions.
func compileEE(s eeSpec, pluginFiles func() (fs.FS, error)) (*builder.Definition, builder.RenderOptions, []string, error) {
	var warnings []string
	opts := builder.RenderOptions{
		BaseDir:                           s.BaseDir,
		OutputFilename:                    builder.DefaultOutputFilename,
		VirtualSources:                    map[string]fs.FS{},
		GalaxyKeyring:                     s.GalaxyKeyring,
		GalaxyRequiredValidSignatureCount: s.GalaxySigCount,
		GalaxyIgnoreSignatureStatusCodes:  s.GalaxyIgnoreCodes,
	}
	w, err := checkBaseImage(s.BaseImage)
	if err != nil {
		return nil, opts, nil, err
	}
	if w != "" {
		warnings = append(warnings, w)
	}
	def := &builder.Definition{
		Images: &builder.Images{BaseImage: &builder.Image{Name: s.BaseImage}},
		Dependencies: &builder.Dependencies{
			AnsibleCore:   &builder.PipPackage{PackagePip: s.AnsibleCore},
			AnsibleRunner: &builder.PipPackage{PackagePip: s.AnsibleRunner},
			Galaxy:        builder.RequirementText(s.RequirementsYML),
			Python:        builder.RequirementText(s.RequirementsTXT),
			System:        builder.RequirementText(s.BindepTXT),
		},
		BuildArgDefaults:     s.BuildArgDefaults,
		AdditionalBuildFiles: append([]builder.BuildFile(nil), s.BuildFiles...),
		AdditionalBuildSteps: map[string]builder.Steps{},
		Options:              s.Options,
	}
	if s.PythonPackageSys != "" || s.PythonPath != "" {
		def.Dependencies.PythonInterpreter = &builder.PythonInterpreter{PackageSystem: s.PythonPackageSys, PythonPath: s.PythonPath}
	}
	if len(s.ExcludePython)+len(s.ExcludeSystem)+len(s.ExcludeCollection) > 0 {
		def.Dependencies.Exclude = &builder.Exclude{Python: s.ExcludePython, System: s.ExcludeSystem, AllFromCollections: s.ExcludeCollection}
	}
	for _, f := range s.BuildFiles {
		if strings.HasPrefix(f.Src, ".terraform-provider-ansible/") {
			return nil, opts, nil, fmt.Errorf("additional_build_files src %q: the .terraform-provider-ansible/ prefix is reserved", f.Src)
		}
	}

	// Provider extension steps go first in append_final (still root, before
	// USER), so user steps can build on them.
	var extSteps []string
	ext := fstest.MapFS{}
	if ps := s.PowerShell; ps != nil {
		steps, files, err := compilePowerShell(ps)
		if err != nil {
			return nil, opts, nil, err
		}
		for k, v := range files {
			ext["powershell/"+k] = v
		}
		extSteps = append(extSteps, steps...)
	}
	if s.IncludeReceptor {
		ext["receptor/install-receptor.sh"] = &fstest.MapFile{Data: []byte(receptorScript), Mode: 0o755}
		extSteps = append(extSteps,
			"COPY "+builder.UserContentSubfolder+"/"+eeExtensionsDest+"/receptor/install-receptor.sh /tmp/tf-ee-install-receptor.sh",
			"RUN /bin/bash /tmp/tf-ee-install-receptor.sh && rm -f /tmp/tf-ee-install-receptor.sh")
	}
	if len(ext) > 0 {
		opts.VirtualSources[eeVirtualExtensions] = ext
		def.AdditionalBuildFiles = append(def.AdditionalBuildFiles, builder.BuildFile{Src: eeVirtualExtensions, Dest: eeExtensionsDest})
	}
	if s.IncludeLineage {
		if pluginFiles == nil {
			return nil, opts, nil, fmt.Errorf("include_lineage_plugin: no lineage plugin source is available in this provider build")
		}
		fsys, err := pluginFiles()
		if err != nil {
			return nil, opts, nil, fmt.Errorf("include_lineage_plugin: reading the lineage plugin files: %w", err)
		}
		if _, err := fs.Stat(fsys, "pyproject.toml"); err != nil {
			if _, err2 := fs.Stat(fsys, "setup.py"); err2 != nil {
				return nil, opts, nil, fmt.Errorf("include_lineage_plugin: the lineage plugin tree has no pyproject.toml or setup.py at its root")
			}
		}
		opts.VirtualSources[eeVirtualLineage] = fsys
		def.AdditionalBuildFiles = append(def.AdditionalBuildFiles, builder.BuildFile{Src: eeVirtualLineage, Dest: eeLineageDest})
		extSteps = append(extSteps,
			"COPY "+builder.UserContentSubfolder+"/"+eeLineageDest+"/ /tmp/tf-ee-lineage-plugin/",
			"RUN $PYCMD -m pip install --no-cache-dir /tmp/tf-ee-lineage-plugin && rm -rf /tmp/tf-ee-lineage-plugin")
	}

	for _, k := range builder.StepSections {
		lines := s.Steps[k]
		if k == "append_final" {
			lines = append(append([]string(nil), extSteps...), lines...)
		}
		if len(lines) > 0 {
			def.AdditionalBuildSteps[k] = builder.StepsList(lines...)
		}
	}
	if len(def.AdditionalBuildSteps) == 0 {
		def.AdditionalBuildSteps = nil
	}
	return def, opts, warnings, nil
}

var psRepoNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func eeDecodeJSONStrict(s string, out any) error {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	return dec.Decode(out)
}

func compilePowerShell(ps *eePowerShell) ([]string, map[string]*fstest.MapFile, error) {
	version := ps.Version
	if version == "" {
		version = eePwshDefaultVersion
	}
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(version) {
		return nil, nil, fmt.Errorf("powershell.version %q must be a release version such as %s", version, eePwshDefaultVersion)
	}
	x64, arm := ps.SHA256X64, ps.SHA256Arm64
	if version == eePwshDefaultVersion {
		if x64 == "" {
			x64 = eePwshSHA256X64
		}
		if arm == "" {
			arm = eePwshSHA256Arm64
		}
	}
	for _, h := range []string{x64, arm} {
		if h != "" && !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(h) {
			return nil, nil, fmt.Errorf("powershell: sha256 %q must be 64 lower-case hex digits", h)
		}
	}
	repo := ps.Repository
	if repo == "" {
		repo = eeDefaultPSRepository
	}
	if !psRepoNameRe.MatchString(repo) {
		return nil, nil, fmt.Errorf("powershell.repository %q must be a repository name", repo)
	}
	if ps.RepositoryURI != "" && repo == eeDefaultPSRepository {
		return nil, nil, fmt.Errorf("powershell.repository_uri needs a repository name other than PSGallery")
	}
	type psRepo struct {
		Name string `json:"name"`
		URI  string `json:"uri"`
	}
	cfg := struct {
		Repositories []psRepo     `json:"repositories"`
		Modules      []eePSModule `json:"modules"`
	}{Repositories: []psRepo{}, Modules: []eePSModule{}}
	if ps.RepositoryURI != "" {
		cfg.Repositories = append(cfg.Repositories, psRepo{Name: repo, URI: ps.RepositoryURI})
	}
	seen := map[string]bool{}
	mods := append([]eePSModule(nil), ps.Modules...)
	sort.SliceStable(mods, func(i, j int) bool { return strings.ToLower(mods[i].Name) < strings.ToLower(mods[j].Name) })
	for _, m := range mods {
		if m.Name == "" {
			return nil, nil, fmt.Errorf("powershell.modules: name is required")
		}
		k := strings.ToLower(m.Name)
		if seen[k] {
			return nil, nil, fmt.Errorf("powershell.modules: %q is listed twice", m.Name)
		}
		seen[k] = true
		if m.Repository == "" {
			m.Repository = repo
		}
		cfg.Modules = append(cfg.Modules, m)
	}
	mj, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	script := strings.NewReplacer(
		"@VERSION@", version, "@SHA_X64@", x64, "@SHA_ARM64@", arm,
	).Replace(pwshInstallScript)
	files := map[string]*fstest.MapFile{
		"install-pwsh.sh":     {Data: []byte(script), Mode: 0o755},
		"install-modules.ps1": {Data: []byte(pwshModulesScript), Mode: 0o644},
		"modules.json":        {Data: append(mj, '\n'), Mode: 0o644},
	}
	steps := []string{
		"COPY " + builder.UserContentSubfolder + "/" + eeExtensionsDest + "/powershell/ /tmp/tf-ee-powershell/",
		"RUN /bin/bash /tmp/tf-ee-powershell/install-pwsh.sh && rm -rf /tmp/tf-ee-powershell",
	}
	return steps, files, nil
}

// pwshInstallScript installs the portable PowerShell tarball (glibc, x64 or
// arm64) from the GitHub release, verifies its sha256 and installs modules
// with PSResourceGet (bundled with PowerShell 7.4+). Runs as root in the
// final stage, where PKGMGR and PKGMGR_PRESERVE_CACHE are build args.
const pwshInstallScript = `#!/bin/bash
# Generated by terraform-provider-ansible (ansible_execution_environment.powershell).
set -euo pipefail
PWSH_VERSION="@VERSION@"
SHA_X64="@SHA_X64@"
SHA_ARM64="@SHA_ARM64@"
PKGMGR="${PKGMGR:-/usr/bin/dnf}"
here="$(cd "$(dirname "$0")" && pwd)"
case "$(uname -m)" in
  x86_64) arch=x64; sum="$SHA_X64" ;;
  aarch64) arch=arm64; sum="$SHA_ARM64" ;;
  *) echo "pwsh: unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac
# ICU for .NET globalization; tar and gzip to unpack.
"$PKGMGR" install -y libicu tar gzip
if [ -z "${PKGMGR_PRESERVE_CACHE:-}" ]; then "$PKGMGR" clean all; fi
url="https://github.com/PowerShell/PowerShell/releases/download/v${PWSH_VERSION}/powershell-${PWSH_VERSION}-linux-${arch}.tar.gz"
curl -fsSL --retry 3 -o /tmp/pwsh.tar.gz "$url"
if [ -n "$sum" ]; then
  echo "${sum}  /tmp/pwsh.tar.gz" | sha256sum -c -
else
  echo "pwsh: no sha256 pinned for ${PWSH_VERSION} ${arch}; not verifying the download" >&2
fi
mkdir -p /opt/microsoft/powershell/7
tar -xzf /tmp/pwsh.tar.gz -C /opt/microsoft/powershell/7
rm -f /tmp/pwsh.tar.gz
chmod 0755 /opt/microsoft/powershell/7/pwsh
ln -sf /opt/microsoft/powershell/7/pwsh /usr/bin/pwsh
pwsh -NoLogo -NoProfile -NonInteractive -File "$here/install-modules.ps1" -ModulesFile "$here/modules.json"
`

// pwshModulesScript installs modules.json with Install-PSResource into the
// AllUsers scope (/usr/local/share/powershell/Modules), readable by the
// image's non-root user.
const pwshModulesScript = `# Generated by terraform-provider-ansible (ansible_execution_environment.powershell).
param([Parameter(Mandatory)][string]$ModulesFile)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$cfg = Get-Content -Raw -Path $ModulesFile | ConvertFrom-Json
foreach ($r in @($cfg.repositories)) {
  if ($null -eq $r) { continue }
  if (-not (Get-PSResourceRepository -Name $r.name -ErrorAction SilentlyContinue)) {
    Register-PSResourceRepository -Name $r.name -Uri $r.uri -Trusted
  }
}
foreach ($m in @($cfg.modules)) {
  if ($null -eq $m) { continue }
  $p = @{ Name = $m.name; Scope = 'AllUsers'; TrustRepository = $true; AcceptLicense = $true; Quiet = $true }
  if ($m.version) { $p.Version = $m.version }
  if ($m.repository) { $p.Repository = $m.repository }
  if ($m.prerelease) { $p.Prerelease = $true }
  Install-PSResource @p
  $got = Get-InstalledPSResource -Name $m.name -Scope AllUsers | Select-Object -First 1
  Write-Host ("installed {0} {1}" -f $m.name, $got.Version)
}
`

// receptorScript installs the receptor binary from the GitHub release.
var receptorScript = `#!/bin/bash
# Generated by terraform-provider-ansible (ansible_execution_environment.include_receptor).
set -euo pipefail
RECEPTOR_VERSION="` + eeReceptorVersion + `"
PKGMGR="${PKGMGR:-/usr/bin/dnf}"
case "$(uname -m)" in
  x86_64) arch=amd64; sum="` + eeReceptorSHA256Amd64 + `" ;;
  aarch64) arch=arm64; sum="` + eeReceptorSHA256Arm64 + `" ;;
  *) echo "receptor: unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac
if ! command -v tar >/dev/null 2>&1 || ! command -v gzip >/dev/null 2>&1; then
  "$PKGMGR" install -y tar gzip
  if [ -z "${PKGMGR_PRESERVE_CACHE:-}" ]; then "$PKGMGR" clean all; fi
fi
url="https://github.com/ansible/receptor/releases/download/v${RECEPTOR_VERSION}/receptor_${RECEPTOR_VERSION}_linux_${arch}.tar.gz"
curl -fsSL --retry 3 -o /tmp/receptor.tar.gz "$url"
echo "${sum}  /tmp/receptor.tar.gz" | sha256sum -c -
tar -xzf /tmp/receptor.tar.gz -C /usr/bin receptor
rm -f /tmp/receptor.tar.gz
chmod 0755 /usr/bin/receptor
receptor --version
`
