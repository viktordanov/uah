package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestSessionsPrune(t *testing.T) {
	t.Parallel()
	const id = "7a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	const name = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad-d"
	const command = `test "$GOCACHE" = keep && mkdir -p "$UAH_GO_CACHE/ba" && printf abc > "$UAH_GO_CACHE/ba/` + name + `"`
	e, env := fakeEnv(t, fakellm.Reply{Commands: []string{command}}, fakellm.Reply{Text: "answer"})
	p := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: e.Workspace}
	if _, err := p.Wrap([]string{"/bin/sh"}); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	env = append(env, "GOCACHE=keep", "UAH_GO_CACHE=/untrusted")
	run := uahWith(t, env, "", "run", "-q", "--session-id", id, "-C", e.Workspace, "first")
	require.Equal(t, 0, run.code, run.stderr)
	sessions := filepath.Join(e.StateDir, "sessions")
	temp := session.TempDir(sessions, id)
	cache := session.GoCachePath(temp)
	payload := filepath.Join(cache, "ba", name)
	require.FileExists(t, payload)
	legacy := filepath.Join(temp, "go-build", "notes")
	writeFile(t, legacy, "legacy")
	writeFile(t, filepath.Join(temp, "user-file"), "mine")
	// The supplied link/.. is a different directory from the lexical
	// parent. A prune must never silently switch to this fixture.
	other := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(other, "child"), 0o700))
	link := filepath.Join(e.StateDir, "alias")
	require.NoError(t, os.Symlink(filepath.Join(other, "child"), link))
	rejected := uahWith(t, env, "", "sessions", "prune", "--caches", "--delete", "--budget", "0", "--state-dir", link+"/..")
	require.NotZero(t, rejected.code, rejected.stdout)
	require.FileExists(t, payload)

	before, _ := sessionSnapshot(t, e.StateDir)
	plain := uahWith(t, env, "", "sessions", "prune", "--caches")
	require.Equal(t, 0, plain.code, plain.stderr)
	assert.Contains(t, plain.stdout, "too recent")
	assert.Contains(t, plain.stdout, "legacy cache, inspect manually")
	assert.Contains(t, plain.stdout, "Preview")
	for _, args := range [][]string{
		{"sessions", "prune", "--caches", "--budget", "0", "--json"},
		{"sessions", "--json", "prune", "--caches", "--dry-run", "--budget", "0B"},
		{"--state-dir", e.StateDir, "sessions", "prune", "--caches", "--budget", "0", "--json"},
	} {
		r := uahWith(t, env, "", args...)
		require.Equal(t, 0, r.code, r.stderr)
		var out session.CachePrune
		require.NoError(t, json.Unmarshal([]byte(r.stdout), &out))
		assert.True(t, out.DryRun)
		assert.Equal(t, int64(3), out.Selected, r.stdout)
		assert.Zero(t, out.Removed)
	}
	after, _ := sessionSnapshot(t, e.StateDir)
	assert.Equal(t, before, after, "preview leaves even lock and directory times unchanged")
	r := uahWith(t, env, "", "sessions", "prune", "--caches", "--budget", "0", "--delete", "--json")
	require.Equal(t, 0, r.code, r.stderr)
	var out session.CachePrune
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &out))
	assert.False(t, out.DryRun)
	assert.Equal(t, int64(3), out.Removed, r.stdout)
	assert.NoFileExists(t, payload)
	assert.FileExists(t, legacy)
	assert.FileExists(t, filepath.Join(temp, "user-file"))
	assert.FileExists(t, filepath.Join(cache, ".uah-cache-id"))
	after, _ = sessionSnapshot(t, e.StateDir)
	delete(before, payload)
	delete(before, filepath.Dir(payload))
	delete(after, filepath.Dir(payload))
	assert.Equal(t, before, after, "only build outputs and their parent directory stamps can change")
	resumed := uahWith(t, env, "", "run", "-q", "--session", id, "second")
	require.Equal(t, 0, resumed.code, resumed.stderr)
}

func TestSessionsPruneFlagsAndNoMigration(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".config", "uagent", "config.toml"), "effort = \"low\"\n")
	state := filepath.Join(home, "other")
	uahHome := filepath.Join(home, "uah-home")
	env := []string{"HOME=" + home, "UAH_HOME=" + uahHome, "UAH_STATE_DIR=" + state, "XDG_CONFIG_HOME=", "XDG_STATE_HOME="}
	for _, args := range [][]string{
		{"sessions", "prune", "--caches", "--older-than", "14d", "--dry-run"},
		{"sessions", "--state-dir", state, "prune", "--caches", "--delete", "--budget", "1G"},
		{"sessions", "prune", "--state-dir", state, "--caches", "--budget", "512MiB", "--older-than", "48h"},
	} {
		res := uahWith(t, env, "", args...)
		assert.Equal(t, 0, res.code, res.stderr)
	}
	for _, args := range [][]string{
		{"sessions", "prune", "--delete"},
		{"sessions", "prune", "--caches", "--delete", "--dry-run"},
		{"sessions", "prune", "--caches", "--delete", "--dry-run=false"},
		{"sessions", "prune", "--caches", "--older-than", "0d"},
		{"sessions", "prune", "--caches", "--older-than", "-1h"},
		{"sessions", "prune", "--caches", "--older-than", "10000000000d"},
		{"sessions", "prune", "--caches", "--budget", "-1"},
		{"sessions", "prune", "--caches", "--budget", "1.7"},
		{"sessions", "prune", "--caches", "--budget", "999999999999G"},
		{"sessions", "prune", "--caches", "--budget", "NaN"},
		{"sessions", "prune", "--caches", "--delete", "unexpected"},
		{"sessions", "--search", "term", "prune", "--caches", "--delete"},
		{"-s", "one", "sessions", "prune", "--caches", "--delete"},
		{"sessions", "prune", "--caches", "--delete", "-C", "."},
	} {
		res := uahWith(t, env, "", args...)
		assert.Equal(t, 2, res.code, args)
	}
	assert.NoDirExists(t, state)
	assert.NoDirExists(t, uahHome)
	assert.NoDirExists(t, filepath.Join(home, ".uah"))
	assert.FileExists(t, filepath.Join(home, ".config", "uagent", "config.toml"))
	_, err := os.Stat(state)
	assert.ErrorIs(t, err, os.ErrNotExist)
}
