package embedded

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/viktordanov/uah/internal/sandbox"
)

// The helper models a foreground build holding a cache file. Its lock
// disappears on exit, even if a process that reaps orphans is slow.
func TestRunReviewCommandCancelForeground(t *testing.T) {
	if os.Getenv("REVIEW_COMMAND_TEST_CHILD") == "1" {
		file, err := os.OpenFile("payload", os.O_RDWR, 0)
		require.NoError(t, err)
		defer file.Close()
		require.NoError(t, unix.Flock(int(file.Fd()), unix.LOCK_EX))
		require.NoError(t, os.WriteFile("ready", nil, 0o600))
		for until := time.Now().Add(6 * time.Second); time.Now().Before(until); {
			if _, err := os.Stat("release"); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("foreground helper expired")
	}
	t.Parallel()
	exe, err := os.Executable()
	require.NoError(t, err)
	// The final builtin keeps /bin/sh waiting for its foreground child.
	// Neither command starts a background job or detaches.
	command := `REVIEW_COMMAND_TEST_CHILD=1 TMPDIR="$PWD" ` + sandbox.Quote(exe) + ` -test.run='^TestRunReviewCommandCancelForeground$'; exit "$?"`
	type result struct {
		output string
		exit   int
		err    error
	}
	type job struct {
		cancel  context.CancelFunc
		done    chan result
		release func()
		lock    func() error
	}
	start := func() job {
		dir := t.TempDir()
		file, err := os.Create(filepath.Join(dir, "payload"))
		require.NoError(t, err)
		ctx, cancel := context.WithCancel(t.Context())
		j := job{
			cancel:  cancel,
			done:    make(chan result, 1),
			release: func() { _ = os.WriteFile(filepath.Join(dir, "release"), nil, 0o600) },
			lock:    func() error { return unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB) },
		}
		t.Cleanup(func() {
			j.release() // also let an orphan exit if the regression returns
			cancel()
			assert.Eventually(t, func() bool { return j.lock() == nil }, time.Second, 10*time.Millisecond)
			_ = file.Close()
		})
		go func() {
			out, exit, err := runReviewCommand(ctx, reviewShell, command, dir)
			j.done <- result{out, exit, err}
		}()
		require.Eventually(t, func() bool {
			_, err := os.Stat(filepath.Join(dir, "ready"))
			return err == nil && errors.Is(j.lock(), unix.EWOULDBLOCK)
		}, 5*time.Second, 10*time.Millisecond)

		return j
	}

	control, target := start(), start()
	target.cancel()
	stopped := <-target.done
	require.ErrorIs(t, stopped.err, context.Canceled, stopped.output)
	assert.Equal(t, -1, stopped.exit)
	assert.Eventually(t, func() bool { return target.lock() == nil }, 500*time.Millisecond, 10*time.Millisecond,
		"the canceled command left its foreground helper using the cache")
	require.ErrorIs(t, control.lock(), unix.EWOULDBLOCK)
	control.release()
	finished := <-control.done
	require.NoError(t, finished.err, finished.output)
	assert.Zero(t, finished.exit, finished.output)
}
