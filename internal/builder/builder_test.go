package builder

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// driftImage runs the real ansible-builder. Pinned by digest so the drift
// result is reproducible; ansible-builder itself is pinned by pip.
const driftImage = "python:3.12-slim@sha256:b18b261e1b4974b4f321451ad5251ded85abb22c2b8b262da527dda1d031ab30"

func goldenCases(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	if len(out) < 4 {
		t.Fatalf("expected at least 4 golden cases, found %v", out)
	}
	return out
}

// caseOptions reads testdata/<case>/args.txt (ansible-builder CLI flags, one
// token per line) into RenderOptions.
func caseOptions(t *testing.T, name string) RenderOptions {
	t.Helper()
	inputDir, _ := filepath.Abs(filepath.Join("testdata", name, "input"))
	opts := RenderOptions{BaseDir: inputDir}
	b, err := os.ReadFile(filepath.Join("testdata", name, "args.txt"))
	if os.IsNotExist(err) {
		return opts
	}
	if err != nil {
		t.Fatal(err)
	}
	toks := strings.Fields(string(b))
	for i := 0; i+1 < len(toks); i += 2 {
		switch toks[i] {
		case "--galaxy-keyring":
			opts.GalaxyKeyring = filepath.Join(inputDir, toks[i+1])
		case "--galaxy-required-valid-signature-count":
			n, err := strconv.Atoi(toks[i+1])
			if err != nil {
				t.Fatal(err)
			}
			opts.GalaxyRequiredValidSignatureCount = n
		case "--galaxy-ignore-signature-status-codes":
			opts.GalaxyIgnoreSignatureStatusCodes = append(opts.GalaxyIgnoreSignatureStatusCodes, toks[i+1])
		default:
			t.Fatalf("unknown arg %q", toks[i])
		}
	}
	return opts
}

func renderCase(t *testing.T, name string) (*Definition, *Context) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name, "input", "execution-environment.yml"))
	if err != nil {
		t.Fatal(err)
	}
	def, err := ParseDefinition(b)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ctx, err := Render(def, caseOptions(t, name))
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	return def, ctx
}

// readTree reads every file under dir into slash-path -> content.
func readTree(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if de.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		b, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func compareTrees(t *testing.T, label string, want map[string][]byte, got *Context) {
	t.Helper()
	for p, w := range want {
		g, ok := got.Files[p]
		if !ok {
			t.Errorf("%s: Go render lacks %s", label, p)
			continue
		}
		if !bytes.Equal(w, g.Data) {
			t.Errorf("%s: %s differs\n--- ansible-builder\n%s\n--- Go\n%s", label, p, w, g.Data)
		}
	}
	for p := range got.Files {
		if _, ok := want[p]; !ok {
			t.Errorf("%s: Go render has extra file %s", label, p)
		}
	}
}

// TestGolden compares the Go render with real ansible-builder 3.2.0 output
// checked in under testdata/<case>/expected (regenerate with
// ANSIBLE_BUILDER_DRIFT=update go test ./internal/builder -run TestDrift).
func TestGolden(t *testing.T) {
	for _, name := range goldenCases(t) {
		t.Run(name, func(t *testing.T) {
			_, ctx := renderCase(t, name)
			exp := filepath.Join("testdata", name, "expected")
			if _, err := os.Stat(exp); err != nil {
				t.Fatalf("missing golden %s: %v", exp, err)
			}
			compareTrees(t, name, readTree(t, exp), ctx)
		})
	}
}

// TestRoundTrip checks MarshalYAML output parses back to the same render.
func TestRoundTrip(t *testing.T) {
	for _, name := range goldenCases(t) {
		t.Run(name, func(t *testing.T) {
			def, ctx := renderCase(t, name)
			y, err := def.MarshalYAML()
			if err != nil {
				t.Fatal(err)
			}
			def2, err := ParseDefinition(y)
			if err != nil {
				t.Fatalf("reparse: %v\n%s", err, y)
			}
			ctx2, err := Render(def2, caseOptions(t, name))
			if err != nil {
				t.Fatal(err)
			}
			if ctx.SHA256() != ctx2.SHA256() {
				t.Fatalf("round trip changed the render\n%s", y)
			}
		})
	}
}

// driftOwnershipTrap is the first thing every script run by driftDocker does.
// The container runs as root, so everything it writes under /work/out is
// owned by uid 0, and ansible-builder 3.2.0 writes some files (for example
// _build/exclude-collections.txt and _build/keyring.gpg) with mode 0600. On
// Linux the test user can then neither open them nor remove them when
// t.TempDir cleans up ("permission denied"). On Windows and macOS Docker
// Desktop maps ownership and mode, so this never showed up there. The trap
// hands /work/out to the invoking user and makes it readable, also when the
// script fails half way.
//
// The chown only runs when /work looks owned by HOST_UID from inside the container, that is when
// the bind mount keeps host ids (Docker on Linux, rootful Podman). Under rootless Podman the host
// user is container root, so /work appears owned by 0, everything the container wrote already
// belongs to the host user, and chown to HOST_UID would hand the files to a sub-uid the host user
// cannot remove (CI run 47877620239, rootless: "unlinkat ...: permission denied"). The chmod runs
// in every case.
const driftOwnershipTrap = `trap '[ -d /work/out ] && [ -n "$HOST_UID" ] && [ "$(stat -c %u /work)" = "$HOST_UID" ] && chown -R "$HOST_UID:$HOST_GID" /work/out; [ -d /work/out ] && chmod -R u+rwX,go+rX /work/out; true' EXIT
`

// driftDocker returns the docker run of script (a path under /work) in the drift
// image with work mounted at /work and the invoking user's ids for the trap.
func driftDocker(work, script string) *exec.Cmd {
	args := []string{"run", "--rm", "-v", work + ":/work"}
	if uid := os.Getuid(); uid >= 0 { // -1 on Windows
		args = append(args, "-e", "HOST_UID="+strconv.Itoa(uid), "-e", "HOST_GID="+strconv.Itoa(os.Getgid()))
	}
	return exec.Command("docker", append(args, driftImage, "sh", script)...)
}

// TestDriftOutputUsable stands in for ansible-builder's file modes: a root
// container writes a 0600 file and a 0700 directory under /work/out, and the
// test user must be able to read them and have t.TempDir remove them. It fails
// on Linux without driftOwnershipTrap. Same gate as TestDrift.
func TestDriftOutputUsable(t *testing.T) {
	if os.Getenv("ANSIBLE_BUILDER_DRIFT") == "" {
		t.Skip("set ANSIBLE_BUILDER_DRIFT=1 to run the drift container")
	}
	work := t.TempDir()
	script := driftOwnershipTrap + `umask 077
mkdir -p /work/out/c/_build/sub
echo secret > /work/out/c/_build/exclude-collections.txt
echo key > /work/out/c/_build/sub/keyring.gpg
`
	if err := os.WriteFile(filepath.Join(work, "run.sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := driftDocker(work, "/work/run.sh").CombinedOutput(); err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	for _, f := range []string{"exclude-collections.txt", "sub/keyring.gpg"} {
		if _, err := os.ReadFile(filepath.Join(work, "out", "c", "_build", filepath.FromSlash(f))); err != nil {
			t.Errorf("%v", err)
		}
	}
}

// TestDrift runs the real ansible-builder 3.2.0 `create` in a container on
// every golden definition (as written, and as re-marshalled by MarshalYAML)
// and diffs the result against the Go render. Opt-in: ANSIBLE_BUILDER_DRIFT=1
// (or =update to rewrite testdata/<case>/expected). Needs docker and network
// access to PyPI.
func TestDrift(t *testing.T) {
	mode := os.Getenv("ANSIBLE_BUILDER_DRIFT")
	if mode == "" {
		t.Skip("set ANSIBLE_BUILDER_DRIFT=1 to run ansible-builder " + AnsibleBuilderVersion + " in docker")
	}
	work := t.TempDir()
	cases := goldenCases(t)
	for _, name := range cases {
		dst := filepath.Join(work, "cases", name)
		if err := os.CopyFS(dst, os.DirFS(filepath.Join("testdata", name, "input"))); err != nil {
			t.Fatal(err)
		}
		args, _ := os.ReadFile(filepath.Join("testdata", name, "args.txt"))
		if err := os.WriteFile(filepath.Join(dst, ".args"), args, 0o644); err != nil {
			t.Fatal(err)
		}
		def, _ := renderCase(t, name)
		y, err := def.MarshalYAML()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, ".roundtrip.yml"), y, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := `set -e
pip install -q --disable-pip-version-check --root-user-action=ignore ansible-builder==` + AnsibleBuilderVersion + ` >/dev/null
ansible-builder --version
for d in /work/cases/*/; do
  c=$(basename "$d")
  cd "$d"
  args=$(cat .args)
  ansible-builder create -v0 -f execution-environment.yml -c "/work/out/$c/orig" --output-filename Containerfile $args
  ansible-builder create -v0 -f .roundtrip.yml -c "/work/out/$c/roundtrip" --output-filename Containerfile $args
done
`
	if err := os.WriteFile(filepath.Join(work, "run.sh"), []byte(driftOwnershipTrap+script), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := driftDocker(work, "/work/run.sh").CombinedOutput()
	t.Logf("docker output:\n%s", out)
	if err != nil {
		t.Fatalf("docker run: %v", err)
	}
	for _, name := range cases {
		_, ctx := renderCase(t, name)
		orig := filepath.Join(work, "out", name, "orig")
		compareTrees(t, name+"/orig", readTree(t, orig), ctx)
		compareTrees(t, name+"/roundtrip", readTree(t, filepath.Join(work, "out", name, "roundtrip")), ctx)
		if mode == "update" {
			exp := filepath.Join("testdata", name, "expected")
			if err := os.RemoveAll(exp); err != nil {
				t.Fatal(err)
			}
			if err := os.CopyFS(exp, os.DirFS(orig)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestVirtualSourcesAndHash(t *testing.T) {
	def := &Definition{
		Images: &Images{BaseImage: &Image{Name: "registry.access.redhat.com/ubi9/ubi:9.6"}},
		Dependencies: &Dependencies{
			AnsibleCore:   &PipPackage{PackagePip: "ansible-core==2.18.6"},
			AnsibleRunner: &PipPackage{PackagePip: "ansible-runner==2.4.1"},
			Python:        RequirementText("requests==2.32.3\n"),
		},
		AdditionalBuildFiles: []BuildFile{{Src: "virtual-plugin", Dest: "lineage_plugin"}},
		AdditionalBuildSteps: map[string]Steps{"append_final": StepsList("RUN echo hi")},
	}
	vfs := fstest.MapFS{
		"pyproject.toml":         {Data: []byte("[project]\nname='x'\n")},
		"tf_lineage/__init__.py": {Data: []byte("")},
	}
	ctx, err := Render(def, RenderOptions{VirtualSources: map[string]fs.FS{"virtual-plugin": vfs}})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"_build/lineage_plugin/pyproject.toml", "_build/lineage_plugin/tf_lineage/__init__.py", "_build/requirements.txt", "Containerfile"} {
		if _, ok := ctx.Files[p]; !ok {
			t.Errorf("missing %s in %v", p, ctx.Paths())
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "unrelated.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "_build", "stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "_build", "stale", "old"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ctx.WriteTo(dir); err != nil {
		t.Fatal(err)
	}
	got, err := HashDir(dir, "Containerfile")
	if err != nil {
		t.Fatal(err)
	}
	if got != ctx.SHA256() {
		t.Fatalf("HashDir %s != SHA256 %s", got, ctx.SHA256())
	}
	if _, err := os.Stat(filepath.Join(dir, "unrelated.txt")); err != nil {
		t.Fatalf("unrelated file removed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "_build", "requirements.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got2, _ := HashDir(dir, "Containerfile"); got2 == got {
		t.Fatal("hash did not change after edit")
	}
}

func TestParseErrors(t *testing.T) {
	for name, y := range map[string]string{
		"unknown top key":    "version: 3\npowershell: {}\n",
		"v1":                 "version: 1\n",
		"bad option":         "version: 3\noptions:\n  nope: true\n",
		"bool type":          "version: 3\noptions:\n  skip_pip_install: 'yes'\n",
		"galaxy mapping":     "version: 3\ndependencies:\n  galaxy:\n    collections: []\n",
		"build file no dest": "version: 3\nadditional_build_files:\n  - src: x\n",
		"core w/o pip":       "version: 3\ndependencies:\n  ansible_core: {}\n",
		"bad step key":       "version: 3\nadditional_build_steps:\n  prepend: [x]\n",
	} {
		if _, err := ParseDefinition([]byte(y)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	d, err := ParseDefinition([]byte("version: 3\nimages:\n  base_image:\n    name: noTag\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Render(d, RenderOptions{}); err == nil || !strings.Contains(err.Error(), "requires a tag") {
		t.Fatalf("want tag error, got %v", err)
	}
	d, _ = ParseDefinition([]byte("version: 3\nadditional_build_files:\n  - src: x\n    dest: ../up\n"))
	if _, err := Render(d, RenderOptions{}); err == nil {
		t.Fatal("want dest error")
	}
}

func TestSplitLines(t *testing.T) {
	got := pySplitLines("a\r\nb\rc\nd\x0be")
	want := []string{"a", "b", "c", "d", "e"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
}
