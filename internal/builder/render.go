package builder

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed scripts/assemble scripts/check_ansible scripts/check_galaxy scripts/entrypoint scripts/install-from-bindep scripts/introspect.py scripts/pip_install
var scriptFS embed.FS

// scriptFiles is the order ansible-builder copies them; order does not affect
// the output.
var scriptFiles = []string{
	"assemble", "install-from-bindep", "introspect.py", "check_galaxy",
	"check_ansible", "pip_install", "entrypoint",
}

// RenderOptions are the inputs to Render other than the definition: the
// equivalents of ansible-builder's CLI flags plus where relative paths
// resolve.
type RenderOptions struct {
	// BaseDir is the directory relative dependency files and
	// additional_build_files sources resolve against (ansible-builder uses
	// the definition file's directory).
	BaseDir string
	// VirtualSources maps an additional_build_files src to an in-memory
	// directory tree. A src found here is copied from the FS (as if it were a
	// directory on disk whose contents go to dest) instead of the disk. The
	// provider uses this for files it generates (PowerShell, lineage plugin).
	VirtualSources map[string]fs.FS
	// OutputFilename is Containerfile (default) or Dockerfile.
	OutputFilename string
	// Galaxy signature verification: --galaxy-keyring,
	// --galaxy-required-valid-signature-count and
	// --galaxy-ignore-signature-status-codes.
	GalaxyKeyring                     string
	GalaxyRequiredValidSignatureCount int
	GalaxyIgnoreSignatureStatusCodes  []string
}

// File is one rendered file.
type File struct {
	Data []byte
	Mode fs.FileMode
}

// Context is a rendered build context. Paths are slash-separated and relative
// to the context root; the Containerfile is one of them.
type Context struct {
	Containerfile     string
	ContainerfileName string
	Files             map[string]File
	Warnings          []string
}

// Paths returns the file paths in sorted order.
func (c *Context) Paths() []string {
	out := make([]string, 0, len(c.Files))
	for p := range c.Files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

type renderer struct {
	def      *Definition
	opts     RenderOptions
	res      resolved
	steps    []string
	files    map[string]File
	warnings []string
}

// Render produces the build context ansible-builder 3.2.0 `create` would
// write for def. It reads dependency files and additional build files from
// disk (or VirtualSources) but writes nothing.
func Render(def *Definition, opts RenderOptions) (*Context, error) {
	warnings, err := def.Validate()
	if err != nil {
		return nil, err
	}
	if opts.GalaxyKeyring == "" && (opts.GalaxyRequiredValidSignatureCount != 0 || len(opts.GalaxyIgnoreSignatureStatusCodes) > 0) {
		return nil, fmt.Errorf("--galaxy-required-valid-signature-count and --galaxy-ignore-signature-status-code may not be set without --galaxy-keyring")
	}
	if opts.OutputFilename == "" {
		opts.OutputFilename = DefaultOutputFilename
	}
	if opts.OutputFilename != "Containerfile" && opts.OutputFilename != "Dockerfile" {
		return nil, fmt.Errorf("output filename must be Containerfile or Dockerfile, not %q", opts.OutputFilename)
	}
	r := &renderer{def: def, opts: opts, res: def.resolve(), files: map[string]File{}, warnings: warnings}
	if err := r.prepare(); err != nil {
		return nil, err
	}
	var b strings.Builder
	for _, s := range r.steps {
		b.WriteString(s)
		b.WriteString("\n")
	}
	cf := b.String()
	r.files[opts.OutputFilename] = File{Data: []byte(cf), Mode: 0o644}
	sort.Strings(r.warnings)
	return &Context{Containerfile: cf, ContainerfileName: opts.OutputFilename, Files: r.files, Warnings: r.warnings}, nil
}

func (r *renderer) deps() *Dependencies {
	if r.def.Dependencies == nil {
		return &Dependencies{}
	}
	return r.def.Dependencies
}

// depContent mirrors get_dep_abs_path followed by reading the file. ok is
// false when the requirement is absent.
func (r *renderer) depContent(entry string, exclude bool) (data []byte, ok bool, err error) {
	d := r.deps()
	if exclude {
		ex := d.Exclude
		if ex == nil {
			return nil, false, nil
		}
		var l []string
		switch entry {
		case "python":
			l = ex.Python
		case "system":
			l = ex.System
		default:
			return nil, false, nil
		}
		if len(l) == 0 {
			return nil, false, nil
		}
		return []byte(strings.Join(l, "\n")), true, nil
	}
	var req Requirement
	switch entry {
	case "python":
		req = d.Python
	case "system":
		req = d.System
	case "galaxy":
		req = d.Galaxy
	}
	if !req.present() {
		return nil, false, nil
	}
	switch req.Kind {
	case ReqText:
		return []byte(req.Value), true, nil
	case ReqList:
		return []byte(strings.Join(req.Lines, "\n")), true, nil
	}
	p := req.Value
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.opts.BaseDir, p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, true, &DefinitionError{Msg: fmt.Sprintf("Dependency file %s does not exist.", p)}
		}
		return nil, true, err
	}
	return b, true, nil
}

func (r *renderer) hasDep(entry string, exclude bool) bool {
	d := r.deps()
	if exclude {
		if d.Exclude == nil {
			return false
		}
		switch entry {
		case "python":
			return len(d.Exclude.Python) > 0
		case "system":
			return len(d.Exclude.System) > 0
		}
		return false
	}
	switch entry {
	case "python":
		return d.Python.present()
	case "system":
		return d.System.present()
	case "galaxy":
		return d.Galaxy.present()
	}
	return false
}

func (r *renderer) anyDeps() bool {
	for _, ex := range []bool{false, true} {
		for _, e := range []string{"galaxy", "system", "python"} {
			if r.hasDep(e, ex) {
				return true
			}
		}
	}
	return false
}

func (r *renderer) add(steps ...string) { r.steps = append(r.steps, steps...) }

func (r *renderer) prepare() error {
	d := r.deps()
	r.insertGlobalArgs(true)

	r.add("# Base build stage", "FROM $EE_BASE_IMAGE AS base", "USER root", "ENV PIP_BREAK_SYSTEM_PACKAGES=1")
	r.insertGlobalArgs(false)
	if err := r.createFolderCopyFiles(); err != nil {
		return err
	}
	r.insertCustomSteps("prepend_base")
	if d.PythonInterpreter != nil && d.PythonInterpreter.PackageSystem != "" {
		r.add("RUN $PKGMGR install $PYPKG -y ; if [ -z $PKGMGR_PRESERVE_CACHE ]; then $PKGMGR clean all; fi")
	}
	if !r.res.skipPip {
		r.add("RUN /output/scripts/pip_install $PYCMD")
	}
	if r.ansibleRefInstallList() != "" {
		r.add("RUN $PYCMD -m pip install --no-cache-dir $ANSIBLE_INSTALL_REFS")
	}
	r.insertCustomSteps("append_base")

	if r.hasDep("galaxy", false) {
		r.add("", "# Galaxy build stage", "FROM base AS galaxy")
		r.insertGlobalArgs(false)
		r.insertCustomSteps("prepend_galaxy")
		r.add("RUN /output/scripts/check_galaxy")
		if r.anyDeps() {
			r.add("COPY "+UserContentSubfolder+" /build", "WORKDIR /build", "")
		}
		r.galaxyInstallSteps()
		r.insertCustomSteps("append_galaxy")
	}

	r.add("", "# Builder build stage", "FROM base AS builder", "ENV PIP_BREAK_SYSTEM_PACKAGES=1", "WORKDIR /build")
	r.insertGlobalArgs(false)
	r.add("RUN $PYCMD -m pip install --no-cache-dir bindep pyyaml packaging")
	r.insertCustomSteps("prepend_builder")
	r.galaxyCopySteps()
	r.introspectAssembleSteps()
	r.insertCustomSteps("append_builder")

	r.add("", "# Final build stage", "FROM base AS final", "ENV PIP_BREAK_SYSTEM_PACKAGES=1")
	r.insertGlobalArgs(false)
	r.insertCustomSteps("prepend_final")
	if !r.res.skipAnsible {
		r.add("RUN /output/scripts/check_ansible $PYCMD")
	}
	r.galaxyCopySteps()
	r.add("COPY --from=builder /output/ /output/", "RUN /output/scripts/install-from-bindep && rm -rf /output/wheels")
	if r.res.relaxPasswd {
		r.add("RUN chmod ug+rw /etc/passwd")
	}
	if r.res.workdir != "" {
		if wd := strings.TrimSpace(r.res.workdir); wd != "" {
			r.add(fmt.Sprintf("RUN mkdir -p %s && chgrp 0 %s && chmod -R ug+rwx %s", wd, wd, wd), "WORKDIR "+wd)
		}
	}
	if r.res.initPackagePip != "" {
		r.add(fmt.Sprintf("RUN $PYCMD -m pip install --no-cache-dir '%s'", r.res.initPackagePip))
	}
	r.insertCustomSteps("append_final")
	r.add("RUN rm -rf /output")
	r.add("LABEL ansible-execution-environment=true")
	if r.res.user != "" {
		r.add("USER " + r.res.user)
	}
	if r.res.initEntrypoint != "" {
		r.add("ENTRYPOINT " + r.res.initEntrypoint)
	}
	if r.res.initCmd != "" {
		r.add("CMD " + r.res.initCmd)
	}
	return nil
}

func (r *renderer) ansibleRefInstallList() string {
	d := r.deps()
	var refs []string
	if d.AnsibleCore != nil && d.AnsibleCore.PackagePip != "" {
		refs = append(refs, d.AnsibleCore.PackagePip)
	}
	if d.AnsibleRunner != nil && d.AnsibleRunner.PackagePip != "" {
		refs = append(refs, d.AnsibleRunner.PackagePip)
	}
	return strings.Join(refs, " ")
}

func (r *renderer) insertGlobalArgs(includeValues bool) {
	d := r.deps()
	ba := func(k string) string { return r.def.BuildArgDefaults[k] }
	pycmd := defaultPythonCmd
	pypkg := ""
	if pi := d.PythonInterpreter; pi != nil {
		if pi.PythonPath != "" {
			pycmd = pi.PythonPath
		}
		pypkg = pi.PackageSystem
	}
	type arg struct {
		name  string
		value string
		emit  bool
	}
	pi := d.PythonInterpreter
	args := []arg{
		{"EE_BASE_IMAGE", r.def.baseImage(), true},
		{"PYCMD", pycmd, true},
		// PYPKG is None (omitted) unless package_system is set; an
		// explicitly empty string is still emitted.
		{"PYPKG", pypkg, pi != nil && pi.hasPackageSystem()},
		{buildArgPreserveCache, ba(buildArgPreserveCache), true},
		{buildArgCollectionOpts, ba(buildArgCollectionOpts), true},
		{buildArgRoleOpts, ba(buildArgRoleOpts), true},
		{"ANSIBLE_INSTALL_REFS", r.ansibleRefInstallList(), r.ansibleRefInstallList() != ""},
		{"PKGMGR", r.res.pkgMgr, true},
	}
	for _, a := range args {
		if !a.emit {
			continue
		}
		if includeValues {
			r.add(fmt.Sprintf(`ARG %s="%s"`, a.name, a.value))
		} else {
			r.add("ARG " + a.name)
		}
	}
	r.add("")
}

func (pi *PythonInterpreter) hasPackageSystem() bool { return pi.PackageSystem != "" }

func (r *renderer) putFile(rel string, data []byte, mode fs.FileMode) {
	r.files[path.Join(UserContentSubfolder, rel)] = File{Data: data, Mode: mode}
}

func (r *renderer) createFolderCopyFiles() error {
	names := []struct{ entry, name string }{
		{"galaxy", StdGalaxyFilename}, {"python", StdPipFilename}, {"system", StdBindepFilename},
	}
	for _, n := range names {
		for _, ex := range []bool{false, true} {
			name := n.name
			if ex {
				name = "exclude-" + name
			}
			data, ok, err := r.depContent(n.entry, ex)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			r.putFile(name, data, 0o644)
		}
	}
	if ex := r.deps().Exclude; ex != nil && (ex.collectionsSet || len(ex.AllFromCollections) > 0) {
		r.putFile(ExclCollectionsFile, []byte(strings.Join(ex.AllFromCollections, "\n")), 0o644)
	}
	if r.opts.GalaxyKeyring != "" {
		b, err := os.ReadFile(r.opts.GalaxyKeyring)
		if err != nil {
			return fmt.Errorf("galaxy keyring: %w", err)
		}
		r.putFile(DefaultKeyringName, b, 0o644)
	}
	if err := r.additionalBuildFiles(); err != nil {
		return err
	}
	for _, s := range scriptFiles {
		b, err := scriptFS.ReadFile("scripts/" + s)
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o755)
		if s == "introspect.py" {
			mode = 0o644
		}
		r.putFile("scripts/"+s, b, mode)
	}
	r.add("COPY "+UserContentSubfolder+"/scripts/ /output/scripts/",
		"COPY "+UserContentSubfolder+"/scripts/entrypoint "+FinalImageBinPath+"/entrypoint")
	return nil
}

func (r *renderer) additionalBuildFiles() error {
	for _, e := range r.def.AdditionalBuildFiles {
		dest := path.Clean(strings.ReplaceAll(e.Dest, "\\", "/"))
		if vfs, ok := r.opts.VirtualSources[e.Src]; ok {
			if err := r.copyFS(vfs, ".", dest); err != nil {
				return fmt.Errorf("additional_build_files %q: %w", e.Src, err)
			}
			continue
		}
		var matches []string
		if filepath.IsAbs(e.Src) {
			if _, err := os.Stat(e.Src); err != nil {
				r.warnings = append(r.warnings, fmt.Sprintf("User build file %s does not exist.", e.Src))
				continue
			}
			matches = []string{e.Src}
		} else {
			m, err := filepath.Glob(filepath.Join(r.opts.BaseDir, filepath.FromSlash(e.Src)))
			if err != nil {
				return fmt.Errorf("additional_build_files %q: %w", e.Src, err)
			}
			if len(m) == 0 {
				r.warnings = append(r.warnings, fmt.Sprintf("No matches for '%s' in additional_build_files.", e.Src))
				continue
			}
			matches = m
		}
		for _, m := range matches {
			st, err := os.Stat(m)
			if err != nil {
				return err
			}
			if st.IsDir() {
				if err := r.copyFS(os.DirFS(m), ".", dest); err != nil {
					return fmt.Errorf("additional_build_files %q: %w", e.Src, err)
				}
				continue
			}
			b, err := os.ReadFile(m)
			if err != nil {
				return err
			}
			r.putFile(path.Join(dest, filepath.Base(m)), b, st.Mode().Perm())
		}
	}
	return nil
}

func (r *renderer) copyFS(fsys fs.FS, root, dest string) error {
	return fs.WalkDir(fsys, root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if de.IsDir() {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if info, err := de.Info(); err == nil && info.Mode().Perm() != 0 {
			mode = info.Mode().Perm()
		}
		r.putFile(path.Join(dest, p), b, mode)
		return nil
	})
}

func (r *renderer) insertCustomSteps(section string) {
	s, ok := r.def.AdditionalBuildSteps[section]
	if !ok || s.empty() {
		return
	}
	r.add(s.lines()...)
}

func (r *renderer) galaxyInstallSteps() {
	env := ""
	opts := fmt.Sprintf(`-r %s --collections-path "%s"`, StdGalaxyFilename, baseCollectionsPath)
	for _, c := range r.opts.GalaxyIgnoreSignatureStatusCodes {
		opts += " --ignore-signature-status-code " + c
	}
	if r.opts.GalaxyRequiredValidSignatureCount != 0 {
		opts += fmt.Sprintf(" --required-valid-signature-count %d", r.opts.GalaxyRequiredValidSignatureCount)
	}
	if r.opts.GalaxyKeyring != "" {
		opts += fmt.Sprintf(` --keyring "%s"`, DefaultKeyringName)
	} else {
		env = "ANSIBLE_GALAXY_DISABLE_GPG_VERIFY=1 "
	}
	r.add("RUN mkdir -p " + path.Dir(baseCollectionsPath))
	r.add(fmt.Sprintf(`RUN ansible-galaxy role install $ANSIBLE_GALAXY_CLI_ROLE_OPTS -r %s --roles-path "%s"`, StdGalaxyFilename, baseRolesPath))
	r.add(fmt.Sprintf("RUN %sansible-galaxy collection install $ANSIBLE_GALAXY_CLI_COLLECTION_OPTS %s", env, opts))
}

func (r *renderer) galaxyCopySteps() {
	if r.hasDep("galaxy", false) {
		dir := path.Dir(baseCollectionsPath)
		r.add("", fmt.Sprintf("COPY --from=galaxy %s %s", dir, dir), "")
	}
}

func (r *renderer) addCopyForFile(name string) bool {
	if _, ok := r.files[path.Join(UserContentSubfolder, name)]; ok {
		r.add(fmt.Sprintf("COPY %s %s", path.Join(UserContentSubfolder, name), name))
		return true
	}
	return false
}

func (r *renderer) introspectAssembleSteps() {
	if !r.anyDeps() {
		return
	}
	cmd := "RUN $PYCMD /output/scripts/introspect.py introspect"
	for _, x := range []struct{ opt, exOpt, file string }{
		{"--user-pip", "--exclude-pip-reqs", StdPipFilename},
		{"--user-bindep", "--exclude-bindep-reqs", StdBindepFilename},
	} {
		if r.addCopyForFile(x.file) {
			cmd += fmt.Sprintf(" %s=%s", x.opt, x.file)
		}
		if r.addCopyForFile("exclude-" + x.file) {
			cmd += fmt.Sprintf(" %s=exclude-%s", x.exOpt, x.file)
		}
	}
	if r.addCopyForFile(ExclCollectionsFile) {
		cmd += " --exclude-collection-reqs=" + ExclCollectionsFile
	}
	cmd += " --write-bindep=/tmp/src/bindep.txt --write-pip=/tmp/src/requirements.txt"
	r.add(cmd, "RUN /output/scripts/assemble")
}
