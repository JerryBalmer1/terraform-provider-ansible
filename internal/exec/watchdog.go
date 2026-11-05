package exec

import (
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// Watchdog enforces RunOpts.IdleTimeout and RunOpts.JobTimeout for a target.
// Wrap the worker's stdout with Writer so every write counts as activity;
// Expired is closed (and Err set) when a timeout fires. Stop releases the
// timers. Targets kill the worker when Expired fires.
type Watchdog struct {
	idle, job time.Duration
	last      atomic.Int64
	expired   chan struct{}
	once      sync.Once
	err       atomic.Pointer[TimeoutError]
	stop      chan struct{}
	stopOnce  sync.Once
}

// NewWatchdog starts a watchdog. Zero durations disable that timeout.
func NewWatchdog(idle, job time.Duration) *Watchdog {
	w := &Watchdog{idle: idle, job: job, expired: make(chan struct{}), stop: make(chan struct{})}
	w.last.Store(time.Now().UnixNano())
	if idle > 0 || job > 0 {
		go w.loop()
	}
	return w
}

func (w *Watchdog) loop() {
	start := time.Now()
	tick := time.Second
	if w.idle > 0 && w.idle/4 < tick {
		tick = max(w.idle/4, 10*time.Millisecond)
	}
	if w.job > 0 && w.job/4 < tick {
		tick = max(w.job/4, 10*time.Millisecond)
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-w.stop:
			return
		case now := <-t.C:
			if w.job > 0 && now.Sub(start) >= w.job {
				w.fire(&TimeoutError{Kind: TimeoutJob, After: w.job})
				return
			}
			if w.idle > 0 && now.Sub(time.Unix(0, w.last.Load())) >= w.idle {
				w.fire(&TimeoutError{Kind: TimeoutIdle, After: w.idle})
				return
			}
		}
	}
}

func (w *Watchdog) fire(err *TimeoutError) {
	w.once.Do(func() {
		w.err.Store(err)
		close(w.expired)
	})
}

// Touch records activity.
func (w *Watchdog) Touch() { w.last.Store(time.Now().UnixNano()) }

// Expired is closed when a timeout fires.
func (w *Watchdog) Expired() <-chan struct{} { return w.expired }

// Err returns the timeout that fired, or nil.
func (w *Watchdog) Err() error {
	if e := w.err.Load(); e != nil {
		return e
	}
	return nil
}

// Stop ends the watchdog; it never fires afterwards.
func (w *Watchdog) Stop() { w.stopOnce.Do(func() { close(w.stop) }) }

// Writer wraps dst so that every non-empty write resets the idle timer.
func (w *Watchdog) Writer(dst io.Writer) io.Writer { return &touchWriter{w: w, dst: dst} }

type touchWriter struct {
	w   *Watchdog
	dst io.Writer
}

func (t *touchWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		t.w.Touch()
	}
	return t.dst.Write(p)
}

// TailBuffer keeps the last Limit bytes written to it. Targets use it for
// stderr so error messages stay bounded.
type TailBuffer struct {
	Limit int
	mu    sync.Mutex
	buf   []byte
	cut   bool
}

func (b *TailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	limit := b.Limit
	if limit <= 0 {
		limit = 4096
	}
	b.buf = append(b.buf, p...)
	if len(b.buf) > limit {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-limit:]...)
		b.cut = true
	}
	return len(p), nil
}

// String returns the kept tail, prefixed with "..." if bytes were dropped.
func (b *TailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cut {
		return "..." + string(b.buf)
	}
	return string(b.buf)
}
