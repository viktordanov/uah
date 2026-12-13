package session_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/session"
)

func TestRemovalIncludesOnlyTheSessionsCheckpoint(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sessions")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	target := filepath.Join(dir, "one.checkpoint.json")
	other := filepath.Join(dir, "two.checkpoint.json")
	for _, path := range []string{target, other, filepath.Join(dir, "one.session.jsonl")} {
		require.NoError(t, os.WriteFile(path, []byte("{}"), 0o600))
	}
	plan, err := session.PlanRemoval(root, "one")
	require.NoError(t, err)
	require.Contains(t, plan.Paths, target)
	require.NotContains(t, plan.Paths, other)
	require.FileExists(t, target)
	require.NoError(t, plan.Remove())
	require.NoFileExists(t, target)
	require.FileExists(t, other)
}
