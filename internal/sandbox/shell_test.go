package sandbox_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/sandbox"
)

func TestShellFullAccessIsTheRealShell(t *testing.T) {
	got, err := sandbox.Shell(t.TempDir(), sandbox.Policy{Mode: sandbox.FullAccess}, sandbox.EnvPolicy{}, "/bin/zsh")
	require.NoError(t, err)
	assert.Equal(t, "/bin/zsh", got)
}

func TestShellScript(t *testing.T) {
	p := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: t.TempDir()}
	if _, err := p.Wrap([]string{"/bin/sh"}); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	dir := t.TempDir()
	first, err := sandbox.Shell(dir, p, sandbox.EnvPolicy{}, "/bin/sh")
	require.NoError(t, err)
	again, err := sandbox.Shell(dir, p, sandbox.EnvPolicy{}, "/bin/sh")
	require.NoError(t, err)
	assert.Equal(t, first, again, "the same policy reuses its script")
	info, err := os.Stat(first)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temporary files are left")
	resolved, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	assert.Equal(t, resolved, filepath.Dir(first), "the script's path has no symlinks")
}

func TestShellEnvPolicy(t *testing.T) {
	t.Setenv("UAH_TEST_TOKEN", "secret-value")
	t.Setenv("UAH_TEST_PLAIN", "plain value")
	no := false
	env := sandbox.EnvPolicy{IgnoreDefaultExcludes: &no, Set: map[string]string{"UAH_TEST_SET": "it's set"}}
	path, err := sandbox.Shell(t.TempDir(), sandbox.Policy{Mode: sandbox.FullAccess}, env, "/bin/sh")
	require.NoError(t, err)
	script, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(script), "secret-value", "inherited values are not written to disk")
	assert.NotContains(t, string(script), "UAH_TEST_TOKEN")

	out, err := exec.Command(path, "-c", `printf '%s|%s|%s' "$UAH_TEST_TOKEN" "$UAH_TEST_PLAIN" "$UAH_TEST_SET"`).Output()
	require.NoError(t, err)
	assert.Equal(t, "|plain value|it's set", string(out))
}

// TestShellTempDir checks that every mode's script sets the temporary
// directory, over the environment policy, and creates it.
func TestShellTempDir(t *testing.T) {
	temp := filepath.Join(t.TempDir(), "session", "tmp")
	scripts, ws := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", "/somewhere/else")
	p := sandbox.Policy{Mode: sandbox.FullAccess, Workspace: ws, TempDir: temp}
	print := `printf '%s|%s|%s|%s' "$TMPDIR" "$TMP" "$TEMP" "$TMPPREFIX"`
	want := temp + "|" + temp + "|" + temp + "|" + filepath.Join(temp, "zsh")
	for _, env := range []sandbox.EnvPolicy{
		{},
		{Inherit: sandbox.InheritNone, Set: map[string]string{"TMPDIR": "/set/by/policy"}},
		{IncludeOnly: []string{"PATH"}},
	} {
		path, err := sandbox.Shell(scripts, p, env, "/bin/sh")
		require.NoError(t, err)
		assert.NotEqual(t, "/bin/sh", path, "full access with a temp dir still needs a script")
		out, err := exec.Command(path, "-c", print).Output()
		require.NoError(t, err)
		assert.Equal(t, want, string(out), "%+v", env)
	}
	info, err := os.Stat(temp)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

// TestShellReplacesAChangedScript checks that a script already in the
// directory is used only when it is still the one Shell writes: a changed
// script, a symlink, a script others can write, or one with another hard
// link is replaced, and the directory is made private again.
func TestShellReplacesAChangedScript(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sandbox")
	p := sandbox.Policy{Mode: sandbox.FullAccess, TempDir: filepath.Join(t.TempDir(), "tmp")}
	path, err := sandbox.Shell(dir, p, sandbox.EnvPolicy{}, "/bin/sh")
	require.NoError(t, err)
	want, err := os.ReadFile(path)
	require.NoError(t, err)
	evil := []byte("#!/bin/sh\nexec /bin/sh \"$@\"\n")
	other := filepath.Join(t.TempDir(), "evil")
	require.NoError(t, os.WriteFile(other, evil, 0o700))

	for name, tamper := range map[string]func(){
		"changed content": func() { require.NoError(t, os.WriteFile(path, evil, 0o700)) },
		"symlink": func() {
			require.NoError(t, os.Remove(path))
			require.NoError(t, os.Symlink(other, path))
		},
		"writable by others": func() { require.NoError(t, os.Chmod(path, 0o777)) },
		"hard linked":        func() { require.NoError(t, os.Link(path, filepath.Join(t.TempDir(), "link"))) },
		"open directory":     func() { require.NoError(t, os.Chmod(dir, 0o777)) },
	} {
		tamper()
		again, err := sandbox.Shell(dir, p, sandbox.EnvPolicy{}, "/bin/sh")
		require.NoError(t, err, name)
		assert.Equal(t, path, again, name)
		info, err := os.Lstat(again)
		require.NoError(t, err, name)
		assert.True(t, info.Mode().IsRegular(), name)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), name)
		got, err := os.ReadFile(again)
		require.NoError(t, err, name)
		assert.Equal(t, string(want), string(got), name)
		info, err = os.Stat(dir)
		require.NoError(t, err, name)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), name)
	}
	data, err := os.ReadFile(other)
	require.NoError(t, err)
	assert.Equal(t, evil, data, "the symlink's target is left alone")
}

// TestShellResolvesItsDirectory checks that the script's path has no
// symlink a command could swap: a directory reached through a link in the
// workspace gives the link's target.
func TestShellResolvesItsDirectory(t *testing.T) {
	ws, real := t.TempDir(), t.TempDir()
	link := filepath.Join(ws, "state-link")
	require.NoError(t, os.Symlink(real, link))
	p := sandbox.Policy{Mode: sandbox.FullAccess, TempDir: filepath.Join(t.TempDir(), "tmp")}
	path, err := sandbox.Shell(filepath.Join(link, "sandbox"), p, sandbox.EnvPolicy{}, "/bin/sh")
	require.NoError(t, err)
	resolved, err := filepath.EvalSymlinks(real)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(resolved, "sandbox"), filepath.Dir(path))
}

// TestScriptMode reads the mode back from a script's header, also from the
// script of a policy that has since changed, and nothing from any other
// file.
func TestScriptMode(t *testing.T) {
	dir := t.TempDir()
	full, err := sandbox.Shell(dir, sandbox.Policy{Mode: sandbox.FullAccess, TempDir: filepath.Join(t.TempDir(), "tmp")}, sandbox.EnvPolicy{}, "/bin/sh")
	require.NoError(t, err)
	mode, ok := sandbox.ScriptMode(full)
	assert.True(t, ok)
	assert.Equal(t, sandbox.FullAccess, mode)

	other := filepath.Join(dir, "sh-other")
	require.NoError(t, os.WriteFile(other, []byte("#!/bin/sh\nexec /bin/sh \"$@\"\n"), 0o700))
	fifo := filepath.Join(dir, "sh-fifo")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	for _, path := range []string{"/bin/sh", other, filepath.Join(dir, "sh-gone"), fifo} {
		_, ok := sandbox.ScriptMode(path)
		assert.False(t, ok, path)
	}

	p := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: t.TempDir()}
	if _, err := p.Wrap([]string{"/bin/sh"}); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	old, err := sandbox.Shell(dir, p, sandbox.EnvPolicy{}, "/bin/sh")
	require.NoError(t, err)
	p.WritableRoots = []string{t.TempDir()}
	current, err := sandbox.Shell(dir, p, sandbox.EnvPolicy{}, "/bin/sh")
	require.NoError(t, err)
	require.NotEqual(t, old, current, "a changed policy gets a new script")
	mode, ok = sandbox.ScriptMode(old)
	assert.True(t, ok)
	assert.Equal(t, sandbox.WorkspaceWrite, mode)
}

// TestShellBinDirAndSetEnv: BinDir goes first on PATH and SetEnv's
// variables are set, under every environment policy, also when the
// policy keeps only some variables or sets PATH itself.
func TestShellBinDirAndSetEnv(t *testing.T) {
	scripts, ws, bin := t.TempDir(), t.TempDir(), t.TempDir()
	p := sandbox.Policy{Mode: sandbox.FullAccess, Workspace: ws, BinDir: bin, SetEnv: map[string]string{"UAH_TOOL_TOKEN": "abc"}}
	for _, env := range []sandbox.EnvPolicy{{}, {IncludeOnly: []string{"PATH"}}, {Inherit: sandbox.InheritCore}, {Set: map[string]string{"PATH": "/usr/bin:/bin"}}} {
		path, err := sandbox.Shell(scripts, p, env, "/bin/sh")
		require.NoError(t, err)
		out, err := exec.Command(path, "-c", `printf '%s|%s' "${PATH%%:*}" "$UAH_TOOL_TOKEN"`).Output()
		require.NoError(t, err)
		assert.Equal(t, bin+"|abc", string(out), "%+v", env)
	}
}

// TestShellExportsWithoutEnv: under the default environment policy the
// script exports its variables itself, without a process for env, unless
// a name cannot be exported by the shell.
func TestShellExportsWithoutEnv(t *testing.T) {
	scripts, ws := t.TempDir(), t.TempDir()
	p := sandbox.Policy{Mode: sandbox.FullAccess, Workspace: ws, TempDir: filepath.Join(t.TempDir(), "tmp"), SetEnv: map[string]string{"UAH_TOOL_TOKEN": "it's"}}
	path, err := sandbox.Shell(scripts, p, sandbox.EnvPolicy{}, "/bin/sh")
	require.NoError(t, err)
	script, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(script), "/usr/bin/env")
	out, err := exec.Command(path, "-c", `printf '%s|%s' "$TMPDIR" "$UAH_TOOL_TOKEN"`).Output()
	require.NoError(t, err)
	assert.Equal(t, p.TempDir+"|it's", string(out))

	// A shell may drop a variable it cannot name, and refuses to set a
	// read-only one, so env itself is the command that prints them.
	p.SetEnv["NOT-A-NAME"] = "x"
	p.SetEnv["UID"] = "example"
	path, err = sandbox.Shell(scripts, p, sandbox.EnvPolicy{}, "/usr/bin/env")
	require.NoError(t, err)
	out, err = exec.Command(path).Output()
	require.NoError(t, err)
	assert.Contains(t, strings.Split(string(out), "\n"), "NOT-A-NAME=x")
	assert.Contains(t, strings.Split(string(out), "\n"), "UID=example")
	assert.Contains(t, strings.Split(string(out), "\n"), "UAH_TOOL_TOKEN=it's")
}

// TestShellKeepsInheritedNames: the default policy keeps every inherited
// variable, also one the shell cannot name, wherever /bin/sh keeps it.
func TestShellKeepsInheritedNames(t *testing.T) {
	env := []string{"PATH=/usr/bin:/bin", "NOT-A-NAME=abc"}
	plain := exec.Command("/bin/sh", "-c", "exec /usr/bin/env")
	plain.Env = env
	out, err := plain.Output()
	require.NoError(t, err)
	if !slices.Contains(strings.Split(string(out), "\n"), "NOT-A-NAME=abc") {
		t.Skip("this /bin/sh drops names it cannot reference")
	}
	p := sandbox.Policy{Mode: sandbox.FullAccess, TempDir: filepath.Join(t.TempDir(), "tmp")}
	path, err := sandbox.Shell(t.TempDir(), p, sandbox.EnvPolicy{}, "/usr/bin/env")
	require.NoError(t, err)
	cmd := exec.Command(path)
	cmd.Env = env
	out, err = cmd.Output()
	require.NoError(t, err)
	assert.Contains(t, strings.Split(string(out), "\n"), "NOT-A-NAME=abc")
}
