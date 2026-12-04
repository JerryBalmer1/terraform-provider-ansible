package local

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// running maps a root run id to the process-group ids of the workers this
// provider process started for it. It is package-level, not per Target, so
// a Target value built for Cancel sees runs started by another value.
var running = struct {
	sync.Mutex
	m map[string]map[int]struct{}
}{m: map[string]map[int]struct{}{}}

func register(rootRunID string, pgid int) {
	if rootRunID == "" {
		return
	}
	running.Lock()
	defer running.Unlock()
	if running.m[rootRunID] == nil {
		running.m[rootRunID] = map[int]struct{}{}
	}
	running.m[rootRunID][pgid] = struct{}{}
}

func unregister(rootRunID string, pgid int) {
	running.Lock()
	defer running.Unlock()
	delete(running.m[rootRunID], pgid)
	if len(running.m[rootRunID]) == 0 {
		delete(running.m, rootRunID)
	}
}

func snapshot(rootRunID string) []int {
	running.Lock()
	defer running.Unlock()
	out := make([]int, 0, len(running.m[rootRunID]))
	for pgid := range running.m[rootRunID] {
		out = append(out, pgid)
	}
	return out
}

// signalTerm and signalKill send SIGTERM and SIGKILL to a process group.
// They are variables so cancel_test.go can record and fake the signals.
var (
	signalTerm = terminateGroup
	signalKill = killGroup
)

// killGrace is how long a worker gets between SIGTERM and SIGKILL, both
// when Run stops it (ctx or timeout) and when Cancel does.
const killGrace = 10 * time.Second

// cancelPoll is how often Cancel checks whether terminated workers exited.
const cancelPoll = 100 * time.Millisecond

// Cancel stops every worker this provider process started whose
// exec.LabelRootRunID label (from RunOpts.Labels) equals rootRunID: the
// worker's process group gets SIGTERM, then SIGKILL if it has not exited
// after the kill grace period or when ctx ends. Run sees the exit and
// returns as usual. Workers started by another provider process are not
// visible. Cancel is idempotent and returns nil when nothing matches.
func (t *Target) Cancel(ctx context.Context, rootRunID string) error {
	pgids := snapshot(rootRunID)
	if len(pgids) == 0 {
		return nil
	}
	var errs []error
	for _, pgid := range pgids {
		if err := signalTerm(pgid); err != nil {
			errs = append(errs, err)
		}
	}
	if !waitGone(ctx, rootRunID) {
		for _, pgid := range snapshot(rootRunID) {
			if err := signalKill(pgid); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("local target: cancel %s: %w", rootRunID, errors.Join(errs...))
	}
	return nil
}

// waitGone waits up to killGrace (or until ctx ends) for every worker of
// rootRunID to exit, and reports whether they did.
func waitGone(ctx context.Context, rootRunID string) bool {
	timer := time.NewTimer(killGrace)
	defer timer.Stop()
	tick := time.NewTicker(cancelPoll)
	defer tick.Stop()
	for len(snapshot(rootRunID)) > 0 {
		select {
		case <-tick.C:
		case <-timer.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
	return true
}
