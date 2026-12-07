package container

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"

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

// LoopbackHint returns an explanation and the fixes for a failed contact with the registry named
// in ref, or "" when it does not apply: the registry host is not loopback, the failure is not a
// refused or timed-out connection, or ref has no registry host. The text holds no credentials; it
// is built from ref and the dialled address only. Paragraphs are separated by blank lines and
// each command block is indented, so Terraform shows it as written.
func LoopbackHint(ref string, cause error) string {
	host, port, ok := registryOf(ref)
	if !ok || !isLoopbackHost(host) || !isConnectionError(cause) {
		return ""
	}
	dialled := host
	if port != "" {
		dialled = net.JoinHostPort(host, port)
	}
	if m := dialAddr.FindStringSubmatch(cause.Error()); m != nil {
		dialled = m[1]
	}
	outcome := "was refused"
	if !strings.Contains(strings.ToLower(cause.Error()), "refused") {
		outcome = "got no answer in time"
	}
	fixedPort, dockerHostPort := "5000", "<port>"
	if port != "" {
		fixedPort, dockerHostPort = port, port
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Hint: the Docker Engine tried to connect to %s, the registry address in the image name, and the connection %s. The engine connects from its own network, not from this machine. On Docker Desktop that network is a VM, so 127.0.0.1 there is the VM and not your computer.\n\n", dialled, outcome)
	b.WriteString("Known cause on Docker Desktop: a registry container published with a host port that the engine chose (for example -p 127.0.0.1::5000, or -P) gets one port number on Windows and a different one inside the VM, and docker port shows only the Windows one. The engine can only reach the registry on the VM-side number (experiment 05, docs/experiments/05-docker-desktop-published-ports.md in the provider repository).\n\n")
	b.WriteString("Fix 1: publish the registry on a fixed host port, so both sides use the same number, and use that address in the image name. Run it yourself (stop the old registry container first if it holds the name); the provider changes nothing on this machine:\n\n")
	fmt.Fprintf(&b, "  docker run -d --name registry -p 127.0.0.1:%s:5000 registry:2\n\n", fixedPort)
	b.WriteString("Fix 2: use host.docker.internal:<port from docker port> as the registry address in the image name, and add that address to the engine's insecure registries (Docker Desktop, Settings, Docker Engine):\n\n")
	fmt.Fprintf(&b, "  { \"insecure-registries\": [\"host.docker.internal:%s\"] }\n\n", dockerHostPort)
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

// ImageStatus is the engine's own view of an image reference.
type ImageStatus struct {
	// Present is whether the engine has the image locally.
	Present bool
	// RegistryChecked is true when the image is not present and the engine was asked to reach its
	// registry.
	RegistryChecked bool
	// RegistryReachable is whether the registry answered the engine. Any answer counts,
	// including 401, 403 and 404; only a failure to connect or any other error does not.
	RegistryReachable bool
	// Reason says why the registry is not reachable (empty otherwise). For a loopback registry
	// that the engine could not connect to it ends with LoopbackHint.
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
	case err == nil, registryAnswered(err):
		st.RegistryReachable = true
	default:
		st.Reason = fmt.Sprintf("the Docker Engine could not reach the registry for %s: %v", ref, err)
		if hint := LoopbackHint(ref, err); hint != "" {
			st.Reason += "\n\n" + hint
		}
	}
	return st, nil
}
