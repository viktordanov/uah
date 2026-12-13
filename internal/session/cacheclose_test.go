package session_test

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/viktordanov/uah/internal/session"
)

// Like the embedded engine, take the session out of the engine map
// before waiting for its last background process. A second Forget would
// find nothing and could release a lease that the first still needs.
type stoppingEngine struct {
	*fakeEngine
	startedStop, stopped chan struct{}
	forgets, closes      atomic.Int32
	closeErr             error
}

func (e *stoppingEngine) Forget(string) {
	if e.forgets.Add(1) == 1 {
		close(e.startedStop)
		<-e.stopped
	}
}

func (e *stoppingEngine) Close() error {
	e.closes.Add(1)

	return e.closeErr
}

func TestSession_CloseKeepsCacheLeaseUntilBackgroundShutdown(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "sessions")
	e := &stoppingEngine{fakeEngine: newFakeEngine(fakeCaps{}), startedStop: make(chan struct{}), stopped: make(chan struct{}), closeErr: errors.New("shutdown failed")}
	release := sync.OnceFunc(func() { close(e.stopped) })
	defer release()
	s, err := session.Open(t.Context(), e, session.Options{Settings: settings(), SessionsDir: dir})
	require.NoError(t, err)
	lease, err := os.Open(filepath.Join(dir, s.ID()+".cache-use"))
	require.NoError(t, err)
	defer lease.Close()
	exclusive := func() error { return unix.Flock(int(lease.Fd()), unix.LOCK_EX|unix.LOCK_NB) }
	require.ErrorIs(t, exclusive(), unix.EWOULDBLOCK)
	done := make(chan error, 2)
	go func() { done <- s.Close() }()
	select {
	case <-e.startedStop:
	case <-time.After(5 * time.Second):
		t.Fatal("engine shutdown did not start")
	}
	go func() { done <- s.Close() }()
	// A caller that returns while the first is still stopping resources
	// can make a concurrent prune observe the session as unused.
	n := 2
	select {
	case <-done:
		n--
		t.Error("second Close returned before shutdown")
	case <-time.After(75 * time.Millisecond):
	}
	assert.ErrorIs(t, exclusive(), unix.EWOULDBLOCK)
	release()
	for range n {
		select {
		case err := <-done:
			assert.ErrorIs(t, err, e.closeErr)
		case <-time.After(5 * time.Second):
			t.Fatal("Close did not return")
		}
	}
	assert.NoError(t, exclusive())
	assert.ErrorIs(t, s.Close(), e.closeErr)
	assert.EqualValues(t, 1, e.forgets.Load())
	assert.EqualValues(t, 1, e.closes.Load())
}
