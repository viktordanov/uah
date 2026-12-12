package embedded

import (
	"sync"
	"testing"
)

// WatchCheckpointRestores tracks actual coordinator launches instead of
// counting the mere existence of a cache file.
func WatchCheckpointRestores(t *testing.T, workspace string) func() []bool {
	t.Helper()
	var mu sync.Mutex
	var hits []bool
	hook := func(w *wiring, a *agent) {
		if w.l.Request.Workspace != workspace {
			return
		}
		a.compactor.mu.Lock()
		hit := a.compactor.anchor != nil
		a.compactor.mu.Unlock()
		mu.Lock()
		hits = append(hits, hit)
		mu.Unlock()
	}
	onStart.Store(&hook)
	t.Cleanup(func() { onStart.Store(nil) })
	return func() []bool { mu.Lock(); defer mu.Unlock(); return append([]bool(nil), hits...) }
}
