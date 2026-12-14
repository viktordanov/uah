package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/session"
)

func TestProtectedComputerGrants(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "actual")
	require.NoError(t, os.Mkdir(dir, 0o700))
	link := filepath.Join(root, "state")
	require.NoError(t, os.Symlink(dir, link))
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	for _, enabled := range []bool{true, false} {
		var r Resolved
		var opts session.Options
		require.NoError(t, protectComputerGrants(&r, &opts, link, enabled))
		want := filepath.Join(real, "computer-permissions")
		require.Contains(t, r.Sandbox.ReadOnly, want)
		if enabled {
			require.Equal(t, want, opts.ComputerDir)
			require.DirExists(t, want)
		} else {
			require.Empty(t, opts.ComputerDir)
		}
	}
}

func TestRefuseLinkedGrantDirectory(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(root, "computer-permissions")))
	var opts session.Options
	require.Error(t, protectComputerGrants(&Resolved{}, &opts, root, true))
	require.Empty(t, opts.ComputerDir)
}
