package local

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

func TestSupported(t *testing.T) {
	if Supported() == (runtime.GOOS == "windows") {
		t.Fatalf("Supported() = %v on %s", Supported(), runtime.GOOS)
	}
}

func TestWindowsRefuses(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{})
	if !errors.Is(err, exec.ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
}

// The POSIX tests substitute `cat`/`sh` for ansible-runner via Args.

func TestPosixPipes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX only")
	}
	var out bytes.Buffer
	code, err := (&Target{}).Run(context.Background(), strings.NewReader("abc\n"), &out, exec.RunOpts{Args: []string{"cat"}})
	if err != nil || code != 0 || out.String() != "abc\n" {
		t.Fatalf("code=%d err=%v out=%q", code, err, out.String())
	}
}

func TestPosixExitAndEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX only")
	}
	var out bytes.Buffer
	code, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &out, exec.RunOpts{
		Args: []string{"sh", "-c", `echo "$X"; echo bad >&2; exit 4`},
		Env:  map[string]string{"X": "y"},
	})
	var ee *exec.ExitError
	if code != 4 || !errors.As(err, &ee) || !strings.Contains(ee.Stderr, "bad") || strings.TrimSpace(out.String()) != "y" {
		t.Fatalf("code=%d err=%v out=%q", code, err, out.String())
	}
}

func TestPosixIdleTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX only")
	}
	_, err := (&Target{}).Run(context.Background(), strings.NewReader(""), &bytes.Buffer{}, exec.RunOpts{
		Args:        []string{"sh", "-c", "sleep 30"},
		IdleTimeout: 300 * time.Millisecond,
	})
	if !errors.Is(err, exec.ErrTimeout) {
		t.Fatalf("got %v", err)
	}
}
