package embedded

import (
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
	"weak"
)

// A busy machine may start fish more slowly than a user would wait for it.
// One test waits until this limit has passed.
func init() { fishSnapshotTimeout = 20 * time.Second }

// SlowCanceledCalls delays the end of each canceled model request by d, as a
// loaded machine may, until the test ends. Tests that run
// alongside it may slow down too.
func SlowCanceledCalls(t *testing.T, d time.Duration) {
	t.Helper()
	canceledEndDelay.Store(int64(d))
	t.Cleanup(func() { canceledEndDelay.Store(0) })
}

// BeforePatchWrite runs fn after each patch was approved and before its
// job reads and writes the files, until the test ends.
func BeforePatchWrite(t *testing.T, fn func()) {
	t.Helper()
	hook := func(patchPlan) { fn() }
	beforePatchWrite.Store(&hook)
	t.Cleanup(func() { beforePatchWrite.Store(nil) })
}

// WaitForShellWait returns once a wait_shell call of one of the engine's
// sessions waits on the shell id. The call's ToolStarted comes before that.
func WaitForShellWait(t *testing.T, e *Engine, id string) {
	t.Helper()
	waits := func() bool {
		e.shells.mu.Lock()
		defer e.shells.mu.Unlock()
		for _, ss := range e.shells.sessions {
			if sh := ss.byID[id]; sh != nil && sh.waiters > 0 {
				return true
			}
		}

		return false
	}
	for deadline := time.Now().Add(30 * time.Second); !waits(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no wait_shell call waits on %s", id)
		}
	}
}

// WatchSyncs syncs session files only where a record needs it, never after
// a window, until the test ends, and returns the sizes that each sync of a
// session file made durable, by the file's name.
func WatchSyncs(t *testing.T) func(name string) []int64 {
	t.Helper()
	var mu sync.Mutex
	sizes := map[string][]int64{}
	window := syncWindow
	syncWindow = time.Hour
	onSync = func(path string, size int64) {
		mu.Lock()
		sizes[filepath.Base(path)] = append(sizes[filepath.Base(path)], size)
		mu.Unlock()
	}
	t.Cleanup(func() { syncWindow, onSync = window, nil })

	return func(name string) []int64 {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(sizes[name])
	}
}

// startHooks are the functions addStart added, by their own address.
var startHooks sync.Map

var installStartHooks = sync.OnceFunc(func() {
	all := func(w *wiring, a *agent) {
		startHooks.Range(func(_, hook any) bool {
			hook.(func(*wiring, *agent))(w, a)

			return true
		})
	}
	onStart.Store(&all)
})

// addStart calls hook at each run's start until remove, alongside the hooks
// of the tests that run at the same time. A hook sees their runs too.
func addStart(hook func(*wiring, *agent)) (remove func()) {
	installStartHooks()
	startHooks.Store(&hook, hook)

	return func() { startHooks.Delete(&hook) }
}

// WatchRuns watches the runs that start in workspace until the test ends,
// and returns how many of them a collection leaves reachable: their
// wiring, agent, or model client.
func WatchRuns(t *testing.T, workspace string) func() int {
	t.Helper()
	var mu sync.Mutex
	var held []func() bool
	hook := func(w *wiring, a *agent) {
		if w.l.Request.Workspace != workspace {
			return
		}
		wp, ap, sp := weak.Make(w), weak.Make(a), weak.Make(a.llm)
		mu.Lock()
		held = append(held, func() bool { return wp.Value() != nil || ap.Value() != nil || sp.Value() != nil })
		mu.Unlock()
	}
	t.Cleanup(addStart(hook))

	return func() int {
		runtime.GC()
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, reachable := range held {
			if reachable() {
				n++
			}
		}

		return n
	}
}

// HoldsConversation reports whether a session still owns the model input
// or response after the run. The advisor and patch rules need them live.
func (e *Engine) HoldsConversation(id string) bool {
	last, _ := e.last.get(id)

	return last.live != nil
}

// ReleaseIdleMemory runs the production idle callback without a timer.
var ReleaseIdleMemory = (*Engine).releaseMemory

// WaitFishSnapshot waits until the session's fish snapshot is taken or
// failed.
func (e *Engine) WaitFishSnapshot(id string) {
	s := e.fish.get(id)
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}
