package container

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// The Docker Engine pulls and pushes from its own network. On Docker Desktop that is a VM, where
// 127.0.0.1 is the VM and not the machine the provider runs on. A registry published on the
// host's loopback is therefore often unreachable for the engine even though the host can reach
// it (docs/experiments/05-docker-desktop-published-ports.md). The code here only explains that
// case; it never changes anything on the machine.

// registryOf returns the registry host and port (port may be empty) of an image reference, using
// the engine's own rule: the first path component names a registry when it holds a "." or a ":"
// or is "localhost". A reference without one (such as "alpine:3") means Docker Hub, and ok is
// false.
func registryOf(ref string) (host, port string, ok bool) {
	i := strings.IndexByte(ref, '/')
	if i < 0 {
		return "", "", false
	}
	first := ref[:i]
	if first != "localhost" && !strings.ContainsAny(first, ".:") {
		return "", "", false
	}
	if h, p, err := net.SplitHostPort(first); err == nil {
		return h, p, true
	}
	return strings.Trim(first, "[]"), "", true
}

// isLoopbackHost reports whether host is localhost, an address in 127.0.0.0/8, or ::1.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// connectionFailure holds the texts the engine returns when it could not connect to the registry
// (refused) or got no answer (timed out). The engine reports them as an HTTP error with the Go
// network error inside the message, so the text is all there is to match; these are lower case.
var connectionFailure = []string{
	"connection refused",
	"i/o timeout",
	"connection timed out",
	"client.timeout exceeded",
	"request canceled while waiting for connection",
	"context deadline exceeded",
}

// isConnectionError reports whether err says the engine could not connect to a registry, or
// timed out doing so. It is false for an authentication or authorization failure.
func isConnectionError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, s := range connectionFailure {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

var dialAddr = regexp.MustCompile(`dial tcp (\[[^\]]+\]:\d+|[^\s:]+:\d+)`)

// EngineKind says which engine answered the version call. The hint depends on it because the
// Docker Desktop explanation (a VM with its own 127.0.0.1) is wrong for an engine that is not
// Docker Desktop.
type EngineKind int

const (
	// EngineUnknown is an engine that answered but is neither of the two below.
	EngineUnknown EngineKind = iota
	// EngineDockerDesktop reports a platform name that starts with "Docker Desktop".
	EngineDockerDesktop
	// EnginePodman reports a version component named "Podman Engine".
	EnginePodman
)

// classifyEngine decides the kind from the engine's own version response: Podman's compatible
// API lists a component "Podman Engine" (containers/podman v4.9.3, pkg/api/handlers/compat/version.go),
// and Docker Desktop's platform name is "Docker Desktop <version> (<build>)" (measured on 4.78.0).
func classifyEngine(v client.ServerVersionResult) EngineKind {
	for _, c := range v.Components {
		if c.Name == "Podman Engine" {
			return EnginePodman
		}
	}
	if strings.HasPrefix(v.Platform.Name, "Docker Desktop") {
		return EngineDockerDesktop
	}
	return EngineUnknown
}

// engineLookupTimeout bounds the extra version call made after a failed pull.
const engineLookupTimeout = 5 * time.Second

// identifyEngine asks the engine what it is. A failure is returned as it is; the caller treats it
// as "no hint", never as a second error.
func identifyEngine(ctx context.Context, cli *client.Client) (EngineKind, error) {
	v, err := cli.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		return EngineUnknown, err
	}
	return classifyEngine(v), nil
}

// engineHint returns the hint for a failed contact with the registry in ref, or "" when it does
// not apply or when the engine cannot be asked what it is. The engine is asked only when the
// hint would otherwise apply, and with its own short deadline so a cancelled ctx (which can be
// the cause of the pull failure) does not hide the answer.
func engineHint(ctx context.Context, cli *client.Client, ref string, cause error) string {
	if _, ok := loopbackFacts(ref, cause); !ok {
		return ""
	}
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), engineLookupTimeout)
	defer cancel()
	kind, err := identifyEngine(lctx, cli)
	if err != nil {
		return ""
	}
	return LoopbackHint(kind, ref, cause)
}

// hintFacts is what the hint says about the failed connection.
type hintFacts struct {
	host, port string
	dialled    string // the address the engine dialled, from the error text when it has one
	outcome    string
}

// loopbackFacts returns the facts when ref names a loopback registry and cause is a refused or
// timed-out connection; ok is false otherwise.
func loopbackFacts(ref string, cause error) (hintFacts, bool) {
	host, port, ok := registryOf(ref)
	if !ok || !isLoopbackHost(host) || !isConnectionError(cause) {
		return hintFacts{}, false
	}
	f := hintFacts{host: host, port: port, dialled: host, outcome: "was refused"}
	if port != "" {
		f.dialled = net.JoinHostPort(host, port)
	}
	if m := dialAddr.FindStringSubmatch(cause.Error()); m != nil {
		f.dialled = m[1]
	}
	if !strings.Contains(strings.ToLower(cause.Error()), "refused") {
		f.outcome = "got no answer in time"
	}
	return f, true
}

// LoopbackHint returns an explanation for a failed contact with the registry named in ref, or ""
// when it does not apply: the registry host is not loopback, the failure is not a refused or
// timed-out connection, or ref has no registry host. The text holds no credentials; it is built
// from ref and the dialled address only. Paragraphs are separated by blank lines and each command
// block is indented, so Terraform shows it as written.
//
// Docker Desktop gets the explanation and the fix measured in experiment 05. Podman gets only what
// experiment 06 measured. Any other engine gets the neutral first paragraph alone.
func LoopbackHint(kind EngineKind, ref string, cause error) string {
	f, ok := loopbackFacts(ref, cause)
	if !ok {
		return ""
	}
	switch kind {
	case EngineDockerDesktop:
		return dockerDesktopHint(f)
	case EnginePodman:
		return podmanHint(f)
	default:
		return fmt.Sprintf("Hint: the engine tried to connect to %s, the registry address in the image name, and the connection %s. The engine connects from its own network, which is not necessarily this machine, so 127.0.0.1 in the image name may not mean this machine to it.", f.dialled, f.outcome)
	}
}

// podmanHint says only what experiment 06 measured on Podman 4.9.3 (Linux, GitHub-hosted runner):
// the service dialled the registry from the machine it runs on, and a reference beginning
// "localhost/" without a port that was not on the engine was looked up as a registry named
// localhost on port 443.
func podmanHint(f hintFacts) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Hint: Podman tried to connect to %s, the registry address in the image name, and the connection %s. In experiment 06 (docs/experiments/06-podman-compatibility.md in the provider repository), Podman 4.9.3 on Linux made this connection from the machine it runs on.", f.dialled, f.outcome)
	if f.host == "localhost" && f.port == "" {
		b.WriteString("\n\nThe image name starts with localhost/ and has no port. In the same experiment, Podman looked up an image like that, when it was not on the engine, as a registry named localhost on port 443. If you meant an image that is on the engine, check that it exists there under exactly this name.")
	}
	return b.String()
}

func dockerDesktopHint(f hintFacts) string {
	fixedPort := "5000"
	if f.port != "" {
		fixedPort = f.port
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Hint: the Docker Engine tried to connect to %s, the registry address in the image name, and the connection %s. The engine connects from its own network, not from this machine. On Docker Desktop that network is a VM, so 127.0.0.1 there is the VM and not your computer.\n\n", f.dialled, f.outcome)
	b.WriteString("Known cause on Docker Desktop: a registry container published with a host port that the engine chose (for example -p 127.0.0.1::5000, or -P) gets one port number on Windows and a different one inside the VM, and docker port shows only the Windows one. The engine can only reach the registry on the VM-side number (experiment 05, docs/experiments/05-docker-desktop-published-ports.md in the provider repository).\n\n")
	b.WriteString("Fix: publish the registry on a fixed host port, so both sides use the same number, and use that address in the image name. Run it yourself (stop the old registry container first if it holds the name); the provider changes nothing on this machine:\n\n")
	fmt.Fprintf(&b, "  docker run -d --name registry -p 127.0.0.1:%s:5000 registry:2\n\n", fixedPort)
	b.WriteString("To see both port numbers, run this in PowerShell. The first line is the port on Windows; the listing is what the engine itself listens on, and a registry port that is in the listing but not in the first line is the engine-side one:\n\n")
	b.WriteString("  $c = '<registry container name>'\n")
	b.WriteString("  'Windows side: ' + (docker port $c)\n")
	b.WriteString("  'Engine side:'; docker run --rm --network host busybox netstat -tln")
	return b.String()
}

// registryAnswerText holds the texts of a registry's refusal as the engine words it. A registry that
// wants credentials is answered "no basic auth credentials" by a real engine (measured against
// registry:2.8.3 on Docker Desktop 29.5.3), which is not an HTTP 401 from the engine, so the status
// alone would call that registry unreachable.
var registryAnswerText = []string{"no basic auth credentials", "unauthorized", "authentication required", "denied:", "access denied", "manifest unknown"}

// registryAnswered reports whether err is the registry's own answer (401, 403, 404 or the same in
// words) and so proves the engine reached it.
func registryAnswered(err error) bool {
	if isConnectionError(err) {
		return false
	}
	if cerrdefs.IsUnauthorized(err) || cerrdefs.IsPermissionDenied(err) || cerrdefs.IsNotFound(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, s := range registryAnswerText {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// unsupportedAnswer matches the engine saying that it does not implement the distribution call, as
// opposed to a registry answering 404 for an image. Podman's compat API registers
// /distribution/{name}/json as compat.UnsupportedHandler, which answers HTTP 404 with the message
// "Path <request path> is not supported" in every release from v4.0.0 to v6.1.4 (containers/podman
// pkg/api/server/register_distribution.go and pkg/api/handlers/compat/unsupported.go; see
// docs/experiments/06-podman-compatibility.md, addendum 3). A registry's own 404 carries the
// registry's wording ("manifest unknown", "name unknown"), never this one.
var unsupportedAnswer = regexp.MustCompile(`(?i)\bpath \S*/distribution/\S+ is not supported`)

// isUnsupportedAnswer reports whether err is a 404 whose message is the engine's "not supported"
// answer for the distribution call. The text alone is not enough to act on; inspectImage also
// confirms the engine (see below).
func isUnsupportedAnswer(err error) bool {
	return err != nil && cerrdefs.IsNotFound(err) && unsupportedAnswer.MatchString(err.Error())
}

// ImageStatus is the engine's own view of an image reference.
type ImageStatus struct {
	// Present is whether the engine has the image locally.
	Present bool
	// RegistryChecked is true when the image is not present and the engine was asked to reach its
	// registry.
	RegistryChecked bool
	// RegistryUnsupported is true when RegistryChecked is true and the engine answered that it does
	// not support the check (Podman before v6.2.0). RegistryReachable is then false but means
	// nothing: whether the registry is reachable is unknown, and Reason says the engine cannot check.
	RegistryUnsupported bool
	// RegistryReachable is whether the registry answered the engine. Any answer counts,
	// including 401, 403 and 404; only a failure to connect or any other error does not. Read it
	// only when RegistryChecked is true and RegistryUnsupported is false.
	RegistryReachable bool
	// Reason says why the registry is not reachable, or why the engine cannot say (empty otherwise).
	// For a loopback registry that the engine could not connect to it ends with the hint for the
	// engine that answered (engineHint).
	Reason string
}

// InspectImage asks the engine at host (empty = environment default) whether it has ref and, when
// it does not, whether it can reach ref's registry, using the engine's distribution inspect call.
// Nothing is pulled and no credentials are sent. An error is returned only when the engine itself
// cannot be asked.
func InspectImage(ctx context.Context, host, ref string) (ImageStatus, error) {
	cli, err := NewClient(host)
	if err != nil {
		return ImageStatus{}, fmt.Errorf("docker client: %w", err)
	}
	defer cli.Close()
	return inspectImage(ctx, cli, ref)
}

func inspectImage(ctx context.Context, cli *client.Client, ref string) (ImageStatus, error) {
	_, err := cli.ImageInspect(ctx, ref)
	switch {
	case err == nil:
		return ImageStatus{Present: true}, nil
	case !cerrdefs.IsNotFound(err):
		return ImageStatus{}, fmt.Errorf("inspect image %s: %w", ref, err)
	}
	st := ImageStatus{RegistryChecked: true}
	_, err = cli.DistributionInspect(ctx, ref, client.DistributionInspectOptions{})
	switch {
	case err == nil:
		st.RegistryReachable = true
	case isUnsupportedAnswer(err):
		// The message matches the engine's own "not supported" answer. Confirm with the engine
		// identification before calling it that: only an engine that identifies as something other
		// than Podman keeps the old reading (a registry answered 404). If the engine cannot be asked,
		// the answer is not known to be a registry's, so it stays unknown and never true.
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), engineLookupTimeout)
		kind, kerr := identifyEngine(lctx, cli)
		cancel()
		if kerr == nil && kind != EnginePodman {
			st.RegistryReachable = true
			break
		}
		who := "the engine"
		if kerr == nil {
			who = "Podman"
		}
		st.RegistryUnsupported = true
		st.Reason = fmt.Sprintf("%s does not support the registry check for %s, so whether the registry is reachable is unknown (this says nothing about the registry). The engine answered: %v", who, ref, err)
	case registryAnswered(err):
		st.RegistryReachable = true
	default:
		st.Reason = fmt.Sprintf("the Docker Engine could not reach the registry for %s: %v", ref, err)
		if hint := engineHint(ctx, cli, ref, err); hint != "" {
			st.Reason += "\n\n" + hint
		}
	}
	return st, nil
}
