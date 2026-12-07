// Package container runs `ansible-runner worker` in a one-shot container
// through the Docker Engine API. It only runs containers: it pulls an image
// that is missing, and never builds one.
package container

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/client"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

// Label is set on every worker container so leftovers can be found.
const Label = "io.github.jerrybalmer1.terraform-provider-ansible.worker"

// Grace periods for cleanup and for draining output after the worker exits.
const (
	cleanupTimeout = 30 * time.Second
	drainTimeout   = 15 * time.Second
	stderrLimit    = 4096
)

// Target is the container execution target.
type Target struct {
	// Network is the Docker network the worker joins (empty = engine default).
	// Join the network the managed hosts are on when they are containers.
	Network string
	// Notify receives short human-readable notes (for example "pulling
	// image ..."). It may be nil.
	Notify func(msg string)
	// EngineHost is the Docker Engine endpoint Cancel talks to (empty =
	// DOCKER_HOST / platform default). Run uses RunOpts.EngineHost instead.
	EngineHost string
	// RegistryAuth, when non-nil, is sent as the registry credentials of the
	// image pull. It never goes to the worker container, the notes or errors.
	// Nil leaves the pull anonymous. Reading ~/.docker/config.json or a
	// credential helper is not supported.
	RegistryAuth *RegistryAuth
}

// RegistryAuth is the username and password for a registry that needs them.
type RegistryAuth struct {
	// ServerAddress is the registry host (optional; the engine derives it
	// from the image reference when empty).
	ServerAddress string
	Username      string
	Password      string
}

// header encodes the credentials as the engine's X-Registry-Auth value
// (base64url of the JSON AuthConfig).
func (a *RegistryAuth) header() (string, error) {
	b, err := json.Marshal(registry.AuthConfig{
		Username: a.Username, Password: a.Password, ServerAddress: a.ServerAddress,
	})
	if err != nil {
		return "", err
	}
	return base64.URLEncoding.EncodeToString(b), nil
}

// redact removes the password from text that came from outside, such as an
// error the engine built from the registry's reply.
func (a *RegistryAuth) redact(text string) string {
	if a == nil || a.Password == "" {
		return text
	}
	return strings.ReplaceAll(text, a.Password, "***")
}

var _ exec.Target = (*Target)(nil)

// NewClient returns a Docker Engine API client. host overrides DOCKER_HOST;
// otherwise the client reads DOCKER_HOST, DOCKER_TLS_VERIFY, DOCKER_CERT_PATH
// and DOCKER_API_VERSION, and falls back to the platform default
// (unix:///var/run/docker.sock, or npipe:////./pipe/docker_engine on
// Windows). The API version is negotiated on the first request.
func NewClient(host string) (*client.Client, error) {
	opts := []client.Opt{client.FromEnv}
	if host != "" {
		opts = append(opts, client.WithHost(host))
	}
	return client.New(opts...)
}

// Run creates the worker container, attaches stdin/stdout/stderr, starts it,
// pipes stdin in and the worker's stdout out, waits, and always removes the
// container (also when ctx is cancelled or a timeout fires). The exit code is
// the worker's: `ansible-runner worker` exits with the playbook's rc, so a
// non-zero code comes back as (code, *exec.ExitError) carrying a bounded
// stderr tail; callers should judge the run by the decoded stream first.
func (t *Target) Run(ctx context.Context, stdin io.Reader, stdout io.Writer, opts exec.RunOpts) (int, error) {
	if opts.Image == "" {
		return -1, errors.New("container target: no image")
	}
	cli, err := NewClient(opts.EngineHost)
	if err != nil {
		return -1, fmt.Errorf("container target: docker client: %w", err)
	}
	defer cli.Close()

	if err := t.ensureImage(ctx, cli, opts.Image); err != nil {
		return -1, err
	}

	args := opts.Args
	if len(args) == 0 {
		args = exec.DefaultWorkerArgs
	}
	env := make([]string, 0, len(opts.Env))
	for _, k := range slices.Sorted(maps.Keys(opts.Env)) {
		env = append(env, k+"="+opts.Env[k])
	}
	labels := make(map[string]string, len(opts.Labels)+1)
	maps.Copy(labels, opts.Labels)
	labels[Label] = "true"
	hostCfg := &container.HostConfig{}
	if t.Network != "" {
		hostCfg.NetworkMode = container.NetworkMode(t.Network)
	}
	created, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Image: opts.Image,
		Config: &container.Config{
			Cmd:          args,
			Env:          env,
			AttachStdin:  true,
			AttachStdout: true,
			AttachStderr: true,
			OpenStdin:    true,
			StdinOnce:    true,
			Tty:          false,
			Labels:       labels,
		},
		HostConfig: hostCfg,
	})
	if err != nil {
		return -1, fmt.Errorf("container target: create container from %s: %w", opts.Image, err)
	}
	id := created.ID
	defer removeContainer(cli, id)

	return runAttached(ctx, cli, id, stdin, stdout, opts)
}

func (t *Target) note(msg string) {
	if t.Notify != nil {
		t.Notify(msg)
	}
}

func (t *Target) ensureImage(ctx context.Context, cli *client.Client, ref string) error {
	_, err := cli.ImageInspect(ctx, ref)
	if err == nil {
		return nil
	}
	if !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("container target: inspect image %s: %w", ref, err)
	}
	t.note(fmt.Sprintf("pulling image %s (not present on the engine)", ref))
	var pullOpts client.ImagePullOptions
	if t.RegistryAuth != nil {
		h, err := t.RegistryAuth.header()
		if err != nil {
			return fmt.Errorf("container target: encode registry auth: %w", err)
		}
		pullOpts.RegistryAuth = h
	}
	resp, err := cli.ImagePull(ctx, ref, pullOpts)
	if err != nil {
		return t.pullError(ctx, cli, ref, err)
	}
	defer resp.Close()
	if err := resp.Wait(ctx); err != nil {
		return t.pullError(ctx, cli, ref, err)
	}
	t.note(fmt.Sprintf("pulled image %s", ref))
	return nil
}

// leaks reports whether text holds the password or the encoded header.
func (a *RegistryAuth) leaks(text string) bool {
	if strings.Contains(text, a.Password) {
		return true
	}
	h, err := a.header()
	return err == nil && strings.Contains(text, h)
}

// pullError builds the pull failure without the registry password, which an
// engine or registry message could echo back. Only the text is rewritten when
// there is a secret to hide, so errors.Is/As keep working through %w otherwise.
//
// When the registry is on the loopback and the engine could not connect to it, the message
// carries the hint for the engine that answered the version call after a blank line (engineHint);
// when the engine cannot be asked, there is no hint and the error is the pull error alone. The hint
// goes through the same redaction.
func (t *Target) pullError(ctx context.Context, cli *client.Client, ref string, err error) error {
	hint := t.RegistryAuth.redact(engineHint(ctx, cli, ref, err))
	if t.RegistryAuth == nil || t.RegistryAuth.Password == "" || !t.RegistryAuth.leaks(err.Error()) {
		if hint == "" {
			return fmt.Errorf("container target: pull image %s: %w", ref, err)
		}
		return fmt.Errorf("container target: pull image %s: %w\n\n%s", ref, err, hint)
	}
	msg := fmt.Sprintf("container target: pull image %s: %v", ref, err)
	if hint != "" {
		msg += "\n\n" + hint
	}
	if h, herr := t.RegistryAuth.header(); herr == nil {
		msg = strings.ReplaceAll(msg, h, "***")
	}
	return errors.New(t.RegistryAuth.redact(msg))
}

func runAttached(ctx context.Context, cli *client.Client, id string, stdin io.Reader, stdout io.Writer, opts exec.RunOpts) (int, error) {
	att, err := cli.ContainerAttach(ctx, id, client.ContainerAttachOptions{
		Stream: true, Stdin: true, Stdout: true, Stderr: true,
	})
	if err != nil {
		return -1, fmt.Errorf("container target: attach: %w", err)
	}
	defer att.Close()

	// Register the wait before starting so a fast exit is not missed.
	waitCtx, cancelWait := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelWait()
	wait := cli.ContainerWait(waitCtx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})

	if _, err := cli.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return -1, fmt.Errorf("container target: start: %w", err)
	}

	wd := exec.NewWatchdog(opts.IdleTimeout, opts.JobTimeout)
	defer wd.Stop()
	stderr := &exec.TailBuffer{Limit: stderrLimit}

	// stdin -> container. Close the write half when the input ends so the
	// worker sees EOF (it also stops on the {"eof": true} line by itself).
	stdinErr := make(chan error, 1)
	go func() {
		_, err := io.Copy(att.Conn, stdin)
		_ = att.CloseWrite()
		stdinErr <- err
	}()

	// container -> stdout/stderr (multiplexed, no TTY).
	outDone := make(chan error, 1)
	go func() {
		_, err := stdcopy.StdCopy(wd.Writer(stdout), stderr, att.Reader)
		outDone <- err
	}()

	var (
		exitCode = -1
		runErr   error
		exited   bool
		outEnded bool
		outErr   error
	)
	kill := sync.OnceFunc(func() {
		kctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		_, _ = cli.ContainerKill(kctx, id, client.ContainerKillOptions{})
	})

loop:
	for {
		select {
		case res := <-wait.Result:
			exited = true
			exitCode = int(res.StatusCode)
			if res.Error != nil && res.Error.Message != "" {
				runErr = fmt.Errorf("container target: wait: %s", res.Error.Message)
			}
			break loop
		case err := <-wait.Error:
			exited = true
			runErr = fmt.Errorf("container target: wait: %w", err)
			break loop
		case err := <-outDone:
			// Output ended first; the exit status follows shortly.
			outEnded, outErr = true, err
			outDone = nil
		case <-wd.Expired():
			kill()
			runErr = wd.Err()
			break loop
		case <-ctx.Done():
			kill()
			runErr = fmt.Errorf("container target: %w", ctx.Err())
			break loop
		}
	}

	if !exited {
		// Killed: collect the exit status without blocking forever.
		select {
		case res := <-wait.Result:
			exitCode = int(res.StatusCode)
		case <-wait.Error: //nolint:errcheck // removal follows; keep exitCode as is
		case <-time.After(cleanupTimeout):
		}
	}

	// Drain what the worker wrote before it exited.
	if !outEnded {
		select {
		case outErr = <-outDone:
		case <-time.After(drainTimeout):
			att.Close()
			outErr = errors.New("output did not end after the worker exited")
		}
	}
	select {
	case err := <-stdinErr:
		// A worker that stops reading early (it saw eof, or failed) breaks the
		// pipe; that is only worth reporting if nothing else went wrong.
		if err != nil && runErr == nil && exitCode != 0 {
			runErr = fmt.Errorf("container target: write stdin: %w", err)
		}
	default:
	}

	if runErr != nil {
		return exitCode, runErr
	}
	if outErr != nil && !errors.Is(outErr, io.EOF) {
		return exitCode, fmt.Errorf("container target: read output: %w", outErr)
	}
	if exitCode != 0 {
		return exitCode, &exec.ExitError{Code: exitCode, Stderr: stderr.String()}
	}
	return exitCode, nil
}

func removeContainer(cli *client.Client, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	_, _ = cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
}

// EngineInfo describes the Docker Engine a client talks to.
type EngineInfo struct {
	Version    string
	APIVersion string
	OS         string // engine OS type: "linux" or "windows"
	Arch       string
}

// Probe pings the engine at host (empty = environment default) and returns
// its version. It is cheap and runs nothing.
func Probe(ctx context.Context, host string) (EngineInfo, error) {
	cli, err := NewClient(host)
	if err != nil {
		return EngineInfo{}, err
	}
	defer cli.Close()
	v, err := cli.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		return EngineInfo{}, err
	}
	return EngineInfo{Version: v.Version, APIVersion: v.APIVersion, OS: v.Os, Arch: v.Arch}, nil
}

// stopTimeout is how long Cancel lets a worker stop (SIGTERM) before the
// engine kills it.
const stopTimeout = 10

// engine is the part of the Docker client Cancel uses.
type engine interface {
	ContainerList(ctx context.Context, options client.ContainerListOptions) (client.ContainerListResult, error)
	ContainerStop(ctx context.Context, containerID string, options client.ContainerStopOptions) (client.ContainerStopResult, error)
	ContainerRemove(ctx context.Context, containerID string, options client.ContainerRemoveOptions) (client.ContainerRemoveResult, error)
}

// Cancel stops and force-removes every worker container (running or not)
// on t.EngineHost labelled exec.LabelRootRunID=rootRunID. Run sets that
// label from RunOpts.Labels. A container that is already gone, or whose
// removal is already in progress, counts as cancelled, so Cancel is idempotent and returns nil when nothing matches,
// including for an empty rootRunID.
func (t *Target) Cancel(ctx context.Context, rootRunID string) error {
	if rootRunID == "" {
		return nil
	}
	cli, err := NewClient(t.EngineHost)
	if err != nil {
		return fmt.Errorf("container target: docker client: %w", err)
	}
	defer cli.Close()
	return cancelByLabel(ctx, cli, rootRunID)
}

func cancelByLabel(ctx context.Context, eng engine, rootRunID string) error {
	res, err := eng.ContainerList(ctx, client.ContainerListOptions{
		All: true,
		Filters: make(client.Filters).Add("label",
			Label,
			exec.LabelRootRunID+"="+rootRunID,
		),
	})
	if err != nil {
		return fmt.Errorf("container target: cancel %s: list containers: %w", rootRunID, err)
	}
	var errs []error
	for _, c := range res.Items {
		timeout := stopTimeout
		if _, err := eng.ContainerStop(ctx, c.ID, client.ContainerStopOptions{Timeout: &timeout}); err != nil && !cerrdefs.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("stop %s: %w", c.ID, err))
		}
		// Conflict: removal already in progress, usually Run's own deferred
		// cleanup racing this one. The container is going away either way.
		if _, err := eng.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); err != nil && !cerrdefs.IsNotFound(err) && !cerrdefs.IsConflict(err) {
			errs = append(errs, fmt.Errorf("remove %s: %w", c.ID, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("container target: cancel %s: %w", rootRunID, errors.Join(errs...))
	}
	return nil
}
