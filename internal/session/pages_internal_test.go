package session

import (
	"bytes"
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
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/sessionfile"
)

// The earliest page can hold only an empty failed run. The first actual
// sequence lives on the next page, which was read first.
func TestRecentRunsPreservesImportedHistoryAndForkBoundaries(t *testing.T) {
	for _, tc := range []struct {
		id    string
		kinds []string
		want  []string
	}{
		{"import", []string{"msg", "msg", "msg", "msg"}, []string{"message 1", "message 2", "message 3"}},
		{"fork", []string{"msg", "fork", "msg", "msg"}, []string{"message 3"}},
		{SubagentIDPrefix + "child", []string{"msg", "msg", "msg", "msg"}, nil},
		{"legacy-child", []string{"msg", "msg", "msg", "msg"}, nil},
	} {
		t.Run(tc.id, func(t *testing.T) {
			state := t.TempDir()
			sessionFile(t, state, tc.id, tc.kinds...)
			if tc.id == "legacy-child" {
				path := sidecarPath(filepath.Join(state, "sessions"), tc.id)
				require.NoError(t, os.WriteFile(path, []byte(`{"parent":"parent-id"}`), 0o600))
			}
			var dirs []string
			for i := range 2 {
				dir := runFrom(t, 4).Record.Dir
				dirs = append(dirs, dir)
				summary, err := json.Marshal(stream.SummaryDTO{RunID: fmt.Sprintf("run-%d", i), SessionID: tc.id, StartedAt: time.Unix(int64(i)+1, 0)})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), summary, 0o600))
				if i == 0 {
					require.NoError(t, os.WriteFile(filepath.Join(dir, harness.EventsFile), nil, 0o600))
				}
			}
			all, err := LoadRuns(state, tc.id, dirs)
			require.NoError(t, err)
			page, err := RecentRuns(t.Context(), state, tc.id, dirs, 1)
			require.NoError(t, err)
			require.Len(t, page.Runs, 1)
			require.NotNil(t, page.Older)
			assert.Equal(t, tc.want != nil, page.OlderStats.Prior)
			first, err := page.Older.Previous(t.Context(), 1)
			require.NoError(t, err)
			require.Nil(t, first.Older)
			require.Equal(t, all, append(first.Runs, page.Runs...))
			if tc.want == nil {
				assert.False(t, first.Runs[0].IsPrior())
			} else {
				require.True(t, first.Runs[0].IsPrior())
				assert.Equal(t, tc.want, messages(first.Runs[0]))
			}
		})
	}
}

func TestRecentRunsSnapshotEventlessHistory(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"absent", "empty", "imported", "partial"} {
		t.Run(name, func(t *testing.T) {
			state := t.TempDir()
			const id = "eventless"
			var dirs []string
			for i := range 3 {
				dir := t.TempDir()
				dirs = append(dirs, dir)
				summary, err := json.Marshal(stream.SummaryDTO{RunID: fmt.Sprintf("run-%d", i), SessionID: id, StartedAt: time.Unix(int64(i)+1, 0)})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), summary, 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, harness.EventsFile), nil, 0o600))
			}
			path := filepath.Join(state, "sessions", id+sessionFileSuffix)
			var want []string
			switch name {
			case "empty":
				sessionFile(t, state, id)
			case "imported", "partial":
				sessionFile(t, state, id, "msg")
				want = []string{"message 1"}
			}
			appendToLog := func(text string) {
				t.Helper()
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
				require.NoError(t, err)
				_, err = f.WriteString(text)
				require.NoError(t, err)
				require.NoError(t, f.Close())
			}
			const late = `{"type":"item","data":{"Item":{"Sequence":2,"RecordedAt":"2025-03-01T10:00:02Z","Kind":"input","Data":{"ID":"live","Kind":"external","Payload":"new after resume"}}}}`
			if name == "partial" {
				appendToLog(late) // an item is committed only by its newline
			}
			page, err := RecentRuns(t.Context(), state, id, dirs, 1)
			require.NoError(t, err)
			require.Equal(t, 2, page.Older.Len())
			assert.Equal(t, len(want) > 0, page.OlderStats.Prior)
			switch name {
			case "absent":
				sessionFile(t, state, id, "msg")
			case "partial":
				appendToLog("\n")
			default:
				appendToLog(late + "\n")
			}
			for _, count := range []int{1, 0} {
				read := page
				for read.Older != nil {
					read, err = read.Older.Previous(t.Context(), count)
					require.NoError(t, err)
				}
				var got []string
				for _, run := range read.Runs {
					if run.IsPrior() {
						got = append(got, messages(run)...)
					}
				}
				assert.Equal(t, want, got, "page size %d", count)
			}
		})
	}
}

func TestRecentRunsPreservesCompactionsAcrossUnreadableOldestPages(t *testing.T) {
	for _, name := range []string{"absent", "imported", "fork", "empty"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			const id = "partial"
			require.NoError(t, os.MkdirAll(filepath.Join(root, "sessions"), 0o700))
			switch name {
			case "imported":
				sessionFile(t, root, id, "msg", "msg")
			case "fork":
				sessionFile(t, root, id, "msg", "fork")
			case "empty":
				sessionFile(t, root, id)
			}
			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			var dirs []string
			for i := range 7 {
				dir := runFrom(t, 3).Record.Dir
				dirs = append(dirs, dir)
				data := []byte("{")
				if i >= 4 {
					var err error
					data, err = json.Marshal(stream.SummaryDTO{RunID: fmt.Sprint(i), SessionID: id, StartedAt: start.Add(time.Duration(i) * time.Hour)})
					require.NoError(t, err)
				}
				require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), data, 0o600))
			}
			log := compaction.OpenLog(filepath.Join(root, "sessions"), id)
			for i, h := range []int{-1, 2, 4, 6} {
				require.NoError(t, log.Append(compaction.Record{At: start.Add(time.Duration(h) * time.Hour), Trigger: compaction.TriggerClear, Covered: i + 1, Hash: "snapshot", Summary: fmt.Sprint(i)}))
			}
			full, err := LoadRuns(root, id, dirs)
			require.NoError(t, err)
			require.Equal(t, name == "imported", full[0].IsPrior())
			for _, size := range []int{1, 2, 3} {
				page, err := RecentRuns(t.Context(), root, id, dirs, size)
				require.NoError(t, err)
				got := page.Runs
				for page.Older != nil {
					page, err = page.Older.Previous(t.Context(), size)
					require.NoError(t, err)
					got = append(page.Runs, got...)
				}
				require.Equal(t, full, got, "page size %d", size)
			}
		})
	}
}

func TestRecentRunsReservesSummaryWithoutReadingEarlierEvents(t *testing.T) {
	root := t.TempDir()
	const id = "snapshot"
	sessionFile(t, root, id)
	var dirs []string
	for i := range 2 {
		dir := runFrom(t, 1).Record.Dir
		dirs = append(dirs, dir)
		data, err := json.Marshal(stream.SummaryDTO{RunID: fmt.Sprint(i), SessionID: id, StartedAt: time.Unix(int64(i)+5, 0)})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), data, 0o600))
	}
	log := compaction.OpenLog(filepath.Join(root, "sessions"), id)
	require.NoError(t, log.Append(compaction.Record{At: time.Unix(1, 0), Covered: 1, Trigger: compaction.TriggerClear, Hash: "snapshot"}))
	full, err := LoadRuns(root, id, dirs)
	require.NoError(t, err)
	events := filepath.Join(dirs[0], harness.EventsFile)
	require.NoError(t, os.Rename(events, events+".away"))
	page, err := RecentRuns(t.Context(), root, id, dirs, 1)
	require.NoError(t, err)
	require.Equal(t, 1, page.Older.Len())
	// Never read a different session's events under the reserved row.
	summary := filepath.Join(dirs[0], harness.SummaryFile)
	replaced, err := json.Marshal(stream.SummaryDTO{RunID: "0", SessionID: "unrelated"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(summary, replaced, 0o600))
	_, err = page.Older.Previous(t.Context(), 1)
	require.ErrorContains(t, err, "changed during replay")
	// A partial rewrite after reserving the summary cannot lose its
	// compaction. Event failures remain retryable on the same cursor.
	require.NoError(t, os.WriteFile(summary, []byte("{"), 0o600))
	_, err = page.Older.Previous(t.Context(), 1)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, os.Rename(events+".away", events))
	first, err := page.Older.Previous(t.Context(), 1)
	require.NoError(t, err)
	require.Equal(t, full, append(first.Runs, page.Runs...))
}

func TestHistoryContextProbeBounds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, harness.EventsFile)
	line := []byte(`{"Kind":"model_\u0072esponse","Data":{"Response":{"Usage":{"InputTokens":51}}}}` + "\n")
	require.NoError(t, os.WriteFile(path, line, 0o600))
	buf := make([]byte, 64<<10)
	got, ok := runContext(t.Context(), buf, dir, nil)
	require.True(t, ok)
	require.EqualValues(t, 51, got)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, ok = runContext(ctx, buf, dir, nil)
	require.False(t, ok)

	// A sparse oversized record after the success invalidates a hint.
	// A partial probe cannot certify that this was the latest response.
	require.NoError(t, os.Truncate(path, int64(len(line))+diskRecordLimit+1))
	got, ok = runContext(t.Context(), buf, dir, nil)
	assert.False(t, ok)
	assert.Zero(t, got)
}

// Missing or inconclusive startup evidence must not turn a later
// sequence into the boundary, or prevent replay when the page arrives.
func TestRecentRunsBoundsDeferredPriorProbe(t *testing.T) {
	for _, which := range []string{"malformed", "unterminated", "oversized event", "oversized summary", "oversized sidecar", "oversized journal"} {
		t.Run(which, func(t *testing.T) {
			root, ctx := t.TempDir(), t.Context()
			const id = "bounded"
			sessionFile(t, root, id, "msg", "msg", "msg")
			dirs := []string{runFrom(t, 3).Record.Dir, runFrom(t, 4).Record.Dir}
			for i, dir := range dirs {
				data, err := json.Marshal(stream.SummaryDTO{RunID: fmt.Sprint(i), SessionID: id, StartedAt: time.Unix(int64(i)+5, 0)})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), data, 0o600))
			}
			path := filepath.Join(dirs[0], harness.EventsFile)
			switch which {
			case "oversized summary":
				path = filepath.Join(dirs[0], harness.SummaryFile)
			case "oversized sidecar":
				path = sidecarPath(filepath.Join(root, "sessions"), id)
				require.NoError(t, os.WriteFile(path, []byte("{}"), 0o600))
			case "oversized journal":
				path = filepath.Join(root, "sessions", id+sessionFileSuffix)
			}
			original, err := os.ReadFile(path)
			require.NoError(t, err)
			switch which {
			case "malformed":
				require.NoError(t, os.WriteFile(path, []byte("{\n"), 0o600))
			case "unterminated":
				require.NoError(t, os.Truncate(path, 0))
				require.NoError(t, os.Truncate(path, diskRecordLimit+1))
			default:
				require.NoError(t, os.WriteFile(path, append(bytes.Repeat([]byte(" "), diskRecordLimit+1), original...), 0o600))
			}
			page, err := RecentRuns(ctx, root, id, dirs, 1)
			require.NoError(t, err)
			require.Equal(t, 1, page.Older.Len())
			assert.False(t, page.OlderStats.Prior, "a partial probe cannot certify converted history")
			require.NoError(t, os.WriteFile(path, original, 0o600))
			older, err := page.Older.Previous(ctx, 1)
			require.NoError(t, err)
			require.Len(t, older.Runs, 2)
			assert.Equal(t, []string{"message 1", "message 2"}, messages(older.Runs[0]))
		})
	}
}

func TestFirstSequenceProbeAndReplay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, harness.EventsFile)
	const line = `{"Sequence":3}`
	require.NoError(t, os.WriteFile(path, []byte(line+"\n"), 0o600))
	_, ok := firstSequence(t.Context(), dir, int64(len(line)))
	assert.False(t, ok, "the probe needs the whole committed line")
	seq, ok := firstSequence(t.Context(), dir, int64(len(line)+1))
	require.True(t, ok)
	assert.EqualValues(t, 3, seq)
	require.NoError(t, os.WriteFile(path, []byte(line), 0o600))
	_, ok = firstSequence(t.Context(), dir, diskRecordLimit)
	assert.False(t, ok, "a partially written line cannot establish a startup boundary")
	seq, ok = firstSequence(t.Context(), dir, 0)
	require.True(t, ok, "ordinary replay keeps its legacy behavior")
	assert.EqualValues(t, 3, seq)
}

// Trigger cancellation at successive points in a synchronous replay,
// without relying on elapsed time or a race with a worker goroutine.
type cancelReplay struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *cancelReplay) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.cancel()
	}

	return c.Context.Err()
}

func TestRecentRunsCancelImport(t *testing.T) {
	root := t.TempDir()
	const count = 48
	sessionFile(t, root, "import", make([]string, count)...)
	path := filepath.Join(root, "sessions", "import"+sessionFileSuffix)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	// Multiple buffer fills, then separate conversion and decode passes.
	data = bytes.ReplaceAll(data, []byte("message "), bytes.Repeat([]byte("m"), 8192))
	require.NoError(t, os.WriteFile(path, data, 0o600))
	cursor := HistoryCursor{stateDir: root, id: "import", priorBytes: int64(len(data))}
	for _, checks := range []int{3, count / 2, count + count/2, 2*count + count/2} {
		ctx, cancel := context.WithCancel(t.Context())
		trigger := &cancelReplay{ctx, cancel, checks}
		page, err := cursor.Previous(trigger, 0)
		cancel()
		assert.ErrorIs(t, err, context.Canceled, "check %d", checks)
		assert.Zero(t, len(page.Runs), "check %d", checks)
		assert.GreaterOrEqual(t, trigger.remaining, -1, "stop at cancellation, allowing the caller to surface ctx.Err()")
	}
	page, err := cursor.Previous(t.Context(), 0)
	require.NoError(t, err)
	require.Len(t, page.Runs, 1)
	assert.Len(t, messages(page.Runs[0]), count)
}

func TestRecentRunsCancelImportMidRecord(t *testing.T) {
	// Even an unterminated record spanning many read buffers must yield
	// to cancellation before the item decoder has anything to visit.
	src := bytes.NewReader(bytes.Repeat([]byte("x"), 1<<20))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	trigger := &cancelReplay{ctx, cancel, 2}
	_, _, err := sessionfile.ReadFrom(replayReader{trigger, src}, sessionfile.BeforeFirst, 0)
	require.ErrorIs(t, err, context.Canceled)
	assert.Positive(t, src.Len(), "the unread suffix must stay on disk")
}

func TestRecentRunsZeroStart(t *testing.T) {
	root := t.TempDir()
	const id = "zero"
	sessionFile(t, root, id)
	later := time.Unix(100, 0).UTC()
	var dirs []string
	for i, start := range []time.Time{{}, {}, {}, {}, later, later} {
		dir := runFrom(t, 1).Record.Dir
		dirs = append(dirs, dir)
		data, err := json.Marshal(stream.SummaryDTO{RunID: fmt.Sprint(i), SessionID: id, StartedAt: start})
		require.NoError(t, err)
		switch i {
		case 1:
			data = []byte("{")
		case 3:
			data = []byte(`{"run_id":"3","session_id":"zero"}`)
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), data, 0o600))
	}
	log := compaction.OpenLog(filepath.Join(root, "sessions"), id)
	for i, at := range []time.Time{{}, later.Add(-time.Second), later, later.Add(time.Second)} {
		require.NoError(t, log.Append(compaction.Record{At: at, Covered: i + 1, Hash: "snapshot", Trigger: compaction.TriggerClear, Summary: fmt.Sprint(i)}))
	}
	check := func(t *testing.T) {
		t.Helper()
		full, err := LoadRuns(root, id, dirs)
		require.NoError(t, err)
		require.Len(t, full, 5)
		for _, size := range []int{1, 2, 3} {
			last, err := RecentRuns(t.Context(), root, id, dirs, size)
			require.NoError(t, err)
			for _, step := range []int{size, 0} {
				got := last.Runs
				for cursor := last.Older; cursor != nil; {
					page, err := cursor.Previous(t.Context(), step)
					require.NoError(t, err)
					got = append(page.Runs, got...)
					cursor = page.Older
				}
				require.Equal(t, full, got, "page size %d then %d", size, step)
			}
		}
	}
	t.Run("tied", check)
	t.Run("summary lost start after indexing", func(t *testing.T) {
		path := filepath.Join(dirs[5], harness.SummaryFile)
		require.NoError(t, os.WriteFile(path, []byte(`{"run_id":"5","session_id":"zero"}`), 0o600))
		check(t)
	})
}

func TestRecentRunsZeroReset(t *testing.T) {
	root := t.TempDir()
	const id = "zero"
	sessionFile(t, root, id)
	var dirs []string
	for i, start := range []time.Time{{}, time.Unix(10, 0)} {
		dir := t.TempDir()
		dirs = append(dirs, dir)
		data, err := json.Marshal(stream.SummaryDTO{RunID: fmt.Sprint(i), SessionID: id, StartedAt: start})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), data, 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, harness.EventsFile), nil, 0o600))
	}
	line := []byte(`{"Kind":"model_response","Data":{"Response":{"Usage":{"InputTokens":51}}}}` + "\n")
	require.NoError(t, os.WriteFile(filepath.Join(dirs[0], harness.EventsFile), line, 0o600))
	hint := func() int64 {
		t.Helper()
		page, err := RecentRuns(t.Context(), root, id, dirs, 1)
		require.NoError(t, err)
		require.NoError(t, page.IndexStats(t.Context(), func(int) core.Stats { return core.Stats{} }))
		return page.OlderStats.ContextHint
	}
	require.EqualValues(t, 51, hint())
	log := compaction.OpenLog(filepath.Join(root, "sessions"), id)
	require.NoError(t, log.Append(compaction.Record{Covered: 1, Hash: "snapshot", Trigger: compaction.TriggerClear}))
	require.Zero(t, hint(), "a reset follows events with the same timestamp")
}
