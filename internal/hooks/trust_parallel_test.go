package hooks_test

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/hooks"
)

// TestTrust_ParallelApprovals: uahs that read the trust file before any of
// them saved each approve a hook, and every approval stays.
func TestTrust_ParallelApprovals(t *testing.T) {
	t.Parallel()
	const uahs = 24
	workspace := t.TempDir()
	file := filepath.Join(t.TempDir(), "hook_trust.json")
	command := func(i int) string { return fmt.Sprintf("echo %d", i) }
	open := make([]*hooks.Trust, uahs)
	for i := range open {
		var err error
		open[i], err = hooks.LoadTrust(file)
		require.NoError(t, err)
	}

	var wg sync.WaitGroup
	for i, trust := range open {
		wg.Go(func() { assert.NoError(t, trust.Allow(workspace, command(i))) })
	}
	wg.Wait()

	saved, err := hooks.LoadTrust(file)
	require.NoError(t, err)
	for i := range uahs {
		assert.True(t, saved.Trusted(workspace, command(i)), "the approval of %q was lost", command(i))
	}
}
