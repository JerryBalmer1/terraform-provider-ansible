package container

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

func TestRegistryOf(t *testing.T) {
	cases := []struct {
		ref, host, port string
		ok              bool
	}{
		{"127.0.0.1:5000/a/b:1", "127.0.0.1", "5000", true},
		{"localhost:5000/a:1", "localhost", "5000", true},
		{"localhost/a:1", "localhost", "", true},
		{"[::1]:5000/a:1", "::1", "5000", true},
		{"registry.example.com/a:1", "registry.example.com", "", true},
		{"registry.example.com:5000/a/b@sha256:abc", "registry.example.com", "5000", true},
		{"alpine:3", "", "", false},
		{"library/alpine:3", "", "", false},
		{"myorg/app", "", "", false},
		{"", "", "", false},
	}
	for _, c := range cases {
		h, p, ok := registryOf(c.ref)
		if h != c.host || p != c.port || ok != c.ok {
			t.Errorf("registryOf(%q) = %q, %q, %v; want %q, %q, %v", c.ref, h, p, ok, c.host, c.port, c.ok)
		}
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "LOCALHOST": true, "127.0.0.1": true, "127.1.2.3": true, "::1": true,
		"128.0.0.1": false, "10.0.0.5": false, "192.168.65.3": false, "registry.example.com": false,
		"localhost.example.com": false, "": false, "::2": false,
	} {
		if got := isLoopbackHost(host); got != want {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestIsConnectionError(t *testing.T) {
	for msg, want := range map[string]bool{
		`Error response from daemon: Get "http://127.0.0.1:5000/v2/": dial tcp 127.0.0.1:5000: connect: connection refused`:                                                     true,
		`Error response from daemon: Get "http://localhost:5000/v2/": net/http: request canceled while waiting for connection (Client.Timeout exceeded while awaiting headers)`: true,
		`dial tcp 10.0.0.1:5000: i/o timeout`:                                      true,
		`dial tcp 10.0.0.1:5000: connect: connection timed out`:                    true,
		`context deadline exceeded`:                                                true,
		`Error response from daemon: unauthorized: authentication required`:        false,
		`Error response from daemon: pull access denied for x`:                     false,
		`Head "http://127.0.0.1:5000/v2/x/manifests/1": no basic auth credentials`: false,
		`context canceled`: false,
	} {
		if got := isConnectionError(errors.New(msg)); got != want {
			t.Errorf("isConnectionError(%q) = %v, want %v", msg, got, want)
		}
	}
	if isConnectionError(nil) {
		t.Error("isConnectionError(nil) = true")
	}
}

const (
	refusedOn127 = `Get "http://127.0.0.1:59007/v2/": dial tcp 127.0.0.1:59007: connect: connection refused`
	refusedOnV6  = `Get "http://[::1]:5000/v2/": dial tcp [::1]:5000: connect: connection refused`
	timedOutOnLH = `Get "http://localhost:60283/v2/": net/http: request canceled while waiting for connection (Client.Timeout exceeded while awaiting headers)`
)

func runPull(t *testing.T, tgt *Target, image string, status int, message string) error {
	t.Helper()
	f := newFakeDocker(t)
	f.pullStatus = status
	f.pullMessage = message
	_, err := tgt.Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: image, EngineHost: f.host()})
	if err == nil {
		t.Fatal("Run succeeded; the pull should have failed")
	}
	return err
}

func TestPullHintForLoopbackRegistries(t *testing.T) {
	cases := []struct {
		name, image, message string
		wantDial             string
		wantPort             string
		wantOutcome          string
	}{
		{"127.0.0.1 refused", "127.0.0.1:59007/team/ee:1", refusedOn127, "127.0.0.1:59007", "59007", "was refused"},
		{"[::1] refused", "[::1]:5000/team/ee:1", refusedOnV6, "[::1]:5000", "5000", "was refused"},
		{"localhost timed out", "localhost:60283/team/ee:1", timedOutOnLH, "localhost:60283", "60283", "got no answer in time"},
		{"127.0.0.2 refused", "127.0.0.2:5001/ee:1", `dial tcp 127.0.0.2:5001: connect: connection refused`, "127.0.0.2:5001", "5001", "was refused"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := runPull(t, &Target{}, c.image, 500, "Error response from daemon: "+c.message)
			text := err.Error()
			head, hint, found := strings.Cut(text, "\n\n")
			if !found {
				t.Fatalf("no hint after a blank line in: %q", text)
			}
			if !strings.HasPrefix(head, "container target: pull image "+c.image+": ") || !strings.Contains(head, c.message) {
				t.Errorf("the original error is not first and intact: %q", head)
			}
			for _, want := range []string{
				"tried to connect to " + c.wantDial,
				c.wantOutcome,
				"from its own network",
				"VM",
				"experiment 05",
				"docs/experiments/05-docker-desktop-published-ports.md",
				"-p 127.0.0.1:" + c.wantPort + ":5000",
				"docker port $c",
				"docker run --rm --network host busybox netstat -tln",
				"the provider changes nothing",
			} {
				if !strings.Contains(hint, want) {
					t.Errorf("hint lacks %q; hint:\n%s", want, hint)
				}
			}
			// The commands are the only indented lines, so Terraform shows them as written; every
			// prose paragraph is one unindented line.
			var indented []string
			for _, line := range strings.Split(hint, "\n") {
				if strings.HasPrefix(line, " ") {
					indented = append(indented, strings.TrimSpace(line))
				}
			}
			// No host.docker.internal / insecure-registries workaround: measured in experiment 05, it
			// cannot work for an engine-chosen port (applying the engine config restarts the engine,
			// which picks a new port).
			for _, banned := range []string{"host.docker.internal", "insecure-registries", "Fix 2"} {
				if strings.Contains(hint, banned) {
					t.Errorf("hint mentions %q: %s", banned, hint)
				}
			}
			wantCmds := []string{
				"docker run -d --name registry -p 127.0.0.1:" + c.wantPort + ":5000 registry:2",
				"$c = '<registry container name>'",
				"'Windows side: ' + (docker port $c)",
				"'Engine side:'; docker run --rm --network host busybox netstat -tln",
			}
			if strings.Join(indented, "|") != strings.Join(wantCmds, "|") {
				t.Errorf("indented lines = %q, want %q", indented, wantCmds)
			}
			if errors.Unwrap(err) == nil {
				t.Error("the error no longer wraps the engine's error")
			}
		})
	}
}

func TestPullHintAbsent(t *testing.T) {
	cases := []struct {
		name, image, message string
		status               int
	}{
		{"non-loopback registry refused", "registry.example.com:5000/ee:1", refusedOn127, 500},
		{"private address refused", "10.1.2.3:5000/ee:1", "dial tcp 10.1.2.3:5000: connect: connection refused", 500},
		{"docker hub image refused", "alpine:3", refusedOn127, 500},
		{"loopback auth failure", "127.0.0.1:5000/ee:1", "unauthorized: authentication required", 401},
		{"loopback no credentials", "127.0.0.1:5000/ee:1", `Head "http://127.0.0.1:5000/v2/ee/manifests/1": no basic auth credentials`, 500},
		{"loopback image not found", "127.0.0.1:5000/ee:1", "manifest unknown", 404},
		{"loopback default denial", "127.0.0.1:5000/ee:1", "", 500},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := runPull(t, &Target{}, c.image, c.status, c.message)
			if strings.Contains(err.Error(), "\n") || strings.Contains(err.Error(), "Hint:") {
				t.Errorf("unexpected hint: %q", err.Error())
			}
			if !strings.HasPrefix(err.Error(), "container target: pull image "+c.image+": ") {
				t.Errorf("error = %q", err.Error())
			}
		})
	}
}

func TestPullHintHoldsNoPassword(t *testing.T) {
	const pw = "s3cr3t-pw"
	for _, echo := range []bool{false, true} {
		f := newFakeDocker(t)
		f.pullStatus = 500
		f.pullMessage = "Error response from daemon: " + refusedOn127
		f.pullEchoAuth = echo
		var notes []string
		tgt := &Target{
			RegistryAuth: &RegistryAuth{Username: "ci", Password: pw},
			Notify:       func(m string) { notes = append(notes, m) },
		}
		_, err := tgt.Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: "127.0.0.1:59007/team/ee:1", EngineHost: f.host()})
		if err == nil {
			t.Fatalf("echo=%v: Run succeeded", echo)
		}
		text := err.Error()
		if !strings.Contains(text, "Hint:") {
			t.Errorf("echo=%v: no hint in %q", echo, text)
		}
		if strings.Contains(text, pw) {
			t.Errorf("echo=%v: error contains the password: %q", echo, text)
		}
		if raw := f.pullAuths()[0].Raw; strings.Contains(text, raw) {
			t.Errorf("echo=%v: error contains the encoded header", echo)
		}
		if echo && !strings.Contains(text, "***") {
			t.Errorf("echo=%v: the echoed password was not replaced: %q", echo, text)
		}
		for _, n := range notes {
			if strings.Contains(n, pw) {
				t.Errorf("echo=%v: note contains the password: %q", echo, n)
			}
		}
	}
}

func TestLoopbackHintDirect(t *testing.T) {
	if got := LoopbackHint(EngineDockerDesktop, "127.0.0.1:5000/x:1", nil); got != "" {
		t.Errorf("hint for a nil cause: %q", got)
	}
	// Without a port in the reference or in the error text, the fix uses the registry default.
	h := LoopbackHint(EngineDockerDesktop, "localhost/x:1", errors.New("connection refused"))
	for _, want := range []string{"tried to connect to localhost,", "-p 127.0.0.1:5000:5000"} {
		if !strings.Contains(h, want) {
			t.Errorf("hint lacks %q:\n%s", want, h)
		}
	}
}

func TestInspectImage(t *testing.T) {
	cases := []struct {
		name      string
		image     string
		present   bool
		distCode  int
		message   string
		reachable bool
		hint      bool
		reason    string
	}{
		{name: "present locally", image: "127.0.0.1:5000/x:1", present: true},
		{name: "registry answers", image: "registry.example.com/x:1", reachable: true},
		{name: "401 is reachable", image: "registry.example.com/x:1", distCode: 401, message: "unauthorized: authentication required", reachable: true},
		{name: "403 is reachable", image: "registry.example.com/x:1", distCode: 403, message: "denied", reachable: true},
		{name: "401 worded by the engine as no basic auth credentials", image: "registry.example.com/x:1", distCode: 500, message: `Head "https://registry.example.com/v2/x/manifests/1": no basic auth credentials`, reachable: true},
		{name: "denied in words is reachable", image: "registry.example.com/x:1", distCode: 500, message: "denied: requested access to the resource is denied", reachable: true},
		{name: "404 is reachable", image: "registry.example.com/x:1", distCode: 404, message: "manifest unknown", reachable: true},
		{name: "loopback refused", image: "127.0.0.1:59007/x:1", distCode: 500, message: refusedOn127, hint: true, reason: "could not reach the registry for 127.0.0.1:59007/x:1"},
		{name: "loopback timed out", image: "localhost:60283/x:1", distCode: 500, message: timedOutOnLH, hint: true, reason: "could not reach the registry for localhost:60283/x:1"},
		{name: "remote refused has no hint", image: "registry.example.com:5000/x:1", distCode: 500, message: "dial tcp 203.0.113.9:5000: connect: connection refused", reason: "connection refused"},
		{name: "permission denied on dial is not an answer", image: "127.0.0.1:5000/x:1", distCode: 500, message: "dial tcp 127.0.0.1:5000: connect: permission denied", reason: "permission denied"},
		{name: "loopback other failure has no hint", image: "127.0.0.1:5000/x:1", distCode: 500, message: "tls: bad certificate", reason: "tls: bad certificate"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeDocker(t)
			if c.present {
				f.images[c.image] = true
			}
			f.distStatus, f.pullMessage = c.distCode, c.message
			st, err := InspectImage(context.Background(), f.host(), c.image)
			if err != nil {
				t.Fatal(err)
			}
			if st.Present != c.present {
				t.Errorf("Present = %v", st.Present)
			}
			if c.present {
				if st.RegistryChecked || st.RegistryReachable || st.Reason != "" || f.count("GET /distribution/"+c.image+"/json") != 0 {
					t.Errorf("a present image must not ask the registry: %+v", st)
				}
				return
			}
			if !st.RegistryChecked || st.RegistryReachable != c.reachable {
				t.Errorf("status = %+v, want reachable %v", st, c.reachable)
			}
			if c.reachable && st.Reason != "" {
				t.Errorf("Reason = %q for a reachable registry", st.Reason)
			}
			if !c.reachable && !strings.Contains(st.Reason, c.reason) {
				t.Errorf("Reason = %q, want it to contain %q", st.Reason, c.reason)
			}
			if got := strings.Contains(st.Reason, "Hint:"); got != c.hint {
				t.Errorf("hint present = %v, want %v; reason:\n%s", got, c.hint, st.Reason)
			}
		})
	}
}

func TestInspectImageEngineUnreachable(t *testing.T) {
	if _, err := InspectImage(context.Background(), "tcp://127.0.0.1:1", "x:1"); err == nil {
		t.Fatal("no error for an unreachable engine")
	}
}

// engineCases: what each answer to the version call earns for a refused pull of a loopback
// registry, through Run (the pull error) and through InspectImage (the data source's reason).
func TestHintByEngine(t *testing.T) {
	const ref = "127.0.0.1:59007/team/ee:1"
	const msg = "Error response from daemon: " + refusedOn127
	cases := []struct {
		name       string
		platform   string
		components []string
		status     int
		hint       bool
		want       []string
		banned     []string
	}{
		{
			name: "docker desktop", hint: true,
			want: []string{"Hint: the Docker Engine tried to connect to 127.0.0.1:59007", "On Docker Desktop that network is a VM", "experiment 05",
				"docker run -d --name registry -p 127.0.0.1:59007:5000 registry:2", "docker port $c"},
			banned: []string{"Podman", "experiment 06"},
		},
		{
			name: "podman", platform: "linux/amd64/ubuntu-24.04", components: []string{"Podman Engine", "Conmon"}, hint: true,
			want:   []string{"Hint: Podman tried to connect to 127.0.0.1:59007", "was refused", "experiment 06", "from the machine it runs on"},
			banned: []string{"Docker Desktop", "VM", "docker run", "docker port", "experiment 05", "registry:2", "port 443"},
		},
		{
			name: "other engine", platform: "Docker Engine - Community", components: []string{"Engine"}, hint: true,
			want:   []string{"Hint: the engine tried to connect to 127.0.0.1:59007", "was refused", "not necessarily this machine"},
			banned: []string{"Docker Desktop", "VM", "docker run", "Podman", "experiment"},
		},
		{name: "engine cannot be asked", status: 500},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			check := func(t *testing.T, text string) {
				t.Helper()
				if got := strings.Contains(text, "Hint:"); got != c.hint {
					t.Fatalf("hint present = %v, want %v; text:\n%s", got, c.hint, text)
				}
				for _, w := range c.want {
					if !strings.Contains(text, w) {
						t.Errorf("lacks %q; text:\n%s", w, text)
					}
				}
				for _, b := range c.banned {
					if strings.Contains(text, b) {
						t.Errorf("contains %q; text:\n%s", b, text)
					}
				}
			}
			setup := func() *fakeDocker {
				f := newFakeDocker(t)
				f.pullStatus, f.pullMessage, f.distStatus = 500, msg, 500
				f.versionPlatform, f.versionComponents, f.versionStatus = c.platform, c.components, c.status
				return f
			}

			t.Run("run", func(t *testing.T) {
				f := setup()
				_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: ref, EngineHost: f.host()})
				if err == nil {
					t.Fatal("Run succeeded")
				}
				text := err.Error()
				// The original pull error comes first and is intact, whatever the hint does.
				if !strings.HasPrefix(text, "container target: pull image "+ref+": ") || !strings.Contains(text, msg) {
					t.Errorf("pull error not first and intact: %q", text)
				}
				if errors.Unwrap(err) == nil {
					t.Error("the error no longer wraps the engine's error")
				}
				check(t, text)
				if !c.hint && strings.Contains(text, "\n") {
					t.Errorf("a pull error with no hint must be the pull error alone: %q", text)
				}
				if n := f.count("GET /version"); n != 1 {
					t.Errorf("version calls = %d, want 1", n)
				}
			})

			t.Run("inspect", func(t *testing.T) {
				f := setup()
				st, err := InspectImage(context.Background(), f.host(), ref)
				if err != nil {
					t.Fatalf("a failed engine lookup must not become an error: %v", err)
				}
				if st.RegistryReachable || !strings.Contains(st.Reason, "could not reach the registry for "+ref) || !strings.Contains(st.Reason, msg[len("Error response from daemon: "):]) {
					t.Errorf("status = %+v", st)
				}
				check(t, st.Reason)
			})
		})
	}
}

// The engine is asked only when a hint could apply.
func TestEngineNotAskedWithoutHint(t *testing.T) {
	for _, c := range []struct{ image, message string }{
		{"registry.example.com:5000/ee:1", refusedOn127},
		{"127.0.0.1:5000/ee:1", "unauthorized: authentication required"},
		{"alpine:3", refusedOn127},
	} {
		f := newFakeDocker(t)
		f.versionStatus = 500
		f.pullStatus, f.pullMessage = 500, c.message
		if _, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: c.image, EngineHost: f.host()}); err == nil {
			t.Fatalf("%s: Run succeeded", c.image)
		}
		if n := f.count("GET /version"); n != 0 {
			t.Errorf("%s: version calls = %d", c.image, n)
		}
	}
}

// A pull of "localhost/..." with no port, on Podman, carries the measured note about it; with a
// port, or on another engine, it does not.
func TestPodmanLocalhostNote(t *testing.T) {
	cause := errors.New(`Get "https://localhost/v2/": dial tcp [::1]:443: connect: connection refused`)
	with := LoopbackHint(EnginePodman, "localhost/tfansible-test-ee:dev", cause)
	if !strings.Contains(with, "registry named localhost on port 443") {
		t.Errorf("no localhost note:\n%s", with)
	}
	if strings.Contains(with, "docker run") || strings.Contains(with, "Docker Desktop") {
		t.Errorf("Podman hint carries Docker Desktop text:\n%s", with)
	}
	if got := LoopbackHint(EnginePodman, "localhost:5077/x:1", cause); strings.Contains(got, "port 443") {
		t.Errorf("note shown for a reference with a port:\n%s", got)
	}
	if got := LoopbackHint(EngineUnknown, "localhost/x:1", cause); strings.Contains(got, "port 443") {
		t.Errorf("note shown for an unknown engine:\n%s", got)
	}
}

func TestClassifyEngine(t *testing.T) {
	podman := client.ServerVersionResult{Platform: client.PlatformInfo{Name: "linux/amd64/ubuntu-24.04"}, Components: []system.ComponentVersion{{Name: "Podman Engine"}}}
	desktop := client.ServerVersionResult{Platform: client.PlatformInfo{Name: "Docker Desktop 4.78.0 (229452)"}, Components: []system.ComponentVersion{{Name: "Engine"}}}
	if got := classifyEngine(podman); got != EnginePodman {
		t.Errorf("podman = %v", got)
	}
	if got := classifyEngine(desktop); got != EngineDockerDesktop {
		t.Errorf("docker desktop = %v", got)
	}
	// A platform name that merely mentions Docker Desktop is not Docker Desktop.
	if got := classifyEngine(client.ServerVersionResult{Platform: client.PlatformInfo{Name: "my Docker Desktop fork"}}); got != EngineUnknown {
		t.Errorf("embedded name = %v", got)
	}
	if got := classifyEngine(client.ServerVersionResult{}); got != EngineUnknown {
		t.Errorf("empty = %v", got)
	}
}

// Podman's compat API answers HTTP 404 "Path <path> is not supported" to the distribution call
// (containers/podman v4.9.3 pkg/api/handlers/compat/unsupported.go). That is the engine saying it
// cannot do the check, not a registry answering 404.
const podmanUnsupported = "Path /v1.41/distribution/registry.example.com/x:1/json is not supported"

// TestInspectImageByEngineAnswer: what registry_reachable's source (ImageStatus) says for each
// answer to the distribution call, on each kind of engine.
func TestInspectImageByEngineAnswer(t *testing.T) {
	const podmanName, dockerName = "Podman Engine", "Engine"
	cases := []struct {
		name        string
		image       string
		components  []string
		versionCode int
		distCode    int
		message     string
		reachable   bool
		unsupported bool
		reason      string // substring of Reason, "" = Reason must be empty
		hint        bool
	}{
		{name: "docker: registry answers 404", image: "registry.example.com/x:1", components: []string{dockerName}, distCode: 404, message: "manifest unknown", reachable: true},
		{name: "docker: registry answers 200", image: "registry.example.com/x:1", components: []string{dockerName}, reachable: true},
		{name: "docker: auth challenge", image: "registry.example.com/x:1", components: []string{dockerName}, distCode: 401, message: "unauthorized: authentication required", reachable: true},
		{name: "docker: refused connection", image: "127.0.0.1:59007/x:1", components: []string{dockerName}, distCode: 500, message: refusedOn127, reason: "could not reach the registry for", hint: true},
		{name: "podman: unsupported 404 is unknown", image: "registry.example.com/x:1", components: []string{podmanName}, distCode: 404, message: podmanUnsupported, unsupported: true, reason: "Podman does not support the registry check"},
		{name: "podman: unsupported 404 on a loopback ref is unknown, with no connection hint", image: "127.0.0.1:59007/x:1", components: []string{podmanName}, distCode: 404, message: podmanUnsupported, unsupported: true, reason: "Podman does not support the registry check"},
		{name: "podman: a registry's own 404 is still reachable", image: "registry.example.com/x:1", components: []string{podmanName}, distCode: 404, message: "manifest unknown", reachable: true},
		{name: "podman: auth challenge is reachable", image: "registry.example.com/x:1", components: []string{podmanName}, distCode: 401, message: "unauthorized: authentication required", reachable: true},
		{name: "podman: refused connection is false, with the Podman hint", image: "127.0.0.1:59007/x:1", components: []string{podmanName}, distCode: 500, message: refusedOn127, reason: "could not reach the registry for", hint: true},
		// The text alone is not enough: an engine that identifies as not Podman keeps the 404 reading.
		{name: "other engine saying not supported keeps the 404 reading", image: "registry.example.com/x:1", components: []string{dockerName}, distCode: 404, message: podmanUnsupported, reachable: true},
		// If the engine cannot be asked, an unconfirmed answer is never true.
		{name: "not supported and the engine cannot be asked is unknown", image: "registry.example.com/x:1", versionCode: 500, distCode: 404, message: podmanUnsupported, unsupported: true, reason: "the engine does not support the registry check"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeDocker(t)
			f.versionComponents, f.versionStatus = c.components, c.versionCode
			f.distStatus, f.pullMessage = c.distCode, c.message
			st, err := InspectImage(context.Background(), f.host(), c.image)
			if err != nil {
				t.Fatal(err)
			}
			if st.Present || !st.RegistryChecked || st.RegistryUnsupported != c.unsupported || st.RegistryReachable != c.reachable {
				t.Fatalf("status = %+v, want reachable=%v unsupported=%v", st, c.reachable, c.unsupported)
			}
			if c.reason == "" && st.Reason != "" {
				t.Errorf("Reason = %q, want empty", st.Reason)
			}
			if !strings.Contains(st.Reason, c.reason) {
				t.Errorf("Reason = %q, want it to contain %q", st.Reason, c.reason)
			}
			if got := strings.Contains(st.Reason, "Hint:"); got != c.hint {
				t.Errorf("hint present = %v, want %v; reason:\n%s", got, c.hint, st.Reason)
			}
			if c.unsupported && strings.Contains(st.Reason, "Hint:") {
				t.Errorf("an unsupported check has no connection, so no loopback hint: %s", st.Reason)
			}
		})
	}
}

// The loopback hint on a refused pull does not depend on the registry check being answerable: on
// Podman, where the distribution call is unsupported, the pull error still carries the Podman hint.
func TestPodmanPullHintWithUnsupportedCheck(t *testing.T) {
	const ref = "127.0.0.1:59007/team/ee:1"
	f := newFakeDocker(t)
	f.versionComponents = []string{"Podman Engine"}
	f.distStatus = 404
	f.pullStatus, f.pullMessage = 500, "Error response from daemon: "+refusedOn127
	_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{Image: ref, EngineHost: f.host()})
	if err == nil {
		t.Fatal("Run succeeded")
	}
	text := err.Error()
	for _, want := range []string{"container target: pull image " + ref, "Hint: Podman tried to connect to 127.0.0.1:59007", "was refused", "experiment 06"} {
		if !strings.Contains(text, want) {
			t.Errorf("pull error lacks %q:\n%s", want, text)
		}
	}
	if n := f.count("GET /distribution/" + ref + "/json"); n != 0 {
		t.Errorf("the pull path asked the distribution call %d times; it must not depend on it", n)
	}
}

func TestIsUnsupportedAnswer(t *testing.T) {
	notFound := func(msg string) error {
		f := newFakeDocker(t)
		f.distStatus, f.pullMessage = 404, msg
		cli, err := NewClient(f.host())
		if err != nil {
			t.Fatal(err)
		}
		defer cli.Close()
		_, err = cli.DistributionInspect(context.Background(), "r.example/x:1", client.DistributionInspectOptions{})
		return err
	}
	for msg, want := range map[string]bool{
		podmanUnsupported:  true,
		"manifest unknown": false,
		"name unknown":     false,
		"No such image: x": false,
		"Path /v1.41/containers/json is not supported": false,
	} {
		if got := isUnsupportedAnswer(notFound(msg)); got != want {
			t.Errorf("isUnsupportedAnswer(404 %q) = %v, want %v", msg, got, want)
		}
	}
	if isUnsupportedAnswer(nil) || isUnsupportedAnswer(errors.New(podmanUnsupported)) {
		t.Error("only a 404 from the engine counts, and nil never does")
	}
}
