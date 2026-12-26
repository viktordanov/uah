package tomledit_test

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/config/tomledit"
)

// TestLockWithoutListing: a folder one may write to but not list cannot be
// locked, and a file in it can still be edited, as before there was a lock.
func TestLockWithoutListing(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may list any folder")
	}
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o300))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	unlock, err := tomledit.Lock(filepath.Join(dir, "config.toml"))
	require.NoError(t, err)
	unlock()
}

// TestLockWaitsForItsTurn: a second edit in the folder, by any path to it,
// waits for the first, and one that a stuck uah holds up gives up and says
// that it changed nothing. The clock is synctest's, so nothing here waits.
func TestLockWaitsForItsTurn(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home") // Lock makes it
	path := filepath.Join(dir, "config.toml")
	synctest.Test(t, func(t *testing.T) {
		unlock, err := tomledit.Lock(path)
		require.NoError(t, err)
		start := time.Now()
		_, err = tomledit.Lock(path)
		require.ErrorContains(t, err, path+" was not changed: another uah")
		assert.Less(t, time.Since(start), time.Minute)

		second := make(chan error)
		go func() {
			next, err := tomledit.Lock(filepath.Join(dir, "..", "home", "config.toml"))
			second <- err
			next()
		}()
		select {
		case <-second:
			t.Fatal("the first still has it")
		case <-time.After(time.Second):
		}
		unlock()
		require.NoError(t, <-second)
	})
}
