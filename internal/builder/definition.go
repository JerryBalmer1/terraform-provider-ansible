// Package builder is a Go port of the `create` command of ansible-builder
// 3.2.0 for version 3 execution environment definitions: it validates the
// definition against the v3 schema and renders the build context (the
// Containerfile and the _build/ directory) byte for byte as ansible-builder
// does. It never builds an image.
//
// Portions are ported from ansible-builder 3.2.0 (Apache-2.0); see NOTICE.
package builder

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// AnsibleBuilderVersion is the ansible-builder release this package ports.
const AnsibleBuilderVersion = "3.2.0"

// Constants from ansible_builder/constants.py.
const (
	DefaultBaseImage       = "quay.io/ansible/ansible-runner:latest"
	UserContentSubfolder   = "_build"
	DefaultOutputFilename  = "Containerfile"
	DefaultKeyringName     = "keyring.gpg"
	ExclCollectionsFile    = "exclude-collections.txt"
	StdBindepFilename      = "bindep.txt"
	StdGalaxyFilename      = "requirements.yml"
	StdPipFilename         = "requirements.txt"
	FinalImageBinPath      = "/opt/builder/bin"
	baseRolesPath          = "/usr/share/ansible/roles"
	baseCollectionsPath    = "/usr/share/ansible/collections"
	defaultPackageManager  = "/usr/bin/dnf"
	defaultWorkdir         = "/runner"
	defaultUser            = "1000"
	defaultInitPackagePip  = "dumb-init==1.2.5"
	defaultInitCmd         = `["bash"]`
	defaultPythonCmd       = "/usr/bin/python3"
	defaultInitEntrypoint  = `["/opt/builder/bin/entrypoint", "dumb-init"]`
	buildArgCollectionOpts = "ANSIBLE_GALAXY_CLI_COLLECTION_OPTS"
	buildArgRoleOpts       = "ANSIBLE_GALAXY_CLI_ROLE_OPTS"
	buildArgPreserveCache  = "PKGMGR_PRESERVE_CACHE"
)

// StepSections are the additional_build_steps keys, in Containerfile order.
var StepSections = []string{
	"prepend_base", "append_base",
	"prepend_galaxy", "append_galaxy",
	"prepend_builder", "append_builder",
	"prepend_final", "append_final",
}

// BuildArgKeys are the build_arg_defaults keys the v3 schema allows.
var BuildArgKeys = []string{buildArgCollectionOpts, buildArgRoleOpts, buildArgPreserveCache}

// Definition is a version 3 execution environment definition. Pointer and
// "Set" fields keep the difference between an absent key and a zero value,
// which ansible-builder's defaulting depends on.
type Definition struct {
	Images               *Images
	BuildArgDefaults     map[string]string
	Dependencies         *Dependencies
	AdditionalBuildFiles []BuildFile
	AdditionalBuildSteps map[string]Steps
	Options              *Options
}

// Images is the images key. Only base_image exists in v3.
type Images struct {
	BaseImage *Image
}

// Image is images.base_image.
type Image struct {
	Name                  string
	SignatureOriginalName string
}

// Dependencies is the dependencies key.
type Dependencies struct {
	Python            Requirement
	System            Requirement
	Galaxy            Requirement
	PythonInterpreter *PythonInterpreter
	AnsibleCore       *PipPackage
	AnsibleRunner     *PipPackage
	Exclude           *Exclude
}

// PythonInterpreter is dependencies.python_interpreter.
type PythonInterpreter struct {
	PackageSystem string
	PythonPath    string
}

// PipPackage is dependencies.ansible_core / ansible_runner.
type PipPackage struct {
	PackagePip string
}

// Exclude is dependencies.exclude.
type Exclude struct {
	Python             []string
	System             []string
	AllFromCollections []string
	pythonSet          bool
	systemSet          bool
	collectionsSet     bool
}

// RequirementKind says which YAML form a requirement was given in.
type RequirementKind int

const (
	// ReqNone: the key is absent.
	ReqNone RequirementKind = iota
	// ReqFile: a single-line string, a path relative to the definition.
	ReqFile
	// ReqText: a multi-line string, written verbatim.
	ReqText
	// ReqList: a list of strings, joined with "\n" (no trailing newline).
	ReqList
)

// Requirement is dependencies.python, .system or .galaxy.
type Requirement struct {
	Kind  RequirementKind
	Value string   // ReqFile path or ReqText content
	Lines []string // ReqList
}

// RequirementText returns the multi-line string form. A single line gets a
// trailing newline so it is not mistaken for a file name.
func RequirementText(s string) Requirement {
	if s == "" {
		return Requirement{}
	}
	if !strings.Contains(s, "\n") {
		s += "\n"
	}
	return Requirement{Kind: ReqText, Value: s}
}

// RequirementList returns the list form.
func RequirementList(lines []string) Requirement {
	return Requirement{Kind: ReqList, Lines: append([]string(nil), lines...)}
}

// RequirementFile returns the file-path form.
func RequirementFile(path string) Requirement { return Requirement{Kind: ReqFile, Value: path} }

// present mirrors Python truthiness of the raw value in get_dep_abs_path.
func (r Requirement) present() bool {
	switch r.Kind {
	case ReqFile, ReqText:
		return r.Value != ""
	case ReqList:
		return len(r.Lines) > 0
	}
	return false
}

// BuildFile is one additional_build_files entry.
type BuildFile struct {
	Src  string
	Dest string
}

// Steps is one additional_build_steps value: a string (split into lines) or a
// list of strings.
type Steps struct {
	IsList bool
	Text   string
	Lines  []string
}

// StepsList returns the list form.
func StepsList(lines ...string) Steps { return Steps{IsList: true, Lines: lines} }

// lines mirrors Containerfile._insert_custom_steps.
func (s Steps) lines() []string {
	if s.IsList {
		return s.Lines
	}
	return pySplitLines(strings.TrimSpace(s.Text))
}

func (s Steps) empty() bool {
	if s.IsList {
		return len(s.Lines) == 0
	}
	return s.Text == ""
}

// Options is the options key. Nil pointers are absent keys and get
// ansible-builder's defaults.
type Options struct {
	RelaxPasswdPermissions *bool
	SkipAnsibleCheck       *bool
	SkipPipInstall         *bool
	// Workdir: nil = absent (default /runner); WorkdirNull = explicit null.
	Workdir            *string
	WorkdirNull        bool
	PackageManagerPath *string
	User               *string
	// ContainerInit nil = absent: the whole default block applies.
	ContainerInit *ContainerInit
	Tags          []string
	TagsSet       bool
}

// ContainerInit is options.container_init.
type ContainerInit struct {
	PackagePip *string
	Entrypoint *string
	Cmd        *string
}

// resolved holds the options after _handle_options_defaults.
type resolved struct {
	relaxPasswd    bool
	skipAnsible    bool
	skipPip        bool
	workdir        string
	pkgMgr         string
	user           string
	initPackagePip string
	initEntrypoint string
	initCmd        string
}

func (d *Definition) resolve() resolved {
	r := resolved{
		relaxPasswd:    true,
		workdir:        defaultWorkdir,
		pkgMgr:         defaultPackageManager,
		user:           defaultUser,
		initPackagePip: defaultInitPackagePip,
		initEntrypoint: defaultInitEntrypoint,
		initCmd:        defaultInitCmd,
	}
	o := d.Options
	if o == nil {
		return r
	}
	if o.RelaxPasswdPermissions != nil {
		r.relaxPasswd = *o.RelaxPasswdPermissions
	}
	if o.SkipAnsibleCheck != nil {
		r.skipAnsible = *o.SkipAnsibleCheck
	}
	if o.SkipPipInstall != nil {
		r.skipPip = *o.SkipPipInstall
	}
	if o.WorkdirNull {
		r.workdir = ""
	} else if o.Workdir != nil {
		r.workdir = *o.Workdir
	}
	if o.PackageManagerPath != nil {
		r.pkgMgr = *o.PackageManagerPath
	}
	if o.User != nil {
		r.user = *o.User
	}
	if ci := o.ContainerInit; ci != nil {
		r.initPackagePip, r.initEntrypoint, r.initCmd = "", "", ""
		if ci.PackagePip != nil {
			r.initPackagePip = *ci.PackagePip
		}
		if ci.Entrypoint != nil {
			r.initEntrypoint = *ci.Entrypoint
		}
		if ci.Cmd != nil {
			r.initCmd = *ci.Cmd
		}
	}
	return r
}

// DefinitionError is a schema or semantic error in a definition.
type DefinitionError struct {
	Path string
	Msg  string
}

func (e *DefinitionError) Error() string {
	if e.Path == "" {
		return e.Msg
	}
	return e.Path + ": " + e.Msg
}

func defErr(path, format string, args ...any) error {
	return &DefinitionError{Path: path, Msg: fmt.Sprintf(format, args...)}
}

// Validate checks the semantic rules ansible-builder applies after the
// schema (UserDefinition.validate and ImageDescription). It returns warnings
// ansible-builder would log.
func (d *Definition) Validate() (warnings []string, err error) {
	if d.Images != nil && d.Images.BaseImage != nil {
		bi := d.Images.BaseImage
		if bi.Name == "" {
			return nil, defErr("images.base_image", "'name' is a required field for 'base_image'")
		}
		for _, img := range []string{bi.Name, bi.SignatureOriginalName} {
			if img == "" {
				continue
			}
			parts := strings.SplitN(img, ":", 2)
			if len(parts) != 2 || parts[1] == "" {
				return nil, defErr("images.base_image", "Container image requires a tag: %s", img)
			}
		}
	}
	if d.baseImage() == DefaultBaseImage {
		warnings = append(warnings, fmt.Sprintf("Using the outdated base image '%s' might result in the build failures.", DefaultBaseImage))
	}
	for i, f := range d.AdditionalBuildFiles {
		if f.Src == "" || f.Dest == "" {
			return nil, defErr(fmt.Sprintf("additional_build_files[%d]", i), "'src' and 'dest' are required")
		}
		dest := strings.ReplaceAll(f.Dest, "\\", "/")
		if strings.HasPrefix(dest, "/") || isWindowsAbs(f.Dest) || hasDotDot(dest) {
			return nil, defErr(fmt.Sprintf("additional_build_files[%d]", i), "'dest' must not be an absolute path or contain '..': %s", f.Dest)
		}
	}
	for k := range d.BuildArgDefaults {
		if !contains(BuildArgKeys, k) {
			return nil, defErr("build_arg_defaults", "Additional properties are not allowed ('%s' was unexpected)", k)
		}
	}
	for k, s := range d.AdditionalBuildSteps {
		if !contains(StepSections, k) {
			return nil, defErr("additional_build_steps", "Additional properties are not allowed ('%s' was unexpected)", k)
		}
		for _, line := range s.lines() {
			if strings.HasPrefix(line, "USER ") {
				warnings = append(warnings, fmt.Sprintf("Found USER directive in '%s' in 'additional_build_steps'. Including this directive may cause failures in the build process.", k))
				break
			}
		}
	}
	if dep := d.Dependencies; dep != nil {
		for name, pp := range map[string]*PipPackage{"ansible_core": dep.AnsibleCore, "ansible_runner": dep.AnsibleRunner} {
			if pp != nil && pp.PackagePip == "" {
				return nil, defErr("dependencies."+name, "'package_pip' is a required property")
			}
		}
	}
	sort.Strings(warnings)
	return warnings, nil
}

func (d *Definition) baseImage() string {
	if d.Images != nil && d.Images.BaseImage != nil && d.Images.BaseImage.Name != "" {
		return d.Images.BaseImage.Name
	}
	return DefaultBaseImage
}

func isWindowsAbs(p string) bool {
	return len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z'))
}

func hasDotDot(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// pySplitLines mirrors Python's str.splitlines().
func pySplitLines(s string) []string {
	var out []string
	start := 0
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		switch rs[i] {
		case '\r':
			out = append(out, string(rs[start:i]))
			if i+1 < len(rs) && rs[i+1] == '\n' {
				i++
			}
			start = i + 1
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			out = append(out, string(rs[start:i]))
			start = i + 1
		}
	}
	if start < len(rs) {
		out = append(out, string(rs[start:]))
	}
	return out
}

// ---------------------------------------------------------------------------
// Parsing (schema v3 with additionalProperties: false semantics)

// ParseDefinition decodes and schema-validates a version 3 definition.
// Version 1 and 2 definitions are rejected. The inline mapping form of
// dependencies.galaxy is rejected too: ansible-builder writes it through
// PyYAML's safe_dump, whose exact formatting this port does not reproduce;
// use a multi-line string instead.
func ParseDefinition(data []byte) (*Definition, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, defErr("", "An error occurred while parsing the definition file: %v", err)
	}
	if root.Kind == 0 || len(root.Content) == 0 {
		return nil, defErr("", "definition is empty")
	}
	top := root.Content[0]
	if top.Kind != yaml.MappingNode {
		return nil, defErr("", "Definition must be a dictionary")
	}
	p := parser{}
	d := &Definition{}
	version := 1
	err := p.mapping(top, "", map[string]func(*yaml.Node, string) error{
		"version": func(n *yaml.Node, path string) error {
			if n.Kind != yaml.ScalarNode || (n.Tag != "!!int" && n.Tag != "!!float") {
				return defErr(path, "is not of type 'number'")
			}
			f, err := strconv.ParseFloat(n.Value, 64)
			if err != nil {
				return defErr(path, "Schema version not an integer: %s", n.Value)
			}
			version = int(f)
			return nil
		},
		"images": func(n *yaml.Node, path string) error {
			d.Images = &Images{}
			return p.mapping(n, path, map[string]func(*yaml.Node, string) error{
				"base_image": func(n *yaml.Node, path string) error {
					// The schema does not set additionalProperties on base_image.
					if n.Kind != yaml.MappingNode {
						return defErr(path, "is not of type 'object'")
					}
					img := &Image{}
					for i := 0; i+1 < len(n.Content); i += 2 {
						k, v := n.Content[i].Value, n.Content[i+1]
						switch k {
						case "name":
							s, err := p.str(v, path+".name")
							if err != nil {
								return err
							}
							img.Name = s
						case "signature_original_name":
							s, err := p.str(v, path+".signature_original_name")
							if err != nil {
								return err
							}
							img.SignatureOriginalName = s
						}
					}
					d.Images.BaseImage = img
					return nil
				},
			})
		},
		"build_arg_defaults": func(n *yaml.Node, path string) error {
			d.BuildArgDefaults = map[string]string{}
			h := map[string]func(*yaml.Node, string) error{}
			for _, k := range BuildArgKeys {
				h[k] = func(n *yaml.Node, path string) error {
					s, err := p.str(n, path)
					d.BuildArgDefaults[k] = s
					return err
				}
			}
			return p.mapping(n, path, h)
		},
		"dependencies": func(n *yaml.Node, path string) error {
			dep := &Dependencies{}
			d.Dependencies = dep
			return p.mapping(n, path, map[string]func(*yaml.Node, string) error{
				"python": func(n *yaml.Node, path string) (err error) { dep.Python, err = p.requirement(n, path, false); return },
				"system": func(n *yaml.Node, path string) (err error) { dep.System, err = p.requirement(n, path, false); return },
				"galaxy": func(n *yaml.Node, path string) (err error) { dep.Galaxy, err = p.requirement(n, path, true); return },
				"python_interpreter": func(n *yaml.Node, path string) error {
					pi := &PythonInterpreter{}
					dep.PythonInterpreter = pi
					return p.mapping(n, path, map[string]func(*yaml.Node, string) error{
						"package_system": func(n *yaml.Node, path string) (err error) { pi.PackageSystem, err = p.str(n, path); return },
						"python_path":    func(n *yaml.Node, path string) (err error) { pi.PythonPath, err = p.str(n, path); return },
					})
				},
				"ansible_core": func(n *yaml.Node, path string) (err error) {
					dep.AnsibleCore, err = p.pipPackage(n, path)
					return
				},
				"ansible_runner": func(n *yaml.Node, path string) (err error) {
					dep.AnsibleRunner, err = p.pipPackage(n, path)
					return
				},
				"exclude": func(n *yaml.Node, path string) error {
					ex := &Exclude{}
					dep.Exclude = ex
					return p.mapping(n, path, map[string]func(*yaml.Node, string) error{
						"python": func(n *yaml.Node, path string) (err error) {
							ex.Python, err = p.strList(n, path)
							ex.pythonSet = true
							return
						},
						"system": func(n *yaml.Node, path string) (err error) {
							ex.System, err = p.strList(n, path)
							ex.systemSet = true
							return
						},
						"all_from_collections": func(n *yaml.Node, path string) (err error) {
							ex.AllFromCollections, err = p.strList(n, path)
							ex.collectionsSet = true
							return
						},
					})
				},
			})
		},
		"additional_build_files": func(n *yaml.Node, path string) error {
			if n.Kind != yaml.SequenceNode {
				return defErr(path, "is not of type 'array'")
			}
			for i, item := range n.Content {
				ip := fmt.Sprintf("%s[%d]", path, i)
				var bf BuildFile
				var hasSrc, hasDest bool
				if err := p.mapping(item, ip, map[string]func(*yaml.Node, string) error{
					"src":  func(n *yaml.Node, path string) (err error) { hasSrc = true; bf.Src, err = p.str(n, path); return },
					"dest": func(n *yaml.Node, path string) (err error) { hasDest = true; bf.Dest, err = p.str(n, path); return },
				}); err != nil {
					return err
				}
				if !hasSrc {
					return defErr(ip, "'src' is a required property")
				}
				if !hasDest {
					return defErr(ip, "'dest' is a required property")
				}
				d.AdditionalBuildFiles = append(d.AdditionalBuildFiles, bf)
			}
			return nil
		},
		"additional_build_steps": func(n *yaml.Node, path string) error {
			d.AdditionalBuildSteps = map[string]Steps{}
			h := map[string]func(*yaml.Node, string) error{}
			for _, k := range StepSections {
				h[k] = func(n *yaml.Node, path string) error {
					switch n.Kind {
					case yaml.ScalarNode:
						s, err := p.str(n, path)
						d.AdditionalBuildSteps[k] = Steps{Text: s}
						return err
					case yaml.SequenceNode:
						l, err := p.strList(n, path)
						d.AdditionalBuildSteps[k] = Steps{IsList: true, Lines: l}
						return err
					}
					return defErr(path, "is not valid under any of the given schemas")
				}
			}
			return p.mapping(n, path, h)
		},
		"options": func(n *yaml.Node, path string) error {
			o := &Options{}
			d.Options = o
			boolp := func(dst **bool) func(*yaml.Node, string) error {
				return func(n *yaml.Node, path string) error {
					if n.Kind != yaml.ScalarNode || n.Tag != "!!bool" {
						return defErr(path, "is not of type 'boolean'")
					}
					b := n.Value == "true" || n.Value == "True" || n.Value == "TRUE"
					*dst = &b
					return nil
				}
			}
			strp := func(dst **string) func(*yaml.Node, string) error {
				return func(n *yaml.Node, path string) error {
					s, err := p.str(n, path)
					*dst = &s
					return err
				}
			}
			return p.mapping(n, path, map[string]func(*yaml.Node, string) error{
				"relax_passwd_permissions": boolp(&o.RelaxPasswdPermissions),
				"skip_ansible_check":       boolp(&o.SkipAnsibleCheck),
				"skip_pip_install":         boolp(&o.SkipPipInstall),
				"workdir": func(n *yaml.Node, path string) error {
					if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
						o.WorkdirNull = true
						return nil
					}
					return strp(&o.Workdir)(n, path)
				},
				"package_manager_path": strp(&o.PackageManagerPath),
				"user":                 strp(&o.User),
				"container_init": func(n *yaml.Node, path string) error {
					ci := &ContainerInit{}
					o.ContainerInit = ci
					return p.mapping(n, path, map[string]func(*yaml.Node, string) error{
						"package_pip": strp(&ci.PackagePip),
						"entrypoint":  strp(&ci.Entrypoint),
						"cmd":         strp(&ci.Cmd),
					})
				},
				"tags": func(n *yaml.Node, path string) (err error) {
					o.TagsSet = true
					o.Tags, err = p.strList(n, path)
					return
				},
			})
		},
	})
	if err != nil {
		return nil, err
	}
	if version != 3 {
		return nil, defErr("version", "only version 3 definitions are supported (got %d)", version)
	}
	return d, nil
}

type parser struct{}

func (parser) mapping(n *yaml.Node, path string, handlers map[string]func(*yaml.Node, string) error) error {
	if n.Kind != yaml.MappingNode {
		return defErr(path, "is not of type 'object'")
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i].Value
		h, ok := handlers[k]
		if !ok {
			return defErr(path, "Additional properties are not allowed ('%s' was unexpected)", k)
		}
		kp := k
		if path != "" {
			kp = path + "." + k
		}
		if err := h(n.Content[i+1], kp); err != nil {
			return err
		}
	}
	return nil
}

func (parser) str(n *yaml.Node, path string) (string, error) {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
		return "", defErr(path, "is not of type 'string'")
	}
	return n.Value, nil
}

func (p parser) strList(n *yaml.Node, path string) ([]string, error) {
	if n.Kind != yaml.SequenceNode {
		return nil, defErr(path, "is not of type 'array'")
	}
	out := []string{}
	for i, c := range n.Content {
		s, err := p.str(c, fmt.Sprintf("%s[%d]", path, i))
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func (p parser) requirement(n *yaml.Node, path string, allowDict bool) (Requirement, error) {
	switch n.Kind {
	case yaml.ScalarNode:
		s, err := p.str(n, path)
		if err != nil {
			return Requirement{}, err
		}
		if strings.Contains(s, "\n") {
			return Requirement{Kind: ReqText, Value: s}, nil
		}
		return Requirement{Kind: ReqFile, Value: s}, nil
	case yaml.SequenceNode:
		l, err := p.strList(n, path)
		return Requirement{Kind: ReqList, Lines: l}, err
	case yaml.MappingNode:
		if allowDict {
			return Requirement{}, defErr(path, "the inline mapping form is not supported by this renderer; give the requirements.yml content as a multi-line string or a file path")
		}
	}
	return Requirement{}, defErr(path, "is not valid under any of the given schemas")
}

func (parser) pipPackage(n *yaml.Node, path string) (*PipPackage, error) {
	pp := &PipPackage{}
	if n.Kind != yaml.MappingNode {
		return nil, defErr(path, "is not of type 'object'")
	}
	found := false
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i].Value, n.Content[i+1]
		if k != "package_pip" {
			return nil, defErr(path, "Additional properties are not allowed ('%s' was unexpected)", k)
		}
		if v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
			return nil, defErr(path+".package_pip", "is not of type 'string'")
		}
		pp.PackagePip = v.Value
		found = true
	}
	if !found {
		return nil, defErr(path, "'package_pip' is a required property")
	}
	return pp, nil
}

// ---------------------------------------------------------------------------
// Marshalling

// MarshalYAML renders the definition as an execution-environment.yml that
// ansible-builder 3.2.0 accepts and that ParseDefinition reads back to an
// equal Definition. Keys are emitted in a fixed order.
func (d *Definition) MarshalYAML() ([]byte, error) {
	m := mapNode()
	addKV(m, "version", intNode(3))
	if d.Images != nil {
		im := mapNode()
		if bi := d.Images.BaseImage; bi != nil {
			b := mapNode()
			addKV(b, "name", strNode(bi.Name))
			if bi.SignatureOriginalName != "" {
				addKV(b, "signature_original_name", strNode(bi.SignatureOriginalName))
			}
			addKV(im, "base_image", b)
		}
		addKV(m, "images", im)
	}
	if len(d.BuildArgDefaults) > 0 {
		b := mapNode()
		for _, k := range BuildArgKeys {
			if v, ok := d.BuildArgDefaults[k]; ok {
				addKV(b, k, strNode(v))
			}
		}
		addKV(m, "build_arg_defaults", b)
	}
	if dep := d.Dependencies; dep != nil {
		dm := mapNode()
		if dep.AnsibleCore != nil {
			addKV(dm, "ansible_core", pipNode(dep.AnsibleCore))
		}
		if dep.AnsibleRunner != nil {
			addKV(dm, "ansible_runner", pipNode(dep.AnsibleRunner))
		}
		if pi := dep.PythonInterpreter; pi != nil {
			pm := mapNode()
			if pi.PackageSystem != "" {
				addKV(pm, "package_system", strNode(pi.PackageSystem))
			}
			if pi.PythonPath != "" {
				addKV(pm, "python_path", strNode(pi.PythonPath))
			}
			addKV(dm, "python_interpreter", pm)
		}
		for _, kv := range []struct {
			k string
			r Requirement
		}{{"galaxy", dep.Galaxy}, {"python", dep.Python}, {"system", dep.System}} {
			switch kv.r.Kind {
			case ReqFile, ReqText:
				addKV(dm, kv.k, strNode(kv.r.Value))
			case ReqList:
				addKV(dm, kv.k, listNode(kv.r.Lines))
			}
		}
		if ex := dep.Exclude; ex != nil {
			em := mapNode()
			if ex.pythonSet || len(ex.Python) > 0 {
				addKV(em, "python", listNode(ex.Python))
			}
			if ex.systemSet || len(ex.System) > 0 {
				addKV(em, "system", listNode(ex.System))
			}
			if ex.collectionsSet || len(ex.AllFromCollections) > 0 {
				addKV(em, "all_from_collections", listNode(ex.AllFromCollections))
			}
			addKV(dm, "exclude", em)
		}
		addKV(m, "dependencies", dm)
	}
	if len(d.AdditionalBuildFiles) > 0 {
		l := &yaml.Node{Kind: yaml.SequenceNode}
		for _, f := range d.AdditionalBuildFiles {
			fm := mapNode()
			addKV(fm, "src", strNode(f.Src))
			addKV(fm, "dest", strNode(f.Dest))
			l.Content = append(l.Content, fm)
		}
		addKV(m, "additional_build_files", l)
	}
	if len(d.AdditionalBuildSteps) > 0 {
		sm := mapNode()
		for _, k := range StepSections {
			s, ok := d.AdditionalBuildSteps[k]
			if !ok {
				continue
			}
			if s.IsList {
				addKV(sm, k, listNode(s.Lines))
			} else {
				addKV(sm, k, strNode(s.Text))
			}
		}
		addKV(m, "additional_build_steps", sm)
	}
	if o := d.Options; o != nil {
		om := mapNode()
		if o.PackageManagerPath != nil {
			addKV(om, "package_manager_path", strNode(*o.PackageManagerPath))
		}
		for _, kv := range []struct {
			k string
			v *bool
		}{{"relax_passwd_permissions", o.RelaxPasswdPermissions}, {"skip_ansible_check", o.SkipAnsibleCheck}, {"skip_pip_install", o.SkipPipInstall}} {
			if kv.v != nil {
				addKV(om, kv.k, boolNode(*kv.v))
			}
		}
		if o.WorkdirNull {
			addKV(om, "workdir", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"})
		} else if o.Workdir != nil {
			addKV(om, "workdir", strNode(*o.Workdir))
		}
		if o.User != nil {
			addKV(om, "user", strNode(*o.User))
		}
		if ci := o.ContainerInit; ci != nil {
			cm := mapNode()
			for _, kv := range []struct {
				k string
				v *string
			}{{"package_pip", ci.PackagePip}, {"entrypoint", ci.Entrypoint}, {"cmd", ci.Cmd}} {
				if kv.v != nil {
					addKV(cm, kv.k, strNode(*kv.v))
				}
			}
			addKV(om, "container_init", cm)
		}
		if o.TagsSet || len(o.Tags) > 0 {
			addKV(om, "tags", listNode(o.Tags))
		}
		addKV(m, "options", om)
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{m}}
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return append([]byte("---\n"), buf.Bytes()...), nil
}

func mapNode() *yaml.Node { return &yaml.Node{Kind: yaml.MappingNode} }

func addKV(m *yaml.Node, k string, v *yaml.Node) {
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, v)
}

func strNode(s string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
	switch {
	case strings.Contains(s, "\n") && !strings.ContainsAny(s, "\r\t") && !strings.HasPrefix(s, " ") && !strings.HasPrefix(s, "\n"):
		n.Style = yaml.LiteralStyle
	case strings.Contains(s, "\n") || strings.ContainsAny(s, "\r\t"):
		n.Style = yaml.DoubleQuotedStyle
	default:
		// yaml.v3 quotes plain scalars that a resolver could read as
		// another type (including YAML 1.1 booleans, which PyYAML uses).
	}
	return n
}

func intNode(i int) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(i)}
}

func boolNode(b bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(b)}
}

func listNode(items []string) *yaml.Node {
	l := &yaml.Node{Kind: yaml.SequenceNode}
	if len(items) == 0 {
		l.Style = yaml.FlowStyle
	}
	for _, s := range items {
		l.Content = append(l.Content, strNode(s))
	}
	return l
}

func pipNode(p *PipPackage) *yaml.Node {
	m := mapNode()
	addKV(m, "package_pip", strNode(p.PackagePip))
	return m
}
