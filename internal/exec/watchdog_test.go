package exec

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestWatchdogIdleFiresWithoutWrites(t *testing.T) {
	w := NewWatchdog(50*time.Millisecond, 0)
	defer w.Stop()
	select {
	case <-w.Expired():
	case <-time.After(2 * time.Second):
		t.Fatal("idle timeout did not fire")
	}
	var te *TimeoutError
	if !errors.As(w.Err(), &te) || te.Kind != TimeoutIdle || !errors.Is(w.Err(), ErrTimeout) {
		t.Fatalf("err = %v", w.Err())
	}
}

func TestWatchdogWritesKeepItAlive(t *testing.T) {
	w := NewWatchdog(150*time.Millisecond, 0)
	defer w.Stop()
	wr := w.Writer(io.Discard)
	for range 10 {
		_, _ = wr.Write([]byte("x"))
		time.Sleep(40 * time.Millisecond)
	}
	select {
	case <-w.Expired():
		t.Fatal("fired despite activity")
	default:
	}
}

func TestWatchdogJob(t *testing.T) {
	w := NewWatchdog(0, 60*time.Millisecond)
	defer w.Stop()
	wr := w.Writer(io.Discard)
	deadline := time.After(2 * time.Second)
	for {
		_, _ = wr.Write([]byte("x"))
		select {
		case <-w.Expired():
			var te *TimeoutError
			if !errors.As(w.Err(), &te) || te.Kind != TimeoutJob {
				t.Fatalf("err = %v", w.Err())
			}
			return
		case <-deadline:
			t.Fatal("job timeout did not fire")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestWatchdogDisabled(t *testing.T) {
	w := NewWatchdog(0, 0)
	w.Stop()
	if w.Err() != nil {
		t.Fatal(w.Err())
	}
}

func TestTailBuffer(t *testing.T) {
	b := &TailBuffer{Limit: 8}
	_, _ = b.Write([]byte("0123456789"))
	_, _ = b.Write([]byte("ab"))
	if got := b.String(); got != "...456789ab" {
		t.Fatalf("got %q", got)
	}
	small := &TailBuffer{Limit: 100}
	_, _ = small.Write([]byte("hi"))
	if small.String() != "hi" {
		t.Fatal(small.String())
	}
	if !strings.Contains((&ExitError{Code: 2, Stderr: "x"}).Error(), "code 2") {
		t.Fatal("ExitError message")
	}
}
