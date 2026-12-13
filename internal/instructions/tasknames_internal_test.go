package instructions

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskNamesFallback(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	const name = "пример"
	require.NoError(t, os.Mkdir(filepath.Join(base, name), 0o700))
	root, err := os.OpenRoot(base)
	require.NoError(t, err)
	defer root.Close()
	info, err := root.Lstat(name)
	require.NoError(t, err)
	d := requestedDir{rel: name, info: info}
	if runtime.GOOS == "darwin" {
		require.Equal(t, name, d.direct(root))
	}

	// Simulate missing descriptor paths independently of the platform.
	b := namingBudget{entries: 8, stats: 1}
	names := taskNames{name: ""}
	require.NoError(t, b.matchDirectories(root, ".", []requestedDir{d}, names))
	require.Empty(t, names)
	require.Zero(t, b.stats)
	require.Equal(t, 7, b.entries)
	names[name] = ""
	require.ErrorIs(t, b.matchDirectories(root, ".", []requestedDir{d}, names), errDirectoryBudget)
	require.Contains(t, names, name)
	require.Equal(t, 6, b.entries)
	b = namingBudget{stats: 4}
	require.ErrorIs(t, b.matchDirectories(root, ".", []requestedDir{d}, names), errDirectoryBudget)
	require.Equal(t, 4, b.stats)

	// Neither spelling nor a link to the original is proof of identity.
	require.NoError(t, os.Rename(filepath.Join(base, name), filepath.Join(t.TempDir(), "moved")))
	require.NoError(t, os.Mkdir(filepath.Join(base, name), 0o700))
	require.Empty(t, d.direct(root))
	b = namingBudget{entries: 8, stats: 1}
	require.ErrorIs(t, b.matchDirectories(root, ".", []requestedDir{d}, names), os.ErrInvalid)
	require.Contains(t, names, name)
}
