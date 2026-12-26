package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRealFolder: one folder has one name, however a path leads to it, or
// two uahs would lock the same two folders in opposite orders.
func TestRealFolder(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	in := func(name string) string { return root + "/" + name }
	require.NoError(t, os.MkdirAll(in("z/sub"), 0o700))
	require.NoError(t, os.MkdirAll(in("m"), 0o700))
	require.NoError(t, os.Symlink(in("z"), in("a")))
	require.NoError(t, os.Symlink(in("z/sub"), in("m/link")))
	t.Chdir(in("a")) // $PWD names the link

	for path, want := range map[string]string{
		in("z/config.toml"):         "z",
		in("a/config.toml"):         "z",
		in("m/link/../config.toml"): "z",
		"config.toml":               "z",
		"./sub/config.toml":         "z/sub",
		"../m/config.toml":          "m",
		in("gone/config.toml"):      "gone",
	} {
		assert.Equal(t, in(want), realFolder(path), path)
	}
}
