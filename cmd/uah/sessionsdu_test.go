package main_test

import (
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// TestSessionsDU measures a real runner session while its lock is held.
// Opening the index is a write even when a command only lists sessions.
func TestSessionsDU(t *testing.T) {
	t.Parallel()
	e, env := fakeEnv(t, fakellm.Reply{Commands: []string{"echo hello"}}, fakellm.Reply{Text: "answer"})
	const id = "7a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	run := uahWith(t, env, "", "run", "-q", "--session-id", id, "-C", e.Workspace, "first question")
	require.Equal(t, 0, run.code, run.stderr)
	sessions := filepath.Join(e.StateDir, "sessions")
	writeFile(t, filepath.Join(session.TempDir(sessions, id), "go-build", "a", "cache"), "cold cache")
	writeFile(t, filepath.Join(session.ReviewTempDir(sessions, id), "another"), "unknown")
	unlock, err := harness.LockSession(e.StateDir, id)
	require.NoError(t, err)
	defer unlock()

	before, want := sessionSnapshot(t, e.StateDir)
	res := uahWith(t, env, "", "sessions", "du", "--json")
	require.Equal(t, 0, res.code, res.stderr)
	var report session.DiskReport
	require.NoError(t, json.Unmarshal([]byte(res.stdout), &report))
	require.Len(t, report.Sessions, 1)
	assert.Equal(t, id, report.Sessions[0].ID)
	assert.WithinDuration(t, time.Now(), report.Sessions[0].LastActivity, time.Minute)
	assert.NotContains(t, res.stdout, "first question")
	assert.Positive(t, report.Total.Runs)
	assert.Positive(t, report.Total.Transcript)
	assert.Equal(t, int64(len("cold cache")), report.Total.Legacy)
	assert.Equal(t, int64(len("unknown")), report.Total.Scratch)
	assert.Equal(t, want, report.Total.Total)
	assert.Equal(t, report.Sessions[0].Bytes, report.Total)

	plain := uahWith(t, env, "", "sessions", "du", "--bytes")
	require.Equal(t, 0, plain.code, plain.stderr)
	for _, word := range []string{"SESSION", "ACTIVE", "HISTORY", "RUNS", "TOOLS", "IMAGES", "MANAGED", "LEGACY", "SCRATCH", id[:8], strconv.FormatInt(want, 10)} {
		assert.Contains(t, plain.stdout, word)
	}
	assert.NotContains(t, plain.stdout, "\x1b[")
	after, _ := sessionSnapshot(t, e.StateDir)
	assert.Equal(t, before, after, "no index, lock, run record or scratch data changed")
}

type diskStamp struct {
	Modified time.Time
	Hash     [32]byte
}

func sessionSnapshot(t *testing.T, state string) (map[string]diskStamp, int64) {
	t.Helper()
	stamps := make(map[string]diskStamp)
	var total int64
	require.NoError(t, filepath.WalkDir(state, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := entry.Info()
		if err != nil {
			return err
		}
		stamp := diskStamp{Modified: fi.ModTime()}
		if fi.Mode().IsRegular() {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			stamp.Hash = sha256.Sum256(b)
			for _, name := range []string{"sessions", "images", "runs"} {
				if rel, _ := filepath.Rel(filepath.Join(state, name), path); filepath.IsLocal(rel) {
					total += fi.Size()
				}
			}
		}
		stamps[path] = stamp
		return nil
	}))

	return stamps, total
}

// A read-only scan must not trigger the one-time move into a missing home.
// Check flags before and after the subcommand against real CLI parsing.
func TestSessionsDUNoMigration(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".config", "uagent", "config.toml"), "effort = \"low\"\n")
	env := []string{"HOME=" + home, "UAH_HOME=", "UAH_STATE_DIR=", "XDG_CONFIG_HOME=", "XDG_STATE_HOME="}
	state := filepath.Join(home, "other")
	writeFile(t, filepath.Join(state, "sessions", "a.session.jsonl"), "history")
	for _, c := range []struct {
		args []string
		want int64
	}{
		{[]string{"sessions", "du", "--json"}, 0},
		{[]string{"sessions", "--json", "du"}, 0},
		{[]string{"sessions", "--state-dir", state, "du", "--json"}, 7},
		{[]string{"--state-dir", state, "sessions", "du", "--json"}, 7},
		{[]string{"sessions", "du", "--state-dir", state, "--json"}, 7},
	} {
		res := uahWith(t, env, "", c.args...)
		require.Equal(t, 0, res.code, res.stderr)
		var report session.DiskReport
		require.NoError(t, json.Unmarshal([]byte(res.stdout), &report), c.args)
		assert.Equal(t, c.want, report.Total.Total, c.args)
		assert.NotNil(t, report.Sessions)
		assert.NoDirExists(t, filepath.Join(home, ".uah"))
		assert.NoFileExists(t, filepath.Join(state, "uah.db"))
	}
	completion := uahWith(t, env, "", "sessions", "du", "--state-dir", state, "--session", "--generate-shell-completion")
	require.Equal(t, 0, completion.code, completion.stderr)
	assert.NoFileExists(t, filepath.Join(state, "uah.db"))
	assert.NoDirExists(t, filepath.Join(home, ".uah"))

	for _, args := range [][]string{
		{"sessions", "du", "junk"}, {"sessions", "--search", "word", "du"}, {"sessions", "du", "-C", "."},
		{"sessions", "du", "--session", "bad"}, {"-s", "bad", "sessions", "du"},
	} {
		res := uahWith(t, env, "", args...)
		assert.Equal(t, 2, res.code, args)
		assert.NoDirExists(t, filepath.Join(home, ".uah"))
	}
}

// A root flag must beat the environment for every sessions subcommand.
// Exercise the ordinary list, show, and removal preview in the same graph.
func TestSessionsStateDirBeforeCommand(t *testing.T) {
	t.Parallel()
	e, env := fakeEnv(t)
	const id = "3254e53e-71c3-4f89-88d5-51f896aec9bd"
	run := uahWith(t, env, "", "run", "--session-id", id, "-C", e.Workspace, "isolated run")
	require.Equal(t, 0, run.code, run.stderr)
	other := filepath.Join(t.TempDir(), "empty")
	env = append(env, "UAH_STATE_DIR="+other)
	for _, sub := range [][]string{{"--all", "--json"}, {"du", "--json"}, {"show", "--json", id}, {"rm", "--json", "--dry-run", id}} {
		res := uahWith(t, env, "", append([]string{"--state-dir", e.StateDir, "sessions"}, sub...)...)
		require.Equal(t, 0, res.code, res.stderr)
		assert.Contains(t, res.stdout, id)
		assert.NoDirExists(t, other)
	}
}
