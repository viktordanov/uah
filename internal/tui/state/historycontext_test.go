package state_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/store"
	"github.com/viktordanov/uah/internal/tui/state"
)

// Negative inputs are billed failures. A run may be interrupted after
// multiple successes. Its total is never a substitute for its last usage.
func meterRun(t *testing.T, root string, i int, status core.Status, inputs ...int64) string {
	t.Helper()
	id := fmt.Sprintf("run-%03d", i)
	start := t0.Add(time.Duration(i) * time.Minute)
	dir := filepath.Join(root, "runs", id)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	var lines strings.Builder
	stats := core.NewStatsCollector()
	for j, input := range inputs {
		at := start.Add(time.Duration(j+1) * time.Second)
		failure, output := "null", int64(3)
		if input < 0 {
			input, failure = -input, `{"Code":"retry","Message":"offline"}`
		} else if input == 0 {
			output = 0
		}
		line := fmt.Sprintf(`{"Sequence":%d,"RecordedAt":%q,"Kind":"model_response","Data":{"Response":{"Usage":{"InputTokens":%d,"OutputTokens":%d},"Failure":%s}}}`, j+1, at.Format(time.RFC3339Nano), input, output, failure)
		lines.WriteString(line + "\n")
		for _, e := range harness.NewDecoder().Decode([]byte(line)) {
			stats.Add(e)
		}
	}
	dto := stream.SummaryToDTO(core.Result{Request: core.Request{SessionID: "sess-1", RunID: id}, StartedAt: start, Status: status, Stats: stats.Stats()})
	if status == core.StatusRunning {
		dto.Stats = stream.StatsDTO{}
	}
	data, err := json.Marshal(dto)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), data, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, harness.EventsFile), []byte(lines.String()), 0o600))
	return dir
}

func TestPagedContextBeforeScrolling(t *testing.T) {
	root := t.TempDir()
	meterRun(t, root, 0, core.StatusOK, 21)
	meterRun(t, root, 1, core.StatusInterrupted, 6, 50, -800, 0)
	for i := 2; i < 66; i++ {
		switch i % 3 {
		case 0:
			meterRun(t, root, i, core.StatusFailed, -900)
		case 1:
			meterRun(t, root, i, core.StatusInterrupted)
		case 2:
			meterRun(t, root, i, core.StatusFailed, 0, -700)
		}
	}
	all, err := store.Load(t.Context(), root, "sess-1")
	require.NoError(t, err)
	eager, _ := apply(opened(), state.HistoryLoaded{SessionID: "sess-1", Runs: all})
	require.EqualValues(t, 53, eager.ContextUsed)
	page, err := store.Recent(t.Context(), root, "sess-1", 32)
	require.NoError(t, err)
	require.Len(t, page.Runs, 32)
	history := state.HistoryLoaded{SessionID: "sess-1", Runs: page.Runs, OlderRuns: page.Older.Len(), OlderStats: page.OlderStats}
	s, _ := apply(opened(), history)
	live, _ := apply(opened(), history, core.ModelResponded{At: t0, Usage: core.Tokens{InputTokens: 100}})
	cleared, _ := apply(opened(), history, engine.Compacted{Trigger: compaction.TriggerClear})
	for _, remaining := range []int{34, 2, 0} {
		require.Equal(t, remaining, s.OlderRuns)
		assert.Equal(t, eager.Totals, s.Totals)
		assert.Equal(t, eager.ContextUsed, s.ContextUsed, "before reading %d deferred runs", remaining)
		assert.EqualValues(t, 100, live.ContextUsed)
		assert.Zero(t, cleared.ContextUsed)
		if remaining == 0 {
			break
		}
		page, err = page.Older.Previous(t.Context(), 32)
		require.NoError(t, err)
		more := state.HistoryPrepended{Runs: page.Runs, Remaining: page.Older.Len(), OlderStats: page.OlderStats}
		s, _ = apply(s, more)
		live, _ = apply(live, more)
		cleared, _ = apply(cleared, more)
	}
}

func TestPagedContextAcrossResetsAndIncompleteRuns(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status core.Status
		reset  time.Duration
		want   int64
	}{
		{"failed after success", core.StatusFailed, 0, 73},
		{"running without final counts", core.StatusRunning, 0, 73},
		{"legacy summary without tokens", core.StatusOK, 0, 73},
		{"older reset before response", core.StatusOK, time.Second, 73},
		{"older reset tied with response", core.StatusOK, 2 * time.Second, 0},
		{"later deferred reset", core.StatusOK, time.Minute, 0},
		{"reset on newest page", core.StatusOK, 2 * time.Minute, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := meterRun(t, root, 0, tc.status, 10, 70, -900)
			if tc.name == "legacy summary without tokens" {
				old := fmt.Sprintf(`{"v":1,"session_id":"sess-1","run_id":"run-000","started_at":%q,"status":"ok","stats":{"model_responses":3}}`, t0.Format(time.RFC3339))
				require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), []byte(old), 0o600))
			}
			meterRun(t, root, 1, core.StatusFailed, -80)
			meterRun(t, root, 2, core.StatusFailed, -90)
			if tc.reset != 0 {
				logs := filepath.Join(root, "sessions")
				require.NoError(t, os.MkdirAll(logs, 0o700))
				require.NoError(t, compaction.OpenLog(logs, "sess-1").Append(compaction.Record{At: t0.Add(tc.reset), Trigger: compaction.TriggerClear, Covered: 1, Hash: "saved"}))
			}
			all, err := store.Load(t.Context(), root, "sess-1")
			require.NoError(t, err)
			eager, _ := apply(opened(), state.HistoryLoaded{SessionID: "sess-1", Runs: all})
			require.Equal(t, tc.want, eager.ContextUsed)
			page, err := store.Recent(t.Context(), root, "sess-1", 1)
			require.NoError(t, err)
			require.Len(t, page.Runs, 1)
			s, _ := apply(opened(), state.HistoryLoaded{SessionID: "sess-1", Runs: page.Runs, OlderRuns: page.Older.Len(), OlderStats: page.OlderStats})
			assert.Equal(t, eager.ContextUsed, s.ContextUsed)
			assert.Equal(t, eager.Totals, s.Totals)
		})
	}
}

func TestPagedContextMissingCandidateIsRetryable(t *testing.T) {
	root := t.TempDir()
	meterRun(t, root, 0, core.StatusOK, 100)
	dir := meterRun(t, root, 1, core.StatusInterrupted, 20, 50)
	meterRun(t, root, 2, core.StatusFailed, -90)
	events := filepath.Join(dir, harness.EventsFile)
	require.NoError(t, os.Rename(events, events+".away"))
	page, err := store.Recent(t.Context(), root, "sess-1", 1)
	require.NoError(t, err)
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: "sess-1", Runs: page.Runs, OlderRuns: page.Older.Len(), OlderStats: page.OlderStats})
	assert.Zero(t, s.ContextUsed, "do not guess from totals or older responses")
	_, err = page.Older.Previous(t.Context(), 1)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, os.Rename(events+".away", events))
	page, err = page.Older.Previous(t.Context(), 1)
	require.NoError(t, err)
	s, _ = apply(s, state.HistoryPrepended{Runs: page.Runs, Remaining: page.Older.Len(), OlderStats: page.OlderStats})
	assert.EqualValues(t, 53, s.ContextUsed)
}

func TestPagedContextSkipsConclusiveSummariesAndRefreshesRunningUsage(t *testing.T) {
	root := t.TempDir()
	meterRun(t, root, 0, core.StatusRunning, 50)
	empty := meterRun(t, root, 1, core.StatusInterrupted, 0)
	failed := meterRun(t, root, 2, core.StatusFailed, -80)
	meterRun(t, root, 3, core.StatusFailed, -90)
	for _, dir := range []string{empty, failed} {
		file := filepath.Join(dir, harness.EventsFile)
		require.NoError(t, os.Rename(file, file+".away"))
	}
	page, err := store.Recent(t.Context(), root, "sess-1", 1)
	require.NoError(t, err)
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: "sess-1", Runs: page.Runs, OlderRuns: page.Older.Len(), OlderStats: page.OlderStats})
	require.EqualValues(t, 53, s.ContextUsed)
	for _, dir := range []string{empty, failed} {
		file := filepath.Join(dir, harness.EventsFile)
		require.NoError(t, os.Rename(file+".away", file))
	}
	meterRun(t, root, 0, core.StatusOK, 50, 100)
	page, err = page.Older.Previous(t.Context(), 0)
	require.NoError(t, err)
	s, _ = apply(s, state.HistoryPrepended{Runs: page.Runs})
	assert.EqualValues(t, 103, s.ContextUsed, "provisional usage yields to the final run")
}
