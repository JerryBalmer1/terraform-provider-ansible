package datadir

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

func testdata(parts ...string) string {
	return filepath.Join(append([]string{"..", "testdata"}, parts...)...)
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// goldenDataDirs mirrors the DataDirs whose rendering is checked in under
// testdata/<scenario>/input (the input the golden transmit streams were
// captured from). The stream package has the same definitions.
func goldenDataDirs(t *testing.T) map[string]DataDir {
	return map[string]DataDir{
		"basic": {
			Project:   os.DirFS(testdata("basic", "input", "project")),
			Inventory: mustRead(t, testdata("basic", "input", "inventory", "hosts")),
			EnvVars:   map[string]any{"TPA_NON_SECRET": "visible-envvar"},
			Ident:     "fixed-ident",
			Playbook:  "site.yml",
		},
		"secrets": {
			Project:       os.DirFS(testdata("secrets", "input", "project")),
			Inventory:     mustRead(t, testdata("secrets", "input", "inventory", "hosts")),
			ExtraVars:     map[string]any{"tpa_extra": "fake-extravar-value"},
			Passwords:     map[string]string{`^SSH password:\s*?$`: "FAKE-ssh-password-2222"},
			SSHKey:        mustRead(t, testdata("secrets", "input", "env", "ssh_key")),
			VaultPassword: []byte("FAKE-vault-password-0000\n"),
			Ident:         "fixed-ident",
			Playbook:      "site.yml",
		},
	}
}

func readTree(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		b, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFilesMatchesGoldenInput(t *testing.T) {
	for name, d := range goldenDataDirs(t) {
		t.Run(name, func(t *testing.T) {
			got, err := d.Files()
			if err != nil {
				t.Fatal(err)
			}
			want := readTree(t, testdata(name, "input"))
			for p, w := range want {
				if g, ok := got[p]; !ok {
					t.Errorf("missing %s", p)
				} else if !bytes.Equal(g, w) {
					t.Errorf("%s differs:\n got %q\nwant %q", p, g, w)
				}
			}
			for p := range got {
				if _, ok := want[p]; !ok {
					t.Errorf("unexpected %s", p)
				}
			}
		})
	}
}

func TestEntriesOrderAndModes(t *testing.T) {
	d := goldenDataDirs(t)["secrets"]
	entries, err := d.Entries()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		s := e.Path
		if e.IsDir() {
			s += "/"
		}
		got = append(got, s+" "+e.Mode.Perm().String())
	}
	want := []string{
		"env/ -rwxr-xr-x",
		"inventory/ -rwxr-xr-x",
		"project/ -rwxr-xr-x",
		"env/cmdline -rw-r--r--",
		"env/extravars -rw-r--r--",
		"env/passwords -rw-------",
		"env/settings -rw-r--r--",
		"env/ssh_key -rw-------",
		"env/vault_password -rw-------",
		"inventory/hosts -rw-r--r--",
		"project/site.yml -rw-r--r--",
		"project/vars/ -rwxr-xr-x",
		"project/vars/vaulted.yml -rw-r--r--",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("entries:\n got %q\nwant %q", got, want)
	}
}

func TestSecretsNeverInEnvvarsOrExtravars(t *testing.T) {
	d := goldenDataDirs(t)["secrets"]
	files, err := d.Files()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{EnvVarsFile, ExtraVarsFile, SettingsFile, CmdlineFile} {
		for _, secret := range []string{"FAKE-ssh-password", "FAKE-vault-password", "PRIVATE KEY"} {
			if bytes.Contains(files[p], []byte(secret)) {
				t.Errorf("%s contains %q", p, secret)
			}
		}
	}
}

func TestSettingsAlwaysSuppressEnvFiles(t *testing.T) {
	files, err := DataDir{Settings: Settings{IdleTimeout: 5}}.Files()
	if err != nil {
		t.Fatal(err)
	}
	if got := string(files[SettingsFile]); got != `{"idle_timeout":5,"suppress_env_files":true}`+"\n" {
		t.Fatalf("settings = %q", got)
	}
}

func TestCmdlineAndVault(t *testing.T) {
	files, err := DataDir{
		Cmdline:       []string{"--diff", "--tags", "a b", "it's"},
		VaultPassword: []byte("x"),
		VaultID:       "prod",
	}.Files()
	if err != nil {
		t.Fatal(err)
	}
	want := `--diff --tags 'a b' 'it'"'"'s' --vault-id prod@../env/vault_password` + "\n"
	if got := string(files[CmdlineFile]); got != want {
		t.Fatalf("cmdline = %q, want %q", got, want)
	}
	if string(files[VaultPasswordFile]) != "x" {
		t.Fatal("vault password not written verbatim")
	}
}

func TestEntriesExecBitAndEmptyDirs(t *testing.T) {
	d := DataDir{Project: fstest.MapFS{
		"run.sh":        {Data: []byte("#!/bin/sh\n"), Mode: 0o755},
		"roles/x/a.yml": {Data: []byte("a")},
		"empty":         {Mode: fs.ModeDir | 0o755},
	}}
	entries, err := d.Entries()
	if err != nil {
		t.Fatal(err)
	}
	modes := map[string]fs.FileMode{}
	for _, e := range entries {
		modes[e.Path] = e.Mode
	}
	if modes["project/run.sh"] != ExecMode {
		t.Errorf("run.sh mode %v", modes["project/run.sh"])
	}
	if !modes["project/empty"].IsDir() {
		t.Errorf("empty dir missing: %v", modes)
	}
	if !modes["project/roles/x"].IsDir() {
		t.Errorf("implied dir missing")
	}
}

func TestErrors(t *testing.T) {
	cases := map[string]DataDir{
		"vault id without password": {VaultID: "x"},
		"bad vault id":              {VaultID: "a@b", VaultPassword: []byte("p")},
		"ident with slash":          {Ident: "../x"},
		"playbook escapes":          {Playbook: "../site.yml"},
		"absolute playbook":         {Playbook: "/site.yml"},
	}
	for name, d := range cases {
		if _, err := d.Files(); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestShellJoin(t *testing.T) {
	got := ShellJoin([]string{"", "a", "a=b,c:d/e@f%g+h.-_", "$x", "a'b"})
	want := `'' a a=b,c:d/e@f%g+h.-_ '$x' 'a'"'"'b'`
	if got != want {
		t.Fatalf("%s != %s", got, want)
	}
	if strings.Contains(ShellJoin([]string{"a\nb"}), "\n'") {
		t.Fatal("newline handling")
	}
}

func TestShellQuoteQuotesUnsafe(t *testing.T) {
	for in, want := range map[string]string{
		"--check":      "--check",
		"my task":      "'my task'",
		"it's":         `'it'"'"'s'`,
		"a;rm -rf /":   "'a;rm -rf /'",
		"":             "''",
		"id@../env/vp": "id@../env/vp",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}
