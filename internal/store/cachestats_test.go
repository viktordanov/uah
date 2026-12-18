package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"
	uaharness "github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"
	"github.com/viktordanov/uah-core/run/testing/fixtures"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/store"
	"github.com/viktordanov/uah/internal/usage/cachestats"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// longSession writes one session of runs runs, each a copy of a run the
// fake runner wrote from a large output of turns turns (a model response
// with usage, three commands with their output, and a message per turn),
// a minute apart from fixtures.T0. It returns the state directory and
// the run directories in start order.
func longSession(tb testing.TB, runs, turns int) (string, []string) {
	tb.Helper()
	env := harnesstest.NewEnv(tb)
	output := filepath.Join(tb.TempDir(), "large.jsonl")
	require.NoError(tb, os.WriteFile(output, fixtures.LargeRunnerOutput(turns), 0o600))
	tb.Setenv("FAKERUNNER_FIXTURE", output)
	h := uaharness.New(uaharness.Config{RunnerPath: harnesstest.FakeRunner(tb), StateDir: env.StateDir, Getenv: env.Getenv})
	res, err := h.Run(context.Background(), core.Request{
		SessionID: loaded, Messages: []core.UserInput{{Text: "a question"}},
		Provider: "openai-codex", Model: "gpt-6-sol", Effort: "high", Workspace: env.Workspace,
	}, func(core.Event) {})
	require.NoError(tb, err)
	template := h.RunDir(res.Request.RunID)
	files := map[string][]byte{}
	for _, name := range []string{uaharness.SummaryFile, uaharness.RequestFile, uaharness.EventsFile} {
		data, err := os.ReadFile(filepath.Join(template, name))
		require.NoError(tb, err)
		files[name] = data
	}
	require.NoError(tb, os.RemoveAll(template))
	var summary stream.SummaryDTO
	require.NoError(tb, json.Unmarshal(files[uaharness.SummaryFile], &summary))
	var dirs []string
	for i := range runs {
		runID := fmt.Sprintf("run-%06d", i)
		dir := filepath.Join(env.StateDir, "runs", runID)
		require.NoError(tb, os.MkdirAll(dir, 0o700))
		summary.RunID, summary.SessionID, summary.StartedAt = runID, loaded, fixtures.T0.Add(time.Duration(i)*time.Minute)
		data, err := json.Marshal(summary)
		require.NoError(tb, err)
		require.NoError(tb, os.WriteFile(filepath.Join(dir, uaharness.SummaryFile), data, 0o600))
		require.NoError(tb, os.WriteFile(filepath.Join(dir, uaharness.RequestFile), files[uaharness.RequestFile], 0o600))
		require.NoError(tb, os.WriteFile(filepath.Join(dir, uaharness.EventsFile), files[uaharness.EventsFile], 0o600))
		dirs = append(dirs, dir)
	}

	return env.StateDir, dirs
}

// loadedCacheStats is the accounting as the TUI read it before
// store.CacheStats: every run loaded whole.
func loadedCacheStats(t *testing.T, stateDir string) []cachestats.Attributed {
	t.Helper()
	runs, err := store.Load(context.Background(), stateDir, loaded)
	require.NoError(t, err)

	return cachestats.Attribute(session.CacheRequests(runs), cachestats.TTL)
}

// TestCacheStatsMatchesALoad: the accounting the reader keeps between
// asks is the accounting of the whole session loaded, the first time and
// again; with a compaction and a rewind placed among a run's events; and
// after a run's events, its stderr.log, or the session's runs change.
func TestCacheStatsMatchesALoad(t *testing.T) {
	stateDir, dirs := longSession(t, 6, 3)
	sessions := filepath.Join(stateDir, "sessions")
	require.NoError(t, os.MkdirAll(sessions, 0o700))
	require.NoError(t, compaction.OpenLog(sessions, loaded).Append(compaction.Record{
		At: fixtures.T0.Add(2*time.Minute + time.Second), Covered: 3, Summary: "what happened", Trigger: "auto",
	}))
	require.NoError(t, compaction.OpenRewinds(sessions, loaded).Append(compaction.Rewind{
		At: fixtures.T0.Add(4*time.Minute + time.Second), MessageID: "in-0-prompt", From: 3, To: 9,
	}))
	var r session.CacheReader
	check := func(what string) {
		t.Helper()
		want := loadedCacheStats(t, stateDir)
		require.NotEmpty(t, want)
		got, err := store.CacheStats(context.Background(), stateDir, loaded, &r)
		require.NoError(t, err)
		assert.Equal(t, want, got, what)
	}
	check("the first time")
	check("again, from what the reader kept")

	// The last run goes on: its events grow by another turn's.
	events := filepath.Join(dirs[len(dirs)-1], uaharness.EventsFile)
	more := fixtures.LargeRunnerOutput(4)
	data, err := os.ReadFile(events)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(events, append(data, more[len(more)/2:]...), 0o600))
	check("after a run's events grow")

	// A run's attempt lines name another effort.
	line := fmt.Sprintf(`{"diag":"model_attempt","at":%q,"kind":"turn","effort":"low","result":"ok"}`+"\n", fixtures.T0.Format(time.RFC3339Nano))
	require.NoError(t, os.WriteFile(filepath.Join(dirs[1], uaharness.StderrFile), []byte(line), 0o600))
	check("after a run's stderr.log changes")

	// A run leaves the session.
	require.NoError(t, os.RemoveAll(dirs[2]))
	check("after a run is gone")
}

// BenchmarkCacheStats is /status's prompt cache accounting of a session
// of 100 runs of 10 turns: every run loaded whole (load), or by a reader
// that read them before (kept), as each /status after the first reads
// them.
func BenchmarkCacheStats(b *testing.B) {
	stateDir, _ := longSession(b, 100, 10)
	_, err := store.List(context.Background(), stateDir) // build the index
	require.NoError(b, err)
	b.Run("load", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			runs, err := store.Load(context.Background(), stateDir, loaded)
			if err != nil {
				b.Fatal(err)
			}
			cachestats.Attribute(session.CacheRequests(runs), cachestats.TTL)
		}
	})
	b.Run("kept", func(b *testing.B) {
		var r session.CacheReader
		_, err := store.CacheStats(context.Background(), stateDir, loaded, &r)
		require.NoError(b, err)
		b.ReportAllocs()
		for b.Loop() {
			if _, err := store.CacheStats(context.Background(), stateDir, loaded, &r); err != nil {
				b.Fatal(err)
			}
		}
	})
}
