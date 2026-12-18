package shellenv_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/shellenv"
)

// fishRun runs fish directly with env added to the test's environment.
func fishRun(t *testing.T, fish string, env ...string) shellenv.FishRun {
	t.Helper()

	return func(ctx context.Context, args []string, command string) (string, error) {
		cmd := exec.CommandContext(ctx, fish, append(args, "-c", command)...)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.Output()

		return string(out), err
	}
}

func writeTo(dir string) func(string) (string, error) {
	return func(content string) (string, error) {
		path := filepath.Join(dir, "snapshot.fish")

		return path, os.WriteFile(path, []byte(content), 0o600)
	}
}

func TestFishSnapshotKeepsWhatTheConfigurationSetUp(t *testing.T) {
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("no fish here")
	}
	t.Parallel()
	home := t.TempDir()
	cfg := filepath.Join(home, "config")
	bin := filepath.Join(home, "tools")
	require.NoError(t, os.MkdirAll(filepath.Join(cfg, "fish", "functions"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(cfg, "fish", "conf.d"), 0o700))
	require.NoError(t, os.MkdirAll(bin, 0o700))
	write := func(rel, content string) {
		require.NoError(t, os.WriteFile(filepath.Join(cfg, "fish", rel), []byte(content), 0o600))
	}
	write("config.fish", `set -gx SNAP_EXPORTED 'it'\''s "quoted"'
set -g snap_list a 'b c' ''
set -gx SNAP_DIRS /one /two
fish_add_path --global --path `+bin+`
function inline_fn
    echo inline $argv
end
umask 0077
function ls
    echo my ls
end
if status is-interactive
    read -P 'never asked: ' answer
end
`)
	write("conf.d/plugin.fish", "function _plugin_hidden; echo hidden; end\nalias greet 'echo hello'\n")
	write("functions/autoloaded.fish", "function autoloaded; echo autoloaded; end\n")
	env := []string{"XDG_CONFIG_HOME=" + cfg, "XDG_DATA_HOME=" + filepath.Join(home, "data")}
	// A universal variable, which fish without its configuration lacks.
	universal := exec.Command(fish, "-c", "set -U snap_universal kept")
	universal.Env = append(os.Environ(), env...)
	require.NoError(t, universal.Run())

	path, err := shellenv.FishSnapshot(t.Context(), fishRun(t, fish, env...), writeTo(t.TempDir()))
	require.NoError(t, err)
	args := append(shellenv.FishArgs(path), "-c",
		`echo $SNAP_EXPORTED; count $snap_list; printf '[%s]' $snap_list; echo; inline_fn x; _plugin_hidden; greet; autoloaded; echo $snap_universal; contains -- `+bin+` $PATH; and echo on-path; env | string match 'SNAP_DIRS=*'; umask; ls`)
	cmd := exec.Command(fish, args...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Equal(t, `it's "quoted"
3
[a][b c][]
inline x
hidden
hello
autoloaded
kept
on-path
SNAP_DIRS=/one /two
0077
my ls
`, string(out))
}

func TestFishSnapshotRefusesAConfigurationThatChangesDirectory(t *testing.T) {
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("no fish here")
	}
	t.Parallel()
	cfg := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(cfg, "fish"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(cfg, "fish", "config.fish"), []byte("cd /\n"), 0o600))
	dir := t.TempDir()
	run := func(ctx context.Context, args []string, command string) (string, error) {
		cmd := exec.CommandContext(ctx, fish, append(args, "-c", command)...)
		cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+cfg)
		cmd.Dir = dir
		out, err := cmd.Output()

		return string(out), err
	}
	_, err = shellenv.FishSnapshot(t.Context(), run, writeTo(t.TempDir()))
	require.ErrorIs(t, err, shellenv.ErrFishSnapshot)
}

func TestFishSnapshotFailsForABrokenShell(t *testing.T) {
	t.Parallel()
	run := func(context.Context, []string, string) (string, error) { return "partial", nil }
	_, err := shellenv.FishSnapshot(t.Context(), run, writeTo(t.TempDir()))
	require.ErrorIs(t, err, shellenv.ErrFishSnapshot)
}

func TestFishArgsQuoteThePath(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"--no-config", "-C", `source '/a b/it\'s'`}, shellenv.FishArgs("/a b/it's"))
	assert.True(t, shellenv.IsFish("/opt/homebrew/bin/fish"))
	assert.False(t, shellenv.IsFish("/bin/zsh"))
	assert.False(t, strings.Contains(shellenv.FishArgs("x")[2], "\n"))
}
