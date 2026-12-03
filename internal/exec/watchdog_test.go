package exec

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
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

// fakeClock drives a Watchdog without sleeping. Tests move time with advance, which delivers
// one tick carrying the new time and waits until the watchdog loop has handled it.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	tickers []time.Duration
	stopped int
	ticks   chan time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Unix(1_000_000, 0), ticks: make(chan time.Time)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) NewTicker(d time.Duration) (<-chan time.Time, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tickers = append(c.tickers, d)
	return c.ticks, func() {
		c.mu.Lock()
		c.stopped++
		c.mu.Unlock()
	}
}

// setNow moves the clock to base+d and returns the new time.
func (c *fakeClock) setNow(base time.Time, d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = base.Add(d)
	return c.now
}

// advance moves the clock to base+d, delivers a tick, and reports whether the watchdog fired.
// The tick channel is unbuffered, so the second send only completes once the loop has finished
// handling the first; if the first tick fired, the loop has returned and Expired is closed.
func advance(t *testing.T, c *fakeClock, w *Watchdog, base time.Time, d time.Duration) bool {
	t.Helper()
	now := c.setNow(base, d)
	for range 2 {
		select {
		case c.ticks <- now:
		case <-w.Expired():
			return true
		case <-time.After(2 * time.Second):
			t.Fatal("watchdog loop did not take the tick")
		}
	}
	select {
	case <-w.Expired():
		return true
	default:
		return false
	}
}

func timeoutOf(t *testing.T, w *Watchdog) (string, time.Duration) {
	t.Helper()
	var te *TimeoutError
	if !errors.As(w.Err(), &te) || !errors.Is(w.Err(), ErrTimeout) {
		t.Fatalf("err = %v, want a TimeoutError", w.Err())
	}
	return te.Kind, te.After
}

func TestTickInterval(t *testing.T) {
	ms := time.Millisecond
	cases := []struct {
		name      string
		idle, job time.Duration
		want      time.Duration
	}{
		{"neither", 0, 0, time.Second},
		{"idle 8s is capped at 1s", 8 * time.Second, 0, time.Second},
		{"idle 4s is exactly 1s", 4 * time.Second, 0, time.Second},
		{"idle 2s", 2 * time.Second, 0, 500 * ms},
		{"idle 3s", 3 * time.Second, 0, 750 * ms},
		{"idle 44ms", 44 * ms, 0, 11 * ms},
		{"idle 40ms is exactly the floor", 40 * ms, 0, 10 * ms},
		{"idle 20ms is floored", 20 * ms, 0, 10 * ms},
		{"idle 1ms is floored", ms, 0, 10 * ms},
		{"job 8s is capped at 1s", 0, 8 * time.Second, time.Second},
		{"job 2s", 0, 2 * time.Second, 500 * ms},
		{"job 3s", 0, 3 * time.Second, 750 * ms},
		{"job 44ms", 0, 44 * ms, 11 * ms},
		{"job 40ms is exactly the floor", 0, 40 * ms, 10 * ms},
		{"job 20ms is floored", 0, 20 * ms, 10 * ms},
		{"both, idle shorter", time.Second, 2 * time.Second, 250 * ms},
		{"both, job shorter", 2 * time.Second, time.Second, 250 * ms},
		{"both, idle floored", 4 * ms, 2 * time.Second, 10 * ms},
		{"both, job floored", 2 * time.Second, 4 * ms, 10 * ms},
		{"both long", 10 * time.Second, 20 * time.Second, time.Second},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := tickInterval(c.idle, c.job); got != c.want {
				t.Fatalf("tickInterval(%v, %v) = %v, want %v", c.idle, c.job, got, c.want)
			}
		})
	}
}

func TestWatchdogStartsTickerOnlyWhenEnabled(t *testing.T) {
	ms := time.Millisecond
	cases := []struct {
		name      string
		idle, job time.Duration
		want      []time.Duration
	}{
		{"neither", 0, 0, nil},
		{"idle only", 400 * ms, 0, []time.Duration{100 * ms}},
		{"job only", 0, 400 * ms, []time.Duration{100 * ms}},
		{"both", 400 * ms, 800 * ms, []time.Duration{100 * ms}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clk := newFakeClock()
			w := newWatchdog(c.idle, c.job, clk)
			w.Stop()
			clk.mu.Lock()
			defer clk.mu.Unlock()
			if !slices.Equal(clk.tickers, c.want) {
				t.Fatalf("tickers = %v, want %v", clk.tickers, c.want)
			}
		})
	}
}

func TestWatchdogStopReleasesTicker(t *testing.T) {
	clk := newFakeClock()
	w := newWatchdog(time.Second, 0, clk)
	w.Stop()
	w.Stop() // idempotent
	deadline := time.Now().Add(2 * time.Second)
	for {
		clk.mu.Lock()
		n := clk.stopped
		clk.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ticker stopped %d times, want 1", n)
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-w.Expired():
		t.Fatal("a stopped watchdog fired")
	default:
	}
}

func TestWatchdogIdleBoundary(t *testing.T) {
	const idle = 10 * time.Second
	for _, c := range []struct {
		name string
		at   time.Duration
		want bool
	}{
		{"just under", idle - time.Nanosecond, false},
		{"exactly at", idle, true},
		{"just over", idle + time.Nanosecond, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			clk := newFakeClock()
			base := clk.Now()
			w := newWatchdog(idle, 0, clk)
			defer w.Stop()
			if got := advance(t, clk, w, base, c.at); got != c.want {
				t.Fatalf("fired at %v = %v, want %v", c.at, got, c.want)
			}
			if c.want {
				if k, after := timeoutOf(t, w); k != TimeoutIdle || after != idle {
					t.Fatalf("got kind %v after %v, want idle after %v", k, after, idle)
				}
			} else if w.Err() != nil {
				t.Fatalf("Err = %v before the timeout", w.Err())
			}
		})
	}
}

func TestWatchdogJobBoundary(t *testing.T) {
	const job = 10 * time.Second
	for _, c := range []struct {
		name string
		at   time.Duration
		want bool
	}{
		{"just under", job - time.Nanosecond, false},
		{"exactly at", job, true},
		{"just over", job + time.Nanosecond, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			clk := newFakeClock()
			base := clk.Now()
			w := newWatchdog(0, job, clk)
			defer w.Stop()
			if got := advance(t, clk, w, base, c.at); got != c.want {
				t.Fatalf("fired at %v = %v, want %v", c.at, got, c.want)
			}
			if c.want {
				if k, after := timeoutOf(t, w); k != TimeoutJob || after != job {
					t.Fatalf("got kind %v after %v, want job after %v", k, after, job)
				}
			} else if w.Err() != nil {
				t.Fatalf("Err = %v before the timeout", w.Err())
			}
		})
	}
}

func TestWatchdogNeitherNeverFires(t *testing.T) {
	clk := newFakeClock()
	base := clk.Now()
	w := newWatchdog(0, 0, clk)
	defer w.Stop()
	// No loop is running, so a tick has no receiver; time passing must not matter.
	now := clk.setNow(base, 1000*time.Hour)
	select {
	case <-w.Expired():
		t.Fatal("watchdog with no timeouts fired")
	case clk.ticks <- now:
		t.Fatal("a loop is running with no timeouts")
	case <-time.After(20 * time.Millisecond):
	}
	if w.Err() != nil {
		t.Fatalf("Err = %v", w.Err())
	}
}

func TestWatchdogIdleOnlyIgnoresJobAge(t *testing.T) {
	// Idle only: activity keeps it alive however old the run is.
	const idle = 10 * time.Second
	clk := newFakeClock()
	base := clk.Now()
	w := newWatchdog(idle, 0, clk)
	defer w.Stop()
	for i := 1; i <= 20; i++ {
		at := time.Duration(i) * (idle - time.Second)
		clk.setNow(base, at)
		w.Touch()
		if advance(t, clk, w, base, at) {
			t.Fatalf("idle-only watchdog fired at iteration %d despite activity", i)
		}
	}
}

func TestWatchdogJobOnlyIgnoresIdleTime(t *testing.T) {
	// Job only: no activity at all must not fire before the job limit.
	const job = 100 * time.Second
	clk := newFakeClock()
	base := clk.Now()
	w := newWatchdog(0, job, clk)
	defer w.Stop()
	if advance(t, clk, w, base, job-time.Second) {
		t.Fatal("job-only watchdog fired from inactivity")
	}
	if !advance(t, clk, w, base, job) {
		t.Fatal("job-only watchdog did not fire at the job limit")
	}
	if k, _ := timeoutOf(t, w); k != TimeoutJob {
		t.Fatalf("kind = %v, want job", k)
	}
}

func TestWatchdogTouchResetsIdle(t *testing.T) {
	const idle = 10 * time.Second
	clk := newFakeClock()
	base := clk.Now()
	w := newWatchdog(idle, 0, clk)
	defer w.Stop()
	clk.setNow(base, 6*time.Second)
	w.Touch()
	// 11s after start but only 5s after the touch.
	if advance(t, clk, w, base, 11*time.Second) {
		t.Fatal("fired 5s after activity with a 10s idle timeout")
	}
	// Exactly idle after the touch.
	if !advance(t, clk, w, base, 16*time.Second) {
		t.Fatal("did not fire exactly idle after the last activity")
	}
	if k, after := timeoutOf(t, w); k != TimeoutIdle || after != idle {
		t.Fatalf("got %v after %v", k, after)
	}
}

func TestWatchdogBoth(t *testing.T) {
	const idle, job = 10 * time.Second, 30 * time.Second
	t.Run("idle first when quiet", func(t *testing.T) {
		clk := newFakeClock()
		base := clk.Now()
		w := newWatchdog(idle, job, clk)
		defer w.Stop()
		if advance(t, clk, w, base, idle-time.Nanosecond) {
			t.Fatal("fired before idle")
		}
		if !advance(t, clk, w, base, idle) {
			t.Fatal("did not fire at idle")
		}
		if k, after := timeoutOf(t, w); k != TimeoutIdle || after != idle {
			t.Fatalf("got %v after %v, want idle after %v", k, after, idle)
		}
	})
	t.Run("job first when busy", func(t *testing.T) {
		clk := newFakeClock()
		base := clk.Now()
		w := newWatchdog(idle, job, clk)
		defer w.Stop()
		for at := 5 * time.Second; at < job; at += 5 * time.Second {
			clk.setNow(base, at)
			w.Touch()
			if advance(t, clk, w, base, at) {
				t.Fatalf("fired at %v despite activity", at)
			}
		}
		clk.setNow(base, job-time.Nanosecond)
		w.Touch()
		if advance(t, clk, w, base, job-time.Nanosecond) {
			t.Fatal("fired just under the job limit")
		}
		if !advance(t, clk, w, base, job) {
			t.Fatal("did not fire at the job limit")
		}
		if k, after := timeoutOf(t, w); k != TimeoutJob || after != job {
			t.Fatalf("got %v after %v, want job after %v", k, after, job)
		}
	})
	t.Run("job wins when both are due on the same tick", func(t *testing.T) {
		clk := newFakeClock()
		base := clk.Now()
		w := newWatchdog(job, job, clk)
		defer w.Stop()
		if !advance(t, clk, w, base, job) {
			t.Fatal("did not fire")
		}
		if k, _ := timeoutOf(t, w); k != TimeoutJob {
			t.Fatalf("kind = %v, want job", k)
		}
	})
}

func TestWatchdogFiresOnce(t *testing.T) {
	w := newWatchdog(time.Second, 0, newFakeClock())
	defer w.Stop()
	w.fire(&TimeoutError{Kind: TimeoutJob, After: time.Hour})
	w.fire(&TimeoutError{Kind: TimeoutIdle, After: time.Second})
	if k, after := timeoutOf(t, w); k != TimeoutJob || after != time.Hour {
		t.Fatalf("second fire overwrote the first: %v after %v", k, after)
	}
}

func TestWatchdogWriterTouchesOnNonEmptyWritesOnly(t *testing.T) {
	clk := newFakeClock()
	base := clk.Now()
	w := newWatchdog(0, 0, clk)
	var sink bytes.Buffer
	wr := w.Writer(&sink)

	clk.setNow(base, 5*time.Second)
	if n, err := wr.Write(nil); n != 0 || err != nil {
		t.Fatalf("empty write = %d, %v", n, err)
	}
	if got := w.last.Load(); got != base.UnixNano() {
		t.Fatalf("an empty write counted as activity (last moved by %v)", time.Duration(got-base.UnixNano()))
	}
	if n, err := wr.Write([]byte("abc")); n != 3 || err != nil {
		t.Fatalf("write = %d, %v", n, err)
	}
	if got, want := w.last.Load(), base.Add(5*time.Second).UnixNano(); got != want {
		t.Fatalf("last = %d, want %d: a non-empty write must touch", got, want)
	}
	if sink.String() != "abc" {
		t.Fatalf("dst got %q", sink.String())
	}
}

type errWriter struct {
	n   int
	err error
}

func (e errWriter) Write([]byte) (int, error) { return e.n, e.err }

func TestWatchdogWriterPropagatesDstError(t *testing.T) {
	w := newWatchdog(0, 0, newFakeClock())
	boom := errors.New("boom")
	n, err := w.Writer(errWriter{n: 1, err: boom}).Write([]byte("xy"))
	if n != 1 || !errors.Is(err, boom) {
		t.Fatalf("got %d, %v", n, err)
	}
}

func TestTailBufferLimits(t *testing.T) {
	write := func(limit int, chunks ...string) *TailBuffer {
		b := &TailBuffer{Limit: limit}
		for _, c := range chunks {
			if n, err := b.Write([]byte(c)); n != len(c) || err != nil {
				t.Fatalf("Write(%q) = %d, %v", c, n, err)
			}
		}
		return b
	}
	t.Run("under the limit is kept whole", func(t *testing.T) {
		if got := write(8, "1234567").String(); got != "1234567" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("exactly the limit is not cut", func(t *testing.T) {
		if got := write(8, "12345678").String(); got != "12345678" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("one over the limit drops the oldest byte", func(t *testing.T) {
		if got := write(8, "123456789").String(); got != "...23456789" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("exactly the limit across two writes is not cut", func(t *testing.T) {
		if got := write(8, "1234", "5678").String(); got != "12345678" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("cut stays marked after later small writes", func(t *testing.T) {
		if got := write(4, "123456", "7").String(); got != "...4567" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("empty buffer", func(t *testing.T) {
		if got := write(4).String(); got != "" {
			t.Fatalf("got %q", got)
		}
	})
	for _, limit := range []int{0, -1, -100} {
		t.Run(fmt.Sprintf("limit %d defaults to 4096", limit), func(t *testing.T) {
			data := strings.Repeat("a", 5000) + "END"
			got := write(limit, data).String()
			if want := "..." + data[len(data)-4096:]; got != want {
				t.Fatalf("len(got) = %d, want %d", len(got), len(want))
			}
			exact := write(limit, strings.Repeat("b", 4096)).String()
			if exact != strings.Repeat("b", 4096) {
				t.Fatalf("exactly 4096 bytes was cut: len %d", len(exact))
			}
		})
	}
}

func TestExitErrorMessage(t *testing.T) {
	if got := (&ExitError{Code: 3}).Error(); got != "worker exited with code 3" {
		t.Fatalf("no stderr: %q", got)
	}
	if got := (&ExitError{Code: 3, Stderr: "Traceback"}).Error(); got != "worker exited with code 3: Traceback" {
		t.Fatalf("with stderr: %q", got)
	}
}
