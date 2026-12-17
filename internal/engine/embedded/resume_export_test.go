package embedded

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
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

// RecheckCheckpoint opens the actual run store before changing the
// compaction metadata, without timing a race against a coordinator.
func RecheckCheckpoint(t *testing.T, eng *Engine, id string, mutate func()) error {
	t.Helper()
	w := &wiring{e: eng}
	w.l.SessionsDir = eng.sessionsDir()
	w.l.Checkpoint = readPrefix(t.Context(), w.l.SessionsDir, id)
	t.Cleanup(func() { require.NoError(t, w.cleanup()) })
	s, err := w.openStore(t.Context(), core.Request{SessionID: id}, nil, engine.Options{})
	require.NoError(t, err)
	require.NotNil(t, s.prefix)
	mutate()
	_, err = w.compactor(t.Context(), s, &switcher{}, compaction.TriggerManual, "")

	return err
}
