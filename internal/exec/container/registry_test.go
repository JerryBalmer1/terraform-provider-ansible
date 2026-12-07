package container

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"golang.org/x/crypto/bcrypt"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

// registryImage is the throwaway registry, pinned by version. Distribution 2.8.3 is the last
// 2.x release; its htpasswd authentication takes bcrypt entries.
const registryImage = "registry:2.8.3"

// The registry gate needs a Docker Engine that can pull busybox and the registry image and that
// accepts a plain-HTTP registry on 127.0.0.1 (the engine treats 127.0.0.0/8 as insecure by
// default). Run it with ANSIBLE_EXEC_REGISTRY_TEST=1; ANSIBLE_EXEC_DOCKER_TEST_IMAGE picks the
// source image, as for the other gated tests. The test proves that RegistryAuth is what lets the
// engine pull from a registry that needs a password, with the provider's own Target.

func needRegistry(t *testing.T) {
	t.Helper()
	if os.Getenv("ANSIBLE_EXEC_REGISTRY_TEST") != "1" {
		t.Skip("set ANSIBLE_EXEC_REGISTRY_TEST=1 to run the authenticated registry test")
	}
}

func randHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// pullQuiet pulls ref (anonymously) and waits for it to finish.
func pullQuiet(ctx context.Context, cli *client.Client, ref string) error {
	resp, err := cli.ImagePull(ctx, ref, client.ImagePullOptions{})
	if err != nil {
		return err
	}
	defer resp.Close()
	return resp.Wait(ctx)
}

// freeLoopbackPort returns a port nothing listens on at 127.0.0.1 right now: it listens on port 0,
// reads the port and closes. Another process could take it before the registry binds; that shows
// up as a failed container start, not as a wrong answer.
func freeLoopbackPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, p, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// startRegistry starts a registry with htpasswd authentication on a free 127.0.0.1 port and
// returns its host:port. The container carries the worker label and a root run id that starts
// with exec-test-, so `Invoke-Build Sweep` finds a leftover with its existing match. It is
// removed in t.Cleanup. Neither the credentials nor the htpasswd file are printed.
func startRegistry(t *testing.T, cli *client.Client, user, pass string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	if err := pullQuiet(ctx, cli, registryImage); err != nil {
		t.Fatalf("pull %s: %v", registryImage, err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	const htpasswdPath = "/tpa-htpasswd"
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	body := []byte(user + ":" + string(hash) + "\n")
	if err := tw.WriteHeader(&tar.Header{Name: strings.TrimPrefix(htpasswdPath, "/"), Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	// The host port is chosen here, not by the engine. With an engine-chosen port (HostPort "")
	// Docker Desktop opens one number on Windows and a different one inside the engine's VM, and
	// the engine, which does the push and pull, can only dial the second: connection refused on
	// 127.0.0.1:<port from docker port>. A fixed port has the same number on both sides. See
	// docs/experiments/05-docker-desktop-published-ports.md.
	//
	// ANSIBLE_EXEC_REGISTRY_TEST_PORT pins the port instead. Podman does not treat 127.0.0.0/8 as
	// insecure the way Docker does (CI run 47877620239: "http: server gave HTTP response to HTTPS
	// client"), and its compat push has no TLS option, so the CI Podman jobs name one port in a
	// registries.conf.d drop-in and the test has to use that port.
	hostPort := os.Getenv("ANSIBLE_EXEC_REGISTRY_TEST_PORT")
	if hostPort == "" {
		hostPort = freeLoopbackPort(t)
	}
	port := network.MustParsePort("5000/tcp")
	created, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Image: registryImage,
		Config: &container.Config{
			Env: []string{
				"REGISTRY_AUTH=htpasswd",
				"REGISTRY_AUTH_HTPASSWD_REALM=tpa-registry-test",
				"REGISTRY_AUTH_HTPASSWD_PATH=" + htpasswdPath,
			},
			ExposedPorts: network.PortSet{port: {}},
			Labels: map[string]string{
				Label:               "true",
				exec.LabelRootRunID: "exec-test-registry-" + randHex(t, 6),
			},
		},
		HostConfig: &container.HostConfig{
			PortBindings: network.PortMap{port: {{HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: hostPort}}},
		},
	})
	if err != nil {
		t.Fatalf("create registry container: %v", err)
	}
	id := created.ID
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer ccancel()
		if _, err := cli.ContainerRemove(cctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); err != nil && !cerrdefs.IsNotFound(err) {
			t.Errorf("remove registry container %s: %v", id, err)
		}
	})
	if _, err := cli.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: "/", Content: &tarBuf}); err != nil {
		t.Fatalf("copy htpasswd into registry container: %v", err)
	}
	if _, err := cli.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		t.Fatalf("start registry container: %v", err)
	}
	insp, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect registry container: %v", err)
	}
	bindings := insp.Container.NetworkSettings.Ports[port]
	if len(bindings) == 0 || bindings[0].HostPort != hostPort {
		t.Fatalf("registry container did not publish port %s: %v", hostPort, insp.Container.NetworkSettings.Ports)
	}
	addr := "127.0.0.1:" + hostPort

	// Ready when /v2/ answers 401 (it is up and wants credentials).
	deadline := time.Now().Add(60 * time.Second)
	var last string
	for {
		resp, err := http.Get("http://" + addr + "/v2/")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized {
				return addr
			}
			last = resp.Status
		} else {
			last = err.Error()
		}
		if time.Now().After(deadline) {
			t.Fatalf("registry at %s not ready: %s", addr, last)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func TestDockerRegistryAuth(t *testing.T) {
	needRegistry(t)
	cli, err := NewClient("")
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	user := "u" + randHex(t, 4)
	pass := randHex(t, 16)
	wrong := randHex(t, 16)
	if v, err := cli.ServerVersion(context.Background(), client.ServerVersionOptions{}); err == nil {
		t.Logf("engine %s (API %s), registry image %s", v.Version, v.APIVersion, registryImage)
	} else {
		t.Logf("engine version unknown (%v), registry image %s", err, registryImage)
	}
	addr := startRegistry(t, cli, user, pass)
	good := &RegistryAuth{ServerAddress: addr, Username: user, Password: pass}

	// Put busybox into the registry under its address, then drop the local tag so each run below
	// has to pull.
	ref := addr + "/tpa-registry-test/busybox:1.37"
	removeTag := func() {
		cctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		if _, err := cli.ImageRemove(cctx, ref, client.ImageRemoveOptions{}); err != nil && !cerrdefs.IsNotFound(err) {
			t.Errorf("remove tag %s: %v", ref, err)
		}
	}
	t.Cleanup(removeTag)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	src := testImage()
	if err := pullQuiet(ctx, cli, src); err != nil {
		t.Fatalf("pull %s: %v", src, err)
	}
	if _, err := cli.ImageTag(ctx, client.ImageTagOptions{Source: src, Target: ref}); err != nil {
		t.Fatalf("tag %s as %s: %v", src, ref, err)
	}
	h, err := good.header()
	if err != nil {
		t.Fatal(err)
	}
	push, err := cli.ImagePush(ctx, ref, client.ImagePushOptions{RegistryAuth: h})
	if err != nil {
		t.Fatalf("push %s: %s", ref, pushFailure(err, addr, pass, h))
	}
	if err := push.Wait(ctx); err != nil {
		t.Fatalf("push %s: %s", ref, pushFailure(err, addr, pass, h))
	}
	removeTag()

	run := func(t *testing.T, tgt *Target, root string) (int, error) {
		t.Helper()
		var out bytes.Buffer
		return tgt.Run(ctx, strings.NewReader(""), &out, exec.RunOpts{
			Image:  ref,
			Args:   []string{"true"},
			Labels: runLabels(root),
		})
	}
	imagePresent := func() bool {
		_, err := cli.ImageInspect(ctx, ref)
		return err == nil
	}

	t.Run("no credentials are refused", func(t *testing.T) {
		root := testRunID(t)
		code, err := run(t, &Target{}, root)
		if err == nil {
			t.Fatalf("Run without credentials succeeded (code %d)", code)
		}
		msg := strings.ToLower(err.Error())
		refused := strings.Contains(msg, "unauthorized") || strings.Contains(msg, "no basic auth credentials") || strings.Contains(msg, "authentication required")
		if !strings.Contains(msg, "pull image") || !refused {
			t.Fatalf("error does not say the registry refused the pull (accepted: pull image + unauthorized | no basic auth credentials | authentication required); full error text: %s", err.Error())
		}
		if imagePresent() {
			t.Fatal("image is present after a refused pull")
		}
		assertNoLeftovers(t, root)
		t.Logf("refusal: %v", err)
	})

	t.Run("wrong password fails without leaking either password", func(t *testing.T) {
		root := testRunID(t)
		bad := &RegistryAuth{ServerAddress: addr, Username: user, Password: wrong}
		code, err := run(t, &Target{RegistryAuth: bad}, root)
		if err == nil {
			t.Fatalf("Run with a wrong password succeeded (code %d)", code)
		}
		for name, secret := range map[string]string{"wrong password": wrong, "right password": pass} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error text contains the %s; error with both passwords replaced: %s", name, redactAll(err.Error(), wrong, pass))
			}
		}
		for name, creds := range map[string]*RegistryAuth{"wrong": bad, "right": good} {
			if hdr, herr := creds.header(); herr == nil && strings.Contains(err.Error(), hdr) {
				t.Fatalf("error text contains the %s credentials header; error with both passwords and both headers replaced: %s", name, redactAll(err.Error(), wrong, pass, hdr))
			}
		}
		if imagePresent() {
			t.Fatal("image is present after a refused pull")
		}
		assertNoLeftovers(t, root)
		t.Logf("failure: %v", err)
	})

	t.Run("right credentials pull and run", func(t *testing.T) {
		root := testRunID(t)
		var notes []string
		code, err := run(t, &Target{RegistryAuth: good, Notify: func(m string) { notes = append(notes, m) }}, root)
		if err != nil || code != 0 {
			t.Fatalf("Run with credentials: code=%d err=%v", code, redactAll(fmt.Sprint(err), pass, h))
		}
		pulled := false
		for _, n := range notes {
			pulled = pulled || strings.HasPrefix(n, "pulled image ")
		}
		if !pulled {
			t.Fatalf("no pull happened: notes %v", notes)
		}
		assertNoLeftovers(t, root)
	})

	t.Run("image present needs no credentials", func(t *testing.T) {
		if !imagePresent() {
			t.Fatal("image is not present after the authenticated pull")
		}
		root := testRunID(t)
		var notes []string
		code, err := run(t, &Target{Notify: func(m string) { notes = append(notes, m) }}, root)
		if err != nil || code != 0 {
			t.Fatalf("second Run without credentials: code=%d err=%v", code, err)
		}
		if len(notes) != 0 {
			t.Fatalf("second Run pulled again: notes %v", notes)
		}
		assertNoLeftovers(t, root)
	})

	// The engine's own view of a registry (distribution inspect), as ansible_controller_runtime asks it.
	// Which answer is right depends on the engine: one that cannot do the check (Podman before v6.2.0)
	// is asserted to say so (unknown, with the reason), and one that can is asserted to answer. The raw
	// status and body the engine gives for the request are logged either way, so a run records the
	// cause and not only the verdict.
	kind, kindErr := identifyEngine(ctx, cli)
	if kindErr != nil {
		t.Logf("engine kind unknown: %v", kindErr)
	}
	t.Logf("engine kind (provider's own identification): %v (0 unknown, 1 Docker Desktop, 2 Podman)", kind)
	// engineCannotCheck is decided from the raw answer and the engine identification, not from the
	// provider's own matcher, so the test does not agree with the code by construction.
	engineCannotCheck := func(refStr string) bool {
		status, body, err := rawDistribution(ctx, cli, refStr)
		if err != nil {
			t.Fatalf("raw distribution request for %s: %v", refStr, err)
		}
		t.Logf("raw distribution request for %s: HTTP status %d, body %q", refStr, status, body)
		return kind == EnginePodman && status == http.StatusNotFound && strings.Contains(strings.ToLower(body), "is not supported")
	}
	assertUnknown := func(t *testing.T, st ImageStatus) {
		t.Helper()
		if st.Present || !st.RegistryChecked || !st.RegistryUnsupported || st.RegistryReachable {
			t.Fatalf("status = %+v, want an absent image with an unsupported (unknown) registry check", st)
		}
		if !strings.Contains(st.Reason, "does not support the registry check") {
			t.Fatalf("reason does not say the engine does not support the check:\n%s", st.Reason)
		}
		t.Logf("engine cannot answer, as expected; reason: %s", st.Reason)
	}

	t.Run("registry that wants a password counts as reachable", func(t *testing.T) {
		notPushed := addr + "/tpa-registry-test/not-pushed:1"
		cannot := engineCannotCheck(notPushed)
		st, err := inspectImage(ctx, cli, notPushed)
		if err != nil {
			t.Fatal(err)
		}
		if cannot {
			assertUnknown(t, st)
			return
		}
		if st.Present || !st.RegistryChecked || st.RegistryUnsupported || !st.RegistryReachable || st.Reason != "" {
			t.Fatalf("status = %+v, want an absent image on a reachable registry", st)
		}
	})

	t.Run("closed loopback port is unreachable and carries the hint", func(t *testing.T) {
		closed := "127.0.0.1:" + freeLoopbackPort(t)
		closedRef := closed + "/tpa-registry-test/x:1"
		cannot := engineCannotCheck(closedRef)

		// The check: unknown on an engine that cannot do it, false with the hint on one that can.
		st, err := inspectImage(ctx, cli, closedRef)
		if err != nil {
			t.Fatal(err)
		}
		if cannot {
			assertUnknown(t, st)
		} else {
			if st.Present || !st.RegistryChecked || st.RegistryUnsupported || st.RegistryReachable {
				t.Fatalf("status = %+v, want an unreachable registry", st)
			}
			if !strings.Contains(st.Reason, "Hint:") || !strings.Contains(st.Reason, closed) {
				t.Fatalf("reason lacks the hint or the address %s:\n%s", closed, st.Reason)
			}
			t.Logf("reason: %s", st.Reason)
		}

		// The pull: a refused pull carries the hint for this engine whatever the check could say.
		root := testRunID(t)
		_, perr := run2(t, ctx, &Target{}, closedRef, root)
		if perr == nil {
			t.Fatal("a pull from a closed port succeeded")
		}
		wantHint := map[EngineKind]string{
			EngineDockerDesktop: "Hint: the Docker Engine tried to connect to " + closed,
			EnginePodman:        "Hint: Podman tried to connect to " + closed,
			EngineUnknown:       "Hint: the engine tried to connect to " + closed,
		}[kind]
		if !strings.Contains(perr.Error(), wantHint) {
			t.Fatalf("the refused pull lacks %q:\n%v", wantHint, perr)
		}
		assertNoLeftovers(t, root)
		t.Logf("refused pull: %v", perr)
	})
}

// run2 runs a worker from ref through tgt, as the subtests' run helper does for the pushed image.
func run2(t *testing.T, ctx context.Context, tgt *Target, ref, root string) (int, error) {
	t.Helper()
	var out bytes.Buffer
	return tgt.Run(ctx, strings.NewReader(""), &out, exec.RunOpts{Image: ref, Args: []string{"true"}, Labels: runLabels(root)})
}

// rawDistribution sends the distribution inspect request over the engine's own connection and
// returns the HTTP status and body as they are, with no interpretation. The request is unversioned
// (Docker and Podman both register the unversioned path); no credentials are sent.
func rawDistribution(ctx context.Context, cli *client.Client, ref string) (int, string, error) {
	conn, err := cli.Dialer()(ctx)
	if err != nil {
		return 0, "", err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://d/distribution/"+ref+"/json", nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Connection", "close")
	if err := req.Write(conn); err != nil {
		return 0, "", err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	return resp.StatusCode, strings.TrimSpace(string(body)), err
}

// pushFailure words a failed push. A refused connection to the registry's published 127.0.0.1
// port means the engine could not dial it from its own network. The registry is published on a
// fixed port, which Docker Desktop mirrors (experiment 05), so this points at an engine whose
// network differs from the host's in some other way. The test fails rather than skips, because
// with the variable set the gate must have run.
func pushFailure(err error, addr string, secrets ...string) string {
	msg := redactAll(err.Error(), secrets...)
	if strings.Contains(msg, "connection refused") || strings.Contains(msg, "request canceled") {
		return fmt.Sprintf("the engine could not reach the registry at %s (the engine dials from its own network; see docs/experiments/05-docker-desktop-published-ports.md): %s", addr, msg)
	}
	return msg
}

// redactAll hides secrets in text a test prints on failure.
func redactAll(text string, secrets ...string) string {
	for _, s := range secrets {
		if s != "" {
			text = strings.ReplaceAll(text, s, "***")
		}
	}
	return text
}
