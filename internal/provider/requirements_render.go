package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Pure normalisation behind data.ansible_requirements. No I/O.

type reqCollection struct {
	Name       string
	Version    string
	Source     string
	Type       string
	Signatures []string
}

type reqRole struct {
	Name    string
	Src     string
	Scm     string
	Version string
}

type reqPython struct {
	Requirement string
	Hashes      []string
}

type reqSystem struct {
	Name     string
	Version  string
	Profiles []string
}

type reqPowerShell struct {
	Name       string
	Version    string
	Repository string
	Prerelease bool
}

type reqGalaxyServer struct {
	ID            string
	URL           string
	AuthURL       string
	ValidateCerts *bool
}

type reqSignaturePolicy struct {
	Keyring                    string
	RequiredValidSignatures    string
	IgnoreSignatureStatusCodes []string
}

type requirementsInput struct {
	Collections     []reqCollection
	Roles           []reqRole
	Python          []reqPython
	System          []reqSystem
	PowerShell      []reqPowerShell
	GalaxyServers   []reqGalaxyServer
	SignaturePolicy *reqSignaturePolicy
}

type requirementsOutput struct {
	RequirementsYML       string
	RequirementsTXT       string
	BindepTXT             string
	PowerShellModulesJSON string
	GalaxyCfg             string
	GalaxyInstallArgs     []string
	Unpinned              []string
	Warnings              []string
	ContentHash           string
}

var (
	collectionTypes = []string{"galaxy", "git", "url", "file", "dir", "subdirs"}
	roleScms        = []string{"git", "hg"}
	fqcnRe          = regexp.MustCompile(`^[a-z0-9_]+\.[a-z0-9_]+$`)
	gitSHARe        = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	exactGalaxyRe   = regexp.MustCompile(`^(==)?\s*[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.+-]*)?$`)
	pyNameRe        = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9._-]*)\s*(\[[^\]]*\])?\s*(.*)$`)
	bindepNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_-]*$`)
	bindepProfileRe = regexp.MustCompile(`^!?[A-Za-z0-9:._-]+$`)
	bindepVersionRe = regexp.MustCompile(`^(==|!=|>=|<=|>|<)[^\s,]+(,(==|!=|>=|<=|>|<)[^\s,]+)*$`)
	nugetExactRe    = regexp.MustCompile(`^\[?\s*[0-9]+(\.[0-9]+){0,3}(-[0-9A-Za-z.-]+)?\s*\]?$`)
	serverIDRe      = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
)

// yq quotes a YAML scalar as a double-quoted string. Go's escapes are a
// subset of YAML's double-quoted escapes.
func reqYAMLQuote(s string) string { return strconv.Quote(s) }

func renderRequirements(in requirementsInput) (requirementsOutput, error) {
	var out requirementsOutput
	var warnings, unpinned []string

	// ---- collections
	colls := map[string]reqCollection{}
	for _, c := range in.Collections {
		c.Name = strings.TrimSpace(c.Name)
		if c.Name == "" {
			return out, fmt.Errorf("collection: name is required")
		}
		if c.Type != "" && !reqContains(collectionTypes, c.Type) {
			return out, fmt.Errorf("collection %q: type %q is not one of %s", c.Name, c.Type, strings.Join(collectionTypes, ", "))
		}
		if (c.Type == "" || c.Type == "galaxy") && !fqcnRe.MatchString(c.Name) {
			return out, fmt.Errorf("collection %q: a Galaxy collection name must be namespace.name (lower-case letters, digits and _)", c.Name)
		}
		if len(c.Signatures) > 0 && c.Type != "" && c.Type != "galaxy" {
			warnings = append(warnings, fmt.Sprintf("collection %q: signatures apply only to collections from a Galaxy server, not type %q", c.Name, c.Type))
		}
		sort.Strings(c.Signatures)
		key := c.Name
		if prev, ok := colls[key]; ok {
			if prev.Version != c.Version || prev.Source != c.Source || prev.Type != c.Type || strings.Join(prev.Signatures, "\n") != strings.Join(c.Signatures, "\n") {
				return out, fmt.Errorf("collection %q is declared twice with different settings", c.Name)
			}
			continue
		}
		colls[key] = c
		pinned := false
		switch c.Type {
		case "git":
			pinned = gitSHARe.MatchString(c.Version)
		case "", "galaxy":
			pinned = exactGalaxyRe.MatchString(strings.TrimSpace(c.Version))
		}
		if !pinned {
			unpinned = append(unpinned, "collection:"+c.Name)
		}
	}
	// ---- roles
	roles := map[string]reqRole{}
	for _, r := range in.Roles {
		if r.Src == "" {
			return out, fmt.Errorf("role: src is required")
		}
		if r.Scm != "" && !reqContains(roleScms, r.Scm) {
			return out, fmt.Errorf("role %q: scm %q is not git or hg", r.Src, r.Scm)
		}
		if strings.ContainsAny(r.Version, "<>=!*,") {
			return out, fmt.Errorf("role %q: roles do not support version ranges; give an exact tag, branch or commit", r.Src)
		}
		key := r.Name
		if key == "" {
			key = r.Src
		}
		if prev, ok := roles[key]; ok {
			if prev != r {
				return out, fmt.Errorf("role %q is declared twice with different settings", key)
			}
			continue
		}
		roles[key] = r
		if r.Version == "" {
			unpinned = append(unpinned, "role:"+key)
		}
	}
	// ---- python
	py := map[string]reqPython{}
	hashed := 0
	for _, p := range in.Python {
		req := strings.TrimSpace(p.Requirement)
		m := pyNameRe.FindStringSubmatch(req)
		if req == "" || m == nil || strings.HasPrefix(req, "-") {
			return out, fmt.Errorf("python_package %q: not a PEP 508 requirement", p.Requirement)
		}
		p.Requirement = req
		sort.Strings(p.Hashes)
		for _, h := range p.Hashes {
			if !strings.Contains(h, ":") {
				return out, fmt.Errorf("python_package %q: hash %q must look like sha256:<hex>", req, h)
			}
		}
		if len(p.Hashes) > 0 {
			hashed++
		}
		key := reqPEP503(m[1])
		if prev, ok := py[key]; ok {
			if prev.Requirement != p.Requirement || strings.Join(prev.Hashes, ",") != strings.Join(p.Hashes, ",") {
				return out, fmt.Errorf("python_package %q is declared twice with different requirements", m[1])
			}
			continue
		}
		py[key] = p
		spec := m[3]
		if i := strings.Index(spec, ";"); i >= 0 {
			spec = spec[:i]
		}
		spec = strings.TrimSpace(spec)
		// "===" (arbitrary equality) also starts with "==".
		exact := strings.HasPrefix(spec, "==") && !strings.ContainsAny(spec, ",*")
		if !exact {
			unpinned = append(unpinned, "python:"+key)
		}
	}
	if hashed > 0 && hashed != len(py) {
		return out, fmt.Errorf("python_package: when any requirement has hashes, every requirement must (pip hash-checking mode)")
	}
	// ---- system
	sys := map[string]reqSystem{}
	for _, s := range in.System {
		if !bindepNameRe.MatchString(s.Name) {
			return out, fmt.Errorf("system_package %q: not a valid package name", s.Name)
		}
		for _, pr := range s.Profiles {
			if !bindepProfileRe.MatchString(pr) {
				return out, fmt.Errorf("system_package %q: profile %q is not a bindep selector", s.Name, pr)
			}
		}
		v := strings.ReplaceAll(s.Version, " ", "")
		if v != "" && !bindepVersionRe.MatchString(v) {
			return out, fmt.Errorf("system_package %q: version %q must be bindep constraints such as >=1.2,<2", s.Name, s.Version)
		}
		s.Version = v
		s.Profiles = append([]string(nil), s.Profiles...)
		key := s.Name + " " + strings.Join(reqSortedCopy(s.Profiles), " ")
		if prev, ok := sys[key]; ok {
			if prev.Version != s.Version {
				return out, fmt.Errorf("system_package %q is declared twice with different versions", s.Name)
			}
			continue
		}
		sys[key] = s
		if !strings.HasPrefix(v, "==") || strings.Contains(v, ",") {
			unpinned = append(unpinned, "system:"+s.Name)
		}
	}
	// ---- powershell
	ps := map[string]reqPowerShell{}
	for _, m := range in.PowerShell {
		if m.Name == "" {
			return out, fmt.Errorf("powershell_module: name is required")
		}
		key := strings.ToLower(m.Name)
		if prev, ok := ps[key]; ok {
			if prev != m {
				return out, fmt.Errorf("powershell_module %q is declared twice with different settings", m.Name)
			}
			continue
		}
		ps[key] = m
		v := strings.TrimSpace(m.Version)
		switch {
		case v == "":
			unpinned = append(unpinned, "powershell:"+m.Name)
		case nugetExactRe.MatchString(v):
			if !strings.HasPrefix(v, "[") {
				warnings = append(warnings, fmt.Sprintf("powershell_module %q: a bare version %q means exactly that version in NuGet syntax; use a range such as [%s,) for a minimum", m.Name, v, v))
			}
		default:
			unpinned = append(unpinned, "powershell:"+m.Name)
		}
	}
	// ---- galaxy servers (order is kept: it is the search order)
	seen := map[string]bool{}
	for _, s := range in.GalaxyServers {
		if !serverIDRe.MatchString(s.ID) {
			return out, fmt.Errorf("galaxy_server %q: id must be letters, digits and _", s.ID)
		}
		if seen[s.ID] {
			return out, fmt.Errorf("galaxy_server %q is declared twice", s.ID)
		}
		seen[s.ID] = true
		if !strings.HasPrefix(s.URL, "https://") && !strings.HasPrefix(s.URL, "http://") {
			return out, fmt.Errorf("galaxy_server %q: url must be http(s)", s.ID)
		}
		if !strings.HasSuffix(s.URL, "/") {
			warnings = append(warnings, fmt.Sprintf("galaxy_server %q: ansible-galaxy expects the url to end with /", s.ID))
		}
	}
	for _, c := range colls {
		if c.Source != "" && !strings.Contains(c.Source, "://") && len(in.GalaxyServers) > 0 && !seen[c.Source] {
			warnings = append(warnings, fmt.Sprintf("collection %q: source %q is neither a URL nor a galaxy_server id", c.Name, c.Source))
		}
	}

	// ---- render requirements.yml
	var y strings.Builder
	if len(colls) > 0 || len(roles) > 0 {
		y.WriteString("---\n")
	}
	if len(colls) > 0 {
		y.WriteString("collections:\n")
		for _, k := range reqSortedKeys(colls) {
			c := colls[k]
			fmt.Fprintf(&y, "  - name: %s\n", reqYAMLQuote(c.Name))
			if c.Version != "" {
				fmt.Fprintf(&y, "    version: %s\n", reqYAMLQuote(c.Version))
			}
			if c.Source != "" {
				fmt.Fprintf(&y, "    source: %s\n", reqYAMLQuote(c.Source))
			}
			if c.Type != "" {
				fmt.Fprintf(&y, "    type: %s\n", reqYAMLQuote(c.Type))
			}
			if len(c.Signatures) > 0 {
				y.WriteString("    signatures:\n")
				for _, s := range c.Signatures {
					fmt.Fprintf(&y, "      - %s\n", reqYAMLQuote(s))
				}
			}
		}
	}
	if len(roles) > 0 {
		y.WriteString("roles:\n")
		for _, k := range reqSortedKeys(roles) {
			r := roles[k]
			if r.Name != "" {
				fmt.Fprintf(&y, "  - name: %s\n    src: %s\n", reqYAMLQuote(r.Name), reqYAMLQuote(r.Src))
			} else {
				fmt.Fprintf(&y, "  - src: %s\n", reqYAMLQuote(r.Src))
			}
			if r.Scm != "" {
				fmt.Fprintf(&y, "    scm: %s\n", reqYAMLQuote(r.Scm))
			}
			if r.Version != "" {
				fmt.Fprintf(&y, "    version: %s\n", reqYAMLQuote(r.Version))
			}
		}
	}
	out.RequirementsYML = y.String()

	// ---- requirements.txt
	var t strings.Builder
	for _, k := range reqSortedKeys(py) {
		p := py[k]
		t.WriteString(p.Requirement)
		for _, h := range p.Hashes {
			t.WriteString(" --hash=" + h)
		}
		t.WriteString("\n")
	}
	out.RequirementsTXT = t.String()

	// ---- bindep.txt
	var b strings.Builder
	for _, k := range reqSortedKeys(sys) {
		s := sys[k]
		b.WriteString(s.Name)
		if len(s.Profiles) > 0 {
			b.WriteString(" [" + strings.Join(s.Profiles, " ") + "]")
		}
		if s.Version != "" {
			b.WriteString(" " + s.Version)
		}
		b.WriteString("\n")
	}
	out.BindepTXT = b.String()

	// ---- powershell modules JSON
	type psJSON struct {
		Name       string `json:"name"`
		Version    string `json:"version,omitempty"`
		Repository string `json:"repository,omitempty"`
		Prerelease bool   `json:"prerelease,omitempty"`
	}
	psl := []psJSON{}
	for _, k := range reqSortedKeys(ps) {
		m := ps[k]
		psl = append(psl, psJSON{Name: m.Name, Version: strings.TrimSpace(m.Version), Repository: m.Repository, Prerelease: m.Prerelease})
	}
	pj, _ := json.Marshal(psl)
	out.PowerShellModulesJSON = string(pj)

	// ---- galaxy cfg fragment (no credentials)
	if len(in.GalaxyServers) > 0 {
		var g strings.Builder
		ids := make([]string, 0, len(in.GalaxyServers))
		for _, s := range in.GalaxyServers {
			ids = append(ids, s.ID)
		}
		fmt.Fprintf(&g, "[galaxy]\nserver_list = %s\n", strings.Join(ids, ", "))
		for _, s := range in.GalaxyServers {
			fmt.Fprintf(&g, "\n[galaxy_server.%s]\nurl = %s\n", s.ID, s.URL)
			if s.AuthURL != "" {
				fmt.Fprintf(&g, "auth_url = %s\n", s.AuthURL)
			}
			if s.ValidateCerts != nil {
				fmt.Fprintf(&g, "validate_certs = %t\n", *s.ValidateCerts)
			}
		}
		out.GalaxyCfg = g.String()
	}

	// ---- signature policy -> ansible-galaxy collection install arguments
	out.GalaxyInstallArgs = []string{}
	if sp := in.SignaturePolicy; sp != nil {
		if sp.Keyring != "" {
			out.GalaxyInstallArgs = append(out.GalaxyInstallArgs, "--keyring", sp.Keyring)
		}
		if sp.RequiredValidSignatures != "" {
			if !regexp.MustCompile(`^\+?([0-9]+|all)$`).MatchString(sp.RequiredValidSignatures) {
				return out, fmt.Errorf("signature_policy: required_valid_signatures %q must be a number or all, optionally prefixed with +", sp.RequiredValidSignatures)
			}
			out.GalaxyInstallArgs = append(out.GalaxyInstallArgs, "--required-valid-signature-count", sp.RequiredValidSignatures)
		}
		for _, c := range reqSortedCopy(sp.IgnoreSignatureStatusCodes) {
			out.GalaxyInstallArgs = append(out.GalaxyInstallArgs, "--ignore-signature-status-code", c)
		}
		if sp.Keyring == "" && len(out.GalaxyInstallArgs) > 0 {
			warnings = append(warnings, "signature_policy: without keyring, ansible-galaxy cannot verify signatures")
		}
	}

	sort.Strings(unpinned)
	sort.Strings(warnings)
	out.Unpinned = append([]string{}, unpinned...)
	out.Warnings = append([]string{}, warnings...)

	canon, _ := json.Marshal(struct {
		RequirementsYML string   `json:"requirements_yml"`
		RequirementsTXT string   `json:"requirements_txt"`
		BindepTXT       string   `json:"bindep_txt"`
		PowerShell      string   `json:"powershell_modules_json"`
		GalaxyCfg       string   `json:"galaxy_cfg"`
		InstallArgs     []string `json:"galaxy_install_args"`
	}{out.RequirementsYML, out.RequirementsTXT, out.BindepTXT, out.PowerShellModulesJSON, out.GalaxyCfg, out.GalaxyInstallArgs})
	sum := sha256.Sum256(canon)
	out.ContentHash = hex.EncodeToString(sum[:])
	return out, nil
}

// pep503 normalises a Python distribution name.
func reqPEP503(n string) string {
	return strings.ToLower(regexp.MustCompile(`[-_.]+`).ReplaceAllString(n, "-"))
}

func reqContains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func reqSortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func reqSortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
