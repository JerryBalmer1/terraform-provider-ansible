//go:build !windows

package local

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	osexec "os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

const supported = true

// Run starts `ansible-runner worker --private-data-dir <tmp>` with stdin and
// stdout attached, enforces the timeouts, and removes the temporary private
// data dir afterwards. On ctx cancel or timeout the worker's process group
// gets SIGTERM, then SIGKILL after a grace period. Like the container target,
// a non-zero exit comes back as (code, *exec.ExitError).
func (t *Target) Run(ctx context.Context, stdin io.Reader, stdout io.Writer, opts exec.RunOpts) (int, error) {
	dir, err := os.MkdirTemp("", "tf-ansible-worker-")
	if err != nil {
		return -1, fmt.Errorf("local target: %w", err)
	}
	defer os.RemoveAll(dir)

	args := opts.Args
	if len(args) == 0 {
		args = []string{t.runner(), "worker", "--private-data-dir", dir}
	}
	cmd := osexec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	for _, k := range slices.Sorted(maps.Keys(opts.Env)) {
		cmd.Env = append(cmd.Env, k+"="+opts.Env[k])
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	wd := exec.NewWatchdog(opts.IdleTimeout, opts.JobTimeout)
	defer wd.Stop()
	stderr := &exec.TailBuffer{}
	cmd.Stdin = stdin
	cmd.Stdout = wd.Writer(stdout)
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return -1, fmt.Errorf("local target: start %s: %w", args[0], err)
	}
	// With Setpgid the worker leads its own group, so its pid is the pgid.
	root := opts.Labels[exec.LabelRootRunID]
	register(root, cmd.Process.Pid)
	defer unregister(root, cmd.Process.Pid)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var runErr error
	select {
	case err := <-done:
		return exitResult(cmd, err, stderr)
	case <-wd.Expired():
		runErr = wd.Err()
	case <-ctx.Done():
		runErr = fmt.Errorf("local target: %w", ctx.Err())
	}
	pgid := -cmd.Process.Pid
	_ = syscall.Kill(pgid, syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(killGrace):
		_ = syscall.Kill(pgid, syscall.SIGKILL)
		<-done
	}
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	return code, runErr
}

func exitResult(cmd *osexec.Cmd, err error, stderr *exec.TailBuffer) (int, error) {
	if err == nil {
		return 0, nil
	}
	var ee *osexec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), &exec.ExitError{Code: ee.ExitCode(), Stderr: stderr.String()}
	}
	return -1, fmt.Errorf("local target: %w", err)
}

// LineagePluginInstalled reports whether the Python environment behind
// ansible-runner has the lineage plugin's entry point. It finds the
// interpreter from the ansible-runner script's shebang line. An error means
// the check itself could not run (for example ansible-runner is not on PATH).
func (t *Target) LineagePluginInstalled(ctx context.Context) (bool, error) {
	path, err := osexec.LookPath(t.runner())
	if err != nil {
		return false, err
	}
	interp, err := shebang(path)
	if err != nil {
		return false, err
	}
	script := `import sys
from importlib.metadata import entry_points
eps = entry_points(group="ansible_runner.plugins")
sys.exit(0 if any(e.name == "` + PluginEntryPoint + `" for e in eps) else 3)`
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := osexec.CommandContext(cctx, interp[0], append(interp[1:], "-c", script)...)
	err = cmd.Run()
	if err == nil {
		return true, nil
	}
	var ee *osexec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 3 {
		return false, nil
	}
	return false, fmt.Errorf("checking for the lineage plugin with %s: %w", interp[0], err)
}

func shebang(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if !strings.HasPrefix(line, "#!") {
		return nil, fmt.Errorf("%s has no shebang line; cannot find its Python", path)
	}
	fields := strings.Fields(strings.TrimPrefix(line, "#!"))
	if len(fields) == 0 {
		return nil, fmt.Errorf("%s has an empty shebang line", path)
	}
	return fields, nil
}

// terminateGroup sends SIGTERM to the process group pgid. A group that is
// already gone is not an error.
func terminateGroup(pgid int) error { return signalGroup(pgid, syscall.SIGTERM) }

// killGroup sends SIGKILL to the process group pgid.
func killGroup(pgid int) error { return signalGroup(pgid, syscall.SIGKILL) }

func signalGroup(pgid int, sig syscall.Signal) error {
	if err := syscall.Kill(-pgid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("signal %v to process group %d: %w", sig, pgid, err)
	}
	return nil
}
