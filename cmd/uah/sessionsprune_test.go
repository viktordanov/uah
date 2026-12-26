package main_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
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
	assert.Contains(t, plain.stdout, "PRUNE   Preview")
	assert.Contains(t, plain.stdout, "--details")
	assert.NotContains(t, plain.stdout, id)
	assert.NotContains(t, plain.stdout, "ACTION")
	details := uahWith(t, env, "", "sessions", "prune", "--caches", "--details", "--dry-run")
	require.Equal(t, 0, details.code, details.stderr)
	assert.Contains(t, details.stdout, "too recent")
	assert.Contains(t, details.stdout, "legacy cache, inspect manually")
	assert.Contains(t, details.stdout, id)
	checkPruneDisplay(t, env, "--caches", "--budget", "0")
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
	bare := uahWith(t, env, "", "sessions", "prune")
	require.Equal(t, 2, bare.code)
	assert.Empty(t, bare.stdout)
	filtered := uahWith(t, env, "", "sessions", "prune", "--scratch", "-C", ".")
	assert.Equal(t, 2, filtered.code)
	assert.Contains(t, filtered.stderr, "all sessions")
	assert.NotContains(t, filtered.stderr, "Choose one target")
	for _, want := range []string{"PRUNE", "--caches", "--scratch", "--usage-items", "--details", "--dry-run"} {
		assert.Contains(t, bare.stderr, want)
	}
	for _, args := range [][]string{
		{"sessions", "prune", "--caches", "--older-than", "14d", "--dry-run"},
		{"sessions", "--state-dir", state, "prune", "--caches", "--delete", "--budget", "1G"},
		{"sessions", "prune", "--state-dir", state, "--caches", "--budget", "512MiB", "--older-than", "48h"},
		{"sessions", "prune", "--scratch", "--details"},
		{"sessions", "prune", "--caches", "--details"},
		{"sessions", "prune", "--scratch"},
		{"sessions", "prune", "--usage-items"},
		{"sessions", "--json", "prune", "--usage-items", "--delete", "--older-than", "1h"},
		{"sessions", "prune", "--scratch", "--older-than", "30d", "--delete", "--json"},
	} {
		res := uahWith(t, env, "", args...)
		assert.Equal(t, 0, res.code, res.stderr)
	}
	for _, args := range [][]string{
		{"sessions", "prune", "--delete"},
		{"sessions", "prune", "--details"},
		{"sessions", "prune", "--caches", "--scratch"},
		{"sessions", "prune", "--caches", "--usage-items"},
		{"sessions", "prune", "--scratch", "--usage-items"},
		{"sessions", "prune", "--usage-items", "--budget", "1G"},
		{"sessions", "prune", "--usage-items", "--older-than", "0d"},
		{"sessions", "prune", "--usage-items", "--delete", "--dry-run=false"},
		{"sessions", "prune", "--usage-items", "--delete", "-C", "."},
		{"sessions", "prune", "--scratch", "--budget", "1G"},
		{"sessions", "prune", "--scratch", "--delete", "--dry-run"},
		{"sessions", "prune", "--scratch", "--older-than", "0d"},
		{"sessions", "prune", "--scratch", "--delete", "-C", "."},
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

// TestSessionsPruneScratch runs a session whose command leaves files in its
// $TMPDIR and the managed Go cache, and empties the scratch once the
// session has been idle long enough: the cache, the session, and the
// directory itself stay, and the session resumes.
func TestSessionsPruneScratch(t *testing.T) {
	t.Parallel()
	const id = "5f0c1d2e-3a4b-4c5d-8e6f-7a8b9c0d1e2f"
	const command = `mkdir -p "$TMPDIR/build" && printf hello > "$TMPDIR/build/app" && mkdir -p "$UAH_GO_CACHE" && printf abc > "$UAH_GO_CACHE/entry"`
	llm := fakellm.New(t, fakellm.Reply{Commands: []string{command}}, fakellm.Reply{Text: "answer"}, fakellm.Reply{Text: "resumed"}, fakellm.Reply{Text: "again"})
	e, env := modelEnv(t, llm)
	p := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: e.Workspace}
	if _, err := p.Wrap([]string{"/bin/sh"}); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	run := uahWith(t, env, "", "run", "-q", "--session-id", id, "-C", e.Workspace, "first")
	require.Equal(t, 0, run.code, run.stderr)
	sessions := filepath.Join(e.StateDir, "sessions")
	temp := session.TempDir(sessions, id)
	app := filepath.Join(temp, "build", "app")
	require.FileExists(t, app)

	recent := uahWith(t, env, "", "sessions", "prune", "--scratch")
	require.Equal(t, 0, recent.code, recent.stderr)
	assert.Contains(t, recent.stdout, "Nothing to reclaim in session scratch")
	assert.Contains(t, recent.stdout, "--details")
	assert.NotContains(t, recent.stdout, id)
	details := uahWith(t, env, "", "sessions", "prune", "--scratch", "--details")
	require.Equal(t, 0, details.code, details.stderr)
	assert.Contains(t, details.stdout, "too recent")
	assert.Contains(t, details.stdout, id)
	time.Sleep(1100 * time.Millisecond)
	preview := uahWith(t, env, "", "sessions", "prune", "--scratch", "--older-than", "1s", "--json")
	require.Equal(t, 0, preview.code, preview.stderr)
	var out session.ScratchPrune
	require.NoError(t, json.Unmarshal([]byte(preview.stdout), &out))
	assert.True(t, out.DryRun)
	assert.Equal(t, int64(5), out.Selected, preview.stdout)
	require.FileExists(t, app)

	checkPruneDisplay(t, env, "--scratch", "--older-than", "1s")
	require.FileExists(t, app)
	deleted := uahWith(t, env, "", "sessions", "prune", "--scratch", "--older-than", "1s", "--delete")
	require.Equal(t, 0, deleted.code, deleted.stderr)
	assert.Contains(t, deleted.stdout, "PRUNE")
	assert.NotContains(t, deleted.stdout, id)
	assert.NotContains(t, deleted.stdout, "--delete")
	assert.Contains(t, deleted.stdout, "Deleted 5 B")
	assert.NoFileExists(t, app)
	assert.NoDirExists(t, filepath.Join(temp, "build"))
	assert.DirExists(t, temp)
	assert.FileExists(t, filepath.Join(session.GoCachePath(temp), "entry"), "the managed cache is --caches's")
	resumed := uahWith(t, env, "", "run", "-q", "--session", id, "second")
	require.Equal(t, 0, resumed.code, resumed.stderr)
	assert.Contains(t, resumed.stdout, "resumed")
	again := uahWith(t, env, "", "run", "-q", "--session", id, "third")
	require.Equal(t, 0, again.code, again.stderr)
	reqs := llm.Requests()
	require.Len(t, reqs, 4)
	note := "this session's $TMPDIR was emptied on " + time.Now().Format(time.DateOnly)
	for i, want := range []int{0, 0, 1, 1} {
		assert.Equal(t, want, countContaining(reqs[i], note), "request %d: the agent reads the note once, with the first message after the prune", i)
	}
}

// countContaining counts the request's user and developer messages that contain s.
func countContaining(req fakellm.Request, s string) int {
	n := 0
	for _, text := range slices.Concat(req.UserTexts, req.DeveloperTexts) {
		if strings.Contains(text, s) {
			n++
		}
	}

	return n
}

// Seed the old wire shape after recording a real run. This also covers
// using a newer uah-core that has already stopped writing the map.
func TestSessionsPruneUsageItems(t *testing.T) {
	t.Parallel()
	const id = "11b0a1df-3a4b-4c5d-8e6f-7a8b9c0d1e2f"
	e, env := fakeEnv(t, fakellm.Reply{Text: "answer"}, fakellm.Reply{Text: "resumed"})
	run := func(args ...string) string {
		t.Helper()
		r := uahWith(t, env, "", args...)
		require.Equal(t, 0, r.code, r.stderr)
		return r.stdout
	}
	run("exec", "-q", "--session-id", id, "-C", e.Workspace, "first")
	logs, err := filepath.Glob(filepath.Join(e.StateDir, "runs", "*", "events.jsonl"))
	require.NoError(t, err)
	require.Len(t, logs, 1)
	logs = append(logs, filepath.Join(e.StateDir, "sessions", id+".session.jsonl"))
	read := func(p string) []byte { t.Helper(); b, err := os.ReadFile(p); require.NoError(t, err); return b }
	old := make(map[string][]byte)
	const extras = `"items":{"msg":{"input_tokens":42}},`
	const attribution = `"attribution":{` + extras + `"request_fields":{"tools":{"input_tokens":7}}},`
	for _, p := range logs {
		const start = `"Raw":{"input_tokens":`
		b := read(p)
		require.Equal(t, 1, bytes.Count(b, []byte(start)), filepath.Base(p))
		old[p] = bytes.Replace(b, []byte(start), []byte(`"Raw":{`+attribution+`"input_tokens":`), 1)
		require.NoError(t, os.WriteFile(p, old[p], 0600))
	}
	stats := run("stats", "--json")
	preview := run("sessions", "prune", "--usage-items", "--bytes")
	require.Contains(t, preview, "Preview")
	require.Contains(t, preview, "1 session log")
	require.Contains(t, preview, "1 run log")
	require.Contains(t, preview, "attribution.items")
	require.Contains(t, preview, "token totals")
	require.Contains(t, preview, "--details")
	require.NotContains(t, preview, id)
	require.NotContains(t, preview, "[y/N]")
	require.NotContains(t, preview, "\x1b")
	// Exercise the real terminal writer. Color changes neither layout nor confirmation.
	colors := append(slices.Clone(env), "TERM=xterm-256color", "COLORTERM=truecolor", "CLICOLOR_FORCE=1", "NO_COLOR=")
	plain := append(slices.Clone(colors), "NO_COLOR=1")
	for _, flags := range [][]string{{"--dry-run", "--bytes"}, {"--details", "--dry-run"}, {"--json"}, {}} {
		bright := usageTerminal(t, colors, "n\n", flags...)
		muted := usageTerminal(t, plain, "n\n", flags...)
		require.NotContains(t, muted, "\x1b")
		require.Equal(t, muted, ansi.Strip(bright))
		if slices.Contains(flags, "--json") {
			require.NotContains(t, bright, "\x1b")
		} else {
			require.Contains(t, bright, "\x1b[")
		}
	}
	details := run("sessions", "prune", "--usage-items", "--details", "--dry-run")
	require.Contains(t, details, id+".session.jsonl")
	require.Contains(t, details, "events.jsonl")

	// Yes piped into a redirected command is not permission to write.
	piped := uahWith(t, env, "yes\n", "sessions", "prune", "--usage-items")
	require.Equal(t, 0, piped.code, piped.stderr)
	require.Contains(t, piped.stdout, "Preview")
	require.NotContains(t, piped.stdout, "[y/N]")
	for _, answer := range []string{"\n", "n\n", "yesterday\n", "\x04"} {
		screen := usageTerminal(t, env, answer)
		require.Contains(t, screen, "[y/N]")
		require.Contains(t, screen, "No changes")
		for _, p := range logs {
			require.Equal(t, old[p], read(p))
		}
	}
	declined := usageTerminal(t, env, "n\n", "--delete")
	require.Contains(t, declined, "[y/N]")
	require.Contains(t, declined, "No changes")
	for _, flags := range [][]string{{"--dry-run"}, {"--dry-run", "--details"}, {"--json"}, {"--older-than", "1d"}} {
		screen := usageTerminal(t, env, "yes\n", flags...)
		require.NotContains(t, screen, "[y/N]")
		for _, p := range logs {
			require.Equal(t, old[p], read(p))
		}
	}
	var report struct {
		DryRun   bool `json:"dry_run"`
		Selected int  `json:"selected_bytes"`
		Removed  int  `json:"removed_bytes"`
	}
	measure := func(args ...string) {
		t.Helper()
		output := run(append([]string{"sessions", "prune", "--usage-items", "--json"}, args...)...)
		require.NoError(t, json.Unmarshal([]byte(output), &report))
		t.Log(output)
	}
	measure("--dry-run")
	require.True(t, report.DryRun)
	require.Equal(t, 2*len(extras), report.Selected)
	require.Zero(t, report.Removed)
	measure("--older-than", "1d", "--delete")
	require.Zero(t, report.Removed)
	for _, p := range logs {
		require.Equal(t, old[p], read(p))
	}
	measure("--delete")
	require.False(t, report.DryRun)
	require.Equal(t, 2*len(extras), report.Removed)
	for _, p := range logs {
		require.Equal(t, bytes.Replace(old[p], []byte(extras), nil, 1), read(p))
	}
	measure("--delete")
	require.Zero(t, report.Selected)
	require.Zero(t, report.Removed)
	require.Equal(t, stats, run("stats", "--json"))
	for _, p := range logs {
		require.NoError(t, os.WriteFile(p, old[p], 0600))
	}
	screen := usageTerminal(t, env, "YES\n", "--bytes")
	require.Contains(t, screen, "[y/N]")
	require.Contains(t, screen, "Reclaimed")
	for _, p := range logs {
		require.Equal(t, bytes.Replace(old[p], []byte(extras), nil, 1), read(p))
	}
	noWork := usageTerminal(t, env, "yes\n")
	require.Contains(t, noWork, "Nothing to reclaim")
	require.NotContains(t, noWork, "[y/N]")
	require.Equal(t, stats, run("stats", "--json"))
	require.Contains(t, run("exec", "-q", "--session", id, "second"), "resumed")
}

func checkPruneDisplay(t *testing.T, env []string, flags ...string) {
	t.Helper()
	args := append([]string{"sessions", "prune"}, flags...)
	preview := uahWith(t, env, "", append(args, "--dry-run", "--bytes")...)
	require.Equal(t, 0, preview.code, preview.stderr)
	for _, want := range []string{"PRUNE   Preview", "bytes to reclaim", "--details", "Remove", "Keep", "--delete"} {
		assert.Contains(t, preview.stdout, want)
	}
	assert.NotContains(t, preview.stdout, "\x1b")
	assert.NotContains(t, preview.stdout, "PATH IN STATE")
	colors := append(slices.Clone(env), "TERM=xterm-256color", "COLORTERM=truecolor", "CLICOLOR_FORCE=1", "NO_COLOR=")
	plain := append(slices.Clone(colors), "NO_COLOR=1")
	for _, extra := range [][]string{{"--dry-run"}, {"--details", "--dry-run", "--bytes"}} {
		opts := append(slices.Clone(flags), extra...)
		bright := pruneTerminal(t, colors, "", opts...)
		muted := pruneTerminal(t, plain, "", opts...)
		assert.Contains(t, bright, "\x1b[")
		assert.NotContains(t, muted, "\x1b")
		assert.Equal(t, muted, ansi.Strip(bright))
		assert.NotContains(t, muted, "[y/N]")
	}
}

func usageTerminal(t *testing.T, env []string, answer string, flags ...string) string {
	t.Helper()
	return pruneTerminal(t, env, answer, append([]string{"--usage-items"}, flags...)...)
}

// Exercise both terminal descriptors on a private PTY. Keep the fixture
// small enough that the child can finish before the parent drains it.
func pruneTerminal(t *testing.T, env []string, answer string, flags ...string) string {
	t.Helper()
	master, slave, err := pty.Open()
	require.NoError(t, err)
	defer master.Close()
	defer slave.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, uahBin, append([]string{"sessions", "prune"}, flags...)...)
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, &stderr
	// Before the start: the terminal echoes the answer at once, so later it
	// could land anywhere in the output.
	_, err = master.WriteString(answer)
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	err = cmd.Wait()
	require.NoError(t, err, stderr.String())
	// Darwin may discard unread output on the last close. Mark the end
	// while both ends of the PTY are still open.
	_, err = slave.WriteString("\x00")
	require.NoError(t, err)
	out, err := bufio.NewReader(master).ReadString(0)
	require.NoError(t, err)
	return strings.TrimSuffix(out, "\x00")
}
