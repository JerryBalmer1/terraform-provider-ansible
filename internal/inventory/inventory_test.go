package inventory

import (
	"reflect"
	"strings"
	"testing"
)

func TestExpandHostPattern(t *testing.T) {
	for _, tc := range []struct {
		in    string
		want  []string
		port  int
		isErr bool
	}{
		{in: "web01", want: []string{"web01"}},
		{in: "web[01:03]", want: []string{"web01", "web02", "web03"}},
		{in: "web[1:3].example.com", want: []string{"web1.example.com", "web2.example.com", "web3.example.com"}},
		{in: "db-[a:c]", want: []string{"db-a", "db-b", "db-c"}},
		{in: "n[0:10:5]", want: []string{"n0", "n5", "n10"}},
		{in: "r[1:2]c[a:b]", want: []string{"r1ca", "r1cb", "r2ca", "r2cb"}},
		{in: "host:2222", want: []string{"host"}, port: 2222},
		{in: "web[01:02]:22", want: []string{"web01", "web02"}, port: 22},
		{in: "[fe80::1]:22", want: []string{"fe80::1"}, port: 22},
		{in: "fe80::1", want: []string{"fe80::1"}},
		{in: "10.0.0.1", want: []string{"10.0.0.1"}},
		{in: "web[01:3]", isErr: true},
		{in: "web[3:1]", isErr: true},
		{in: "host:abc", isErr: true},
	} {
		got, port, err := ExpandHostPattern(tc.in)
		if tc.isErr {
			if err == nil {
				t.Errorf("%s: expected error, got %v", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) || port != tc.port {
			t.Errorf("%s: got %v port %d, want %v port %d", tc.in, got, port, tc.want, tc.port)
		}
	}
}

func TestParseINIValue(t *testing.T) {
	for in, want := range map[string]any{
		"5":          int64(5),
		"-3":         int64(-3),
		"0x1f":       int64(31),
		"1_000":      int64(1000),
		"010":        "010",
		"1.5":        1.5,
		"1e3":        1000.0,
		"True":       true,
		"False":      false,
		"None":       nil,
		"true":       "true",
		"'quoted'":   "quoted",
		`"a\tb"`:     "a\tb",
		"[1, 'a']":   []any{int64(1), "a"},
		"(1,)":       []any{int64(1)},
		"{'k': [1]}": map[string]any{"k": []any{int64(1)}},
		"10.0.0.1":   "10.0.0.1",
		"bar baz":    "bar baz",
		"1 # c":      int64(1),
		"foo # c":    "foo # c",
		"[1, 2":      "[1, 2",
	} {
		if got := parseINIValue(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %#v want %#v", in, got, want)
		}
	}
}

func TestShlexSplit(t *testing.T) {
	got, err := shlexSplit(`web01 a="x y" b='q "r"' c=d\ e f=g#comment h=i`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"web01", "a=x y", `b=q "r"`, "c=d e", "f=g"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
	if _, err := shlexSplit(`a="unterminated`); err == nil {
		t.Fatal("expected error")
	}
}

const sampleINI = `
# comment
lonely ansible_host=192.0.2.9

[web]
web[01:02] ansible_user=deploy http_port=8080
web03:2222 ansible_host="10.0.0.3"  ; not a comment marker mid-line

[db]
db01 ansible_python_interpreter=/usr/bin/python3 tags="['a', 'b']"

[prod:children]
web
db

[prod:vars]
env=prod
replicas=3
quoted="hello world"

[all:vars]
ntp=pool.ntp.org
`

func TestParseINI(t *testing.T) {
	// The `;` mid-line is not a comment for shlex, so it becomes a token
	// and must fail key=value parsing exactly like ansible.
	if _, err := ParseINI(sampleINI); err == nil || !strings.Contains(err.Error(), "expected key=value") {
		t.Fatalf("expected key=value error, got %v", err)
	}
	inv, err := ParseINI(strings.Replace(sampleINI, "  ; not a comment marker mid-line", "  # trailing comment", 1))
	if err != nil {
		t.Fatal(err)
	}
	if got := inv.SortedHostNames(); !reflect.DeepEqual(got, []string{"db01", "lonely", "web01", "web02", "web03"}) {
		t.Fatalf("hosts = %v", got)
	}
	if v := inv.Hosts["web01"].Vars; v["http_port"] != int64(8080) || v["ansible_user"] != "deploy" {
		t.Fatalf("web01 vars = %v", v)
	}
	if v := inv.Hosts["web03"].Vars; v["ansible_port"] != int64(2222) || v["ansible_host"] != "10.0.0.3" {
		t.Fatalf("web03 vars = %v", v)
	}
	// shlex removes the quotes, then literal_eval turns the list into a list.
	if v := inv.Hosts["db01"].Vars["tags"]; !reflect.DeepEqual(v, []any{"a", "b"}) {
		t.Fatalf("db01 tags = %#v", v)
	}
	prod := inv.Groups["prod"]
	if !reflect.DeepEqual(prod.Children, []string{"web", "db"}) {
		t.Fatalf("prod children = %v", prod.Children)
	}
	if prod.Vars["replicas"] != int64(3) || prod.Vars["quoted"] != "hello world" || prod.Vars["env"] != "prod" {
		t.Fatalf("prod vars = %v", prod.Vars)
	}
	if inv.Groups["all"].Vars["ntp"] != "pool.ntp.org" {
		t.Fatalf("all vars = %v", inv.Groups["all"].Vars)
	}
	if got := inv.HostGroups("lonely"); !reflect.DeepEqual(got, []string{"ungrouped"}) {
		t.Fatalf("lonely groups = %v", got)
	}
}

func TestParseINIErrors(t *testing.T) {
	for name, in := range map[string]string{
		"vars undefined": "[ghost:vars]\nx=1\n",
		"bad section":    "[web:bogus]\nh\n",
		"spaces":         "[web servers]\nh\n",
		"no equals":      "[web]\nh1 novalue\n",
		"vars no equals": "[web]\nh\n[web:vars]\nnovalue\n",
		"cycle":          "[a:children]\nb\n[b:children]\na\n",
	} {
		if _, err := ParseINI(in); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	// vars before declaration is fine when declared later.
	if _, err := ParseINI("[web:vars]\nx=1\n[web]\nh1\n"); err != nil {
		t.Errorf("late declaration: %v", err)
	}
}

const sampleYAML = `
all:
  vars:
    ntp: pool.ntp.org
  hosts:
    lonely:
  children:
    prod:
      vars:
        env: prod
      children:
        web:
          hosts:
            web[01:02]:
              ansible_user: deploy
              http_port: 8080
            web03:2222:
        db:
          hosts:
            db01:
              tags: [a, b]
              secret: !vault |
                $ANSIBLE_VAULT;1.1;AES256
                3132
`

func TestParseYAML(t *testing.T) {
	inv, err := ParseYAML(sampleYAML)
	if err != nil {
		t.Fatal(err)
	}
	if got := inv.SortedHostNames(); !reflect.DeepEqual(got, []string{"db01", "lonely", "web01", "web02", "web03"}) {
		t.Fatalf("hosts = %v", got)
	}
	if v := inv.Hosts["web02"].Vars; v["http_port"] != int64(8080) {
		t.Fatalf("web02 vars = %v", v)
	}
	if v := inv.Hosts["web03"].Vars; v["ansible_port"] != int64(2222) {
		t.Fatalf("web03 vars = %v", v)
	}
	if s, _ := inv.Hosts["db01"].Vars["secret"].(string); !strings.HasPrefix(s, "$ANSIBLE_VAULT;1.1;AES256") {
		t.Fatalf("vault tag not preserved as string: %#v", inv.Hosts["db01"].Vars["secret"])
	}
	if got, _ := inv.Groups["prod"].SortedMembers(); len(got) != 0 {
		t.Fatalf("prod hosts = %v", got)
	}
	_, ch := inv.Groups["prod"].SortedMembers()
	if !reflect.DeepEqual(ch, []string{"db", "web"}) {
		t.Fatalf("prod children = %v", ch)
	}
	if inv.Groups["all"].Vars["ntp"] != "pool.ntp.org" {
		t.Fatal("all vars missing")
	}
}

func TestParseScriptJSON(t *testing.T) {
	inv, err := Parse(`{"_meta":{"hostvars":{"a":{"x":1}}},"all":{"children":["ungrouped","g"]},"g":{"hosts":["a","b"],"vars":{"v":true}},"ungrouped":{}}`, "")
	if err != nil {
		t.Fatal(err)
	}
	if inv.Hosts["a"].Vars["x"] != int64(1) || inv.Groups["g"].Vars["v"] != true {
		t.Fatalf("got %+v", inv)
	}
	if got := inv.HostGroups("b"); !reflect.DeepEqual(got, []string{"g"}) {
		t.Fatalf("b groups = %v", got)
	}
}

func TestParseAutoAndPlugin(t *testing.T) {
	if inv, err := Parse("web01\nweb02 x=1\n", ""); err != nil || len(inv.Hosts) != 2 {
		t.Fatalf("auto INI: %v %v", inv, err)
	}
	if inv, err := Parse("[web]\nh1\n", "auto"); err != nil || len(inv.Hosts) != 1 {
		t.Fatalf("auto INI section: %v %v", inv, err)
	}
	if _, err := Parse("plugin: amazon.aws.aws_ec2\n", ""); err == nil {
		t.Fatal("plugin config should be rejected")
	}
	if inv, err := Parse("# only comments\n", ""); err != nil || len(inv.Hosts) != 0 {
		t.Fatalf("empty: %v %v", inv, err)
	}
	if _, err := Parse("x", "toml"); err == nil {
		t.Fatal("unknown format should fail")
	}
}

func TestRenderYAMLRoundTrip(t *testing.T) {
	inv, err := ParseYAML(sampleYAML)
	if err != nil {
		t.Fatal(err)
	}
	out, err := inv.RenderYAML()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseYAML(out)
	if err != nil {
		t.Fatalf("re-parse: %v\n%s", err, out)
	}
	out2, _ := again.RenderYAML()
	if out != out2 {
		t.Fatalf("render not stable:\n%s\n---\n%s", out, out2)
	}
	if !reflect.DeepEqual(inv.Hosts["web01"].Vars, again.Hosts["web01"].Vars) {
		t.Fatalf("vars changed: %v vs %v", inv.Hosts["web01"].Vars, again.Hosts["web01"].Vars)
	}
}

func TestRenderYAMLExact(t *testing.T) {
	inv := New()
	inv.Group("all").Vars["region"] = "eu"
	inv.Host("web01").Vars["ansible_host"] = "10.0.0.1"
	inv.Host("web01").Vars["flag"] = "yes"
	inv.Host("web01").Vars["n"] = int64(3)
	inv.Host("web01").Vars["f"] = 2.0
	inv.Host("db01")
	inv.AddHostToGroup("web01", "web")
	if err := inv.AddChild("prod", "web"); err != nil {
		t.Fatal(err)
	}
	inv.Group("prod").Vars["env"] = "prod"
	got, err := inv.RenderYAML()
	if err != nil {
		t.Fatal(err)
	}
	want := `all:
  children:
    prod:
      children:
        web: null
      vars:
        env: prod
    web:
      hosts:
        web01: null
  hosts:
    db01: null
    web01:
      ansible_host: "10.0.0.1"
      f: 2.0
      flag: "yes"
      "n": 3
  vars:
    region: eu
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	{
		j, err := New().RenderJSON()
		if err != nil {
			t.Fatal(err)
		}
		if j != `{"all":{}}` {
			t.Fatalf("empty json = %s", j)
		}
	}
}

func TestConnectionVars(t *testing.T) {
	yes := true
	port := int64(5986)
	v, err := Connection{Windows: &yes, Host: "win1", Port: &port, User: "Administrator", CertValidation: "ignore", Protocol: "https", Auth: "ntlm"}.Vars()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"ansible_connection": "psrp", "ansible_host": "win1", "ansible_port": int64(5986),
		"ansible_user": "Administrator", "ansible_psrp_cert_validation": "ignore",
		"ansible_psrp_protocol": "https", "ansible_psrp_auth": "ntlm",
	}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("got %v", v)
	}
	v, _ = Connection{Type: ConnSSH, Windows: &yes}.Vars()
	if v["ansible_shell_type"] != "powershell" {
		t.Fatalf("windows ssh: %v", v)
	}
	v, _ = Connection{}.Vars()
	if v["ansible_connection"] != "ssh" {
		t.Fatalf("default: %v", v)
	}
	v, _ = Connection{Type: ConnDocker, Container: "c1"}.Vars()
	if v["ansible_connection"] != "community.docker.docker" || v["ansible_host"] != "c1" {
		t.Fatalf("docker: %v", v)
	}
	for _, bad := range []Connection{
		{Type: ConnSSH, Transport: "ntlm"},
		{Type: ConnWinRM, Auth: "ntlm"},
		{Type: ConnLocal, Port: &port},
		{Type: "telnet"},
		{Type: ConnPSRP, CertValidation: "maybe"},
	} {
		if _, err := bad.Vars(); err == nil {
			t.Errorf("%+v: expected error", bad)
		}
	}
	if _, err := MergeHostVars(map[string]any{"ansible_host": "x"}, map[string]any{"ansible_host": "y"}); err == nil {
		t.Fatal("expected clash error")
	}
}

func TestMerge(t *testing.T) {
	a, _ := ParseINI("[web]\nh1 x=1\n")
	b, _ := ParseINI("[web]\nh1 x=2 y=3\nh2\n")
	if err := a.Merge(b); err != nil {
		t.Fatal(err)
	}
	if a.Hosts["h1"].Vars["x"] != int64(2) || a.Hosts["h1"].Vars["y"] != int64(3) {
		t.Fatalf("vars = %v", a.Hosts["h1"].Vars)
	}
	if got, _ := a.Groups["web"].SortedMembers(); !reflect.DeepEqual(got, []string{"h1", "h2"}) {
		t.Fatalf("members = %v", got)
	}
}
