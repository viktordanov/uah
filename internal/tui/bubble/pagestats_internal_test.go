package bubble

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
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/store"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// Exercise the index, actual open command, reducer and two deferred pages.
// The oldest run has the peak parallelism. A running row has no final stats.
func TestPagedResumeKeepsAllSummaryStatistics(t *testing.T) {
	const id = "3f2a1b2c-0000-4000-8000-000000000178"
	root := t.TempDir()
	const complete = 2 * HistoryPageSize
	for i := range complete + 1 {
		run := fmt.Sprintf("run-%03d", i)
		dir := filepath.Join(root, "runs", run)
		require.NoError(t, os.MkdirAll(dir, 0o700))
		dto := stream.SummaryDTO{
			RunID: run, SessionID: id, StartedAt: time.Unix(int64(i), 0), Status: string(core.StatusOK),
			Stats: stream.StatsDTO{
				Turns: 2, ToolCalls: 3, MaxParallelTools: 2, ToolBusyMS: 100, ToolModelOverlapMS: 25,
				Tokens: stream.TokensDTO{Input: 11, Output: 3},
			},
		}
		switch i {
		case 0:
			dto.Stats.MaxParallelTools = 9
		case 1:
			dto.Status, dto.Stats.MaxParallelTools = string(core.StatusRunning), 999
		}
		data, err := json.Marshal(dto)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), data, 0o600))
		if i != 0 {
			require.NoError(t, os.WriteFile(filepath.Join(dir, harness.EventsFile), nil, 0o600))
		}
	}
	settings := session.Settings{Provider: "openai-codex", Model: "gpt-6-sol", Effort: "high", Workspace: root}
	sess, err := session.Open(t.Context(), harnesstest.RunnerEngine(harness.Config{StateDir: root}), session.Options{ID: id, Resumed: true, Settings: settings})
	require.NoError(t, err)
	var batches <-chan []core.Event
	defer func() {
		_ = sess.Close()
		if batches != nil {
			for range batches {
			}
		}
	}()
	m := New(t.Context(), Deps{OpenPaged: func(ctx context.Context, id string) (*session.Session, session.HistoryPage, error) {
		page, err := store.Recent(ctx, root, id, HistoryPageSize)

		return sess, page, err
	}})
	msg := m.open(id)()
	require.IsType(t, openedMsg{}, msg, "opening must not read the oldest missing events file")
	next, cmd := m.Update(msg)
	m = next.(Model)
	opened := cmd().(eventsMsg)
	batches = opened.batches
	pageUpdate(&m, opened)
	pageUpdate(&m, term.WindowSizeMsg{Width: 180, Height: 36})
	m.st.Details = true
	m.st, _ = state.Reduce(m.st, state.Submit{Text: "/status"})
	assert.Contains(t, m.View().Content, fmt.Sprintf("%d runs · %d turns · %d tool calls (max 9 parallel)", complete+1, 2*complete, 3*complete))
	require.Equal(t, HistoryPageSize+1, m.st.OlderRuns)
	require.NoError(t, os.WriteFile(filepath.Join(root, "runs", "run-000", harness.EventsFile), nil, 0o600))

	for _, remaining := range []int{HistoryPageSize + 1, 1, 0} {
		require.Equal(t, remaining, m.st.OlderRuns)
		assert.Contains(t, m.View().Content, fmt.Sprintf("%d tools (∥9) · overlap 25%%", 3*complete))
		got := m.st.Totals
		assert.Equal(t, complete+1, got.Runs)
		assert.Equal(t, 2*complete, got.Turns)
		assert.Equal(t, 3*complete, got.ToolCalls)
		assert.Equal(t, 9, got.MaxParallel)
		assert.Equal(t, 100*complete*time.Millisecond, got.ToolBusy)
		assert.Equal(t, 25*complete*time.Millisecond, got.Overlap)
		assert.Equal(t, core.Tokens{InputTokens: 11 * complete, OutputTokens: 3 * complete}, got.Tokens)
		if remaining == 0 {
			break
		}
		page, err := m.pages.older.Previous(t.Context(), HistoryPageSize)
		require.NoError(t, err)
		_, cancel := context.WithCancel(t.Context())
		m.pages.active = &pageRequest{cancel: cancel}
		pageUpdate(&m, olderMsg{gen: m.gen, request: m.pages.active, page: page})
	}
	// A new completed run still increments each cumulative counter once.
	m.st, _ = state.Reduce(m.st, core.RunStarted{RunID: "new"})
	m.st, _ = state.Reduce(m.st, core.RunFinished{Result: core.Result{
		Request: core.Request{RunID: "new"}, Status: core.StatusOK, Stats: core.Stats{Turns: 3, ToolCalls: 5, MaxParallelTools: 3},
	}})
	assert.Equal(t, 2*complete+3, m.st.Totals.Turns)
	assert.Equal(t, 3*complete+5, m.st.Totals.ToolCalls)
	assert.Equal(t, 9, m.st.Totals.MaxParallel)
}

// The index keeps an old row for a torn summary. Replacing a deferred
// page with its actual runs must also replace that page's peak and all
// additive counters, even if a run completed while the read was pending.
func TestPagedResumeReconcilesSkippedSummaries(t *testing.T) {
	const id = "3f2a1b2c-0000-4000-8000-000000000178"
	ctx, root := t.Context(), t.TempDir()
	for i, peak := range []int{9, 3, 2, 16, 2, 1} {
		run := fmt.Sprintf("run-%d", i)
		dir := filepath.Join(root, "runs", run)
		require.NoError(t, os.MkdirAll(dir, 0o700))
		dto := stream.SummaryDTO{
			RunID: run, SessionID: id, StartedAt: time.Unix(int64(i), 0), Status: string(core.StatusOK),
			Stats: stream.StatsDTO{
				Turns: peak, ToolCalls: peak * 2, MaxParallelTools: peak, ToolBusyMS: int64(peak * 100), ToolModelOverlapMS: int64(peak * 25),
				Tokens: stream.TokensDTO{Input: int64(peak * 10), Output: int64(peak), CachedInput: 1, CacheWriteInput: 2, Reasoning: 3},
			},
		}
		data, err := json.Marshal(dto)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), data, 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, harness.EventsFile), nil, 0o600))
	}
	idx, err := store.Open(ctx, root)
	require.NoError(t, err)
	require.NoError(t, idx.Close())
	breakSummary := func(run string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, "runs", run, harness.SummaryFile), []byte("{"), 0o600))
	}
	breakSummary("run-3")
	page, err := store.Recent(ctx, root, id, 2)
	require.NoError(t, err)
	require.Equal(t, 4, page.Older.Len())
	require.Equal(t, 16, page.OlderStats.MaxParallel)
	m := New(ctx, Deps{})
	m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: id, Runs: page.Runs, OlderRuns: page.Older.Len(), OlderStats: page.OlderStats})
	complete := func(s state.State) state.State {
		s, _ = state.Reduce(s, core.RunStarted{RunID: "live"})
		s, _ = state.Reduce(s, core.RunFinished{Result: core.Result{
			Request: core.Request{RunID: "live"}, Status: core.StatusOK, Stats: core.Stats{Turns: 5, ToolCalls: 8, MaxParallelTools: 7, Tokens: core.Tokens{OutputTokens: 19}},
		}})
		return s
	}
	for i, wantPeak := range []int{9, 7} {
		if i == 1 {
			breakSummary("run-0")
			breakSummary("run-1") // entire oldest page now unreadable
		}
		page, err = page.Older.Previous(ctx, 2)
		require.NoError(t, err)
		if i == 0 {
			m.st = complete(m.st)
		}
		_, cancel := context.WithCancel(ctx)
		m.pages.active = &pageRequest{cancel: cancel}
		pageUpdate(&m, olderMsg{gen: m.gen, request: m.pages.active, page: page})
		require.Equal(t, 2-2*i, m.st.OlderRuns)
		all, err := store.Load(ctx, root, id)
		require.NoError(t, err)
		eager, _ := state.Reduce(state.New(m.st.Now), state.HistoryLoaded{SessionID: id, Runs: all})
		eager = complete(eager)
		require.Equal(t, wantPeak, eager.Totals.MaxParallel)
		assert.Equal(t, eager.Totals, m.st.Totals, "after page %d", i+1)
	}
}

// The synthetic run for converted history has no directory in the
// index. Its count should not change merely because we display it.
func TestPagedImportedRunTotals(t *testing.T) {
	const n = 2*HistoryPageSize + 1
	const id = "a4c6ff8c-0000-4000-8000-000000000178"
	for _, tc := range []struct {
		name                         string
		fork, first, sequence, extra int
	}{
		{"converted", 0, 0, 3, 1},
		{"eventless oldest page", 0, HistoryPageSize + 1, 3, 1},
		{"eventless", 0, n, 3, 1},
		{"fork with new items", 1, 0, 3, 1},
		{"inherited fork only", 2, 0, 3, 0},
		{"native", 0, 0, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			dir := filepath.Join(root, "sessions")
			require.NoError(t, os.MkdirAll(dir, 0o700))
			journal := fmt.Sprintf("{\"type\":\"session\",\"data\":{\"Version\":2,\"Session\":{\"ID\":%q}}}\n", id)
			for i := 1; i < tc.sequence; i++ {
				data := fmt.Sprintf("\"Kind\":\"input\",\"Data\":{\"ID\":\"earlier-%d\",\"Kind\":\"external\",\"Payload\":\"earlier\"}", i)
				if i == tc.fork {
					data = "\"Kind\":\"fork\",\"Data\":{\"ParentID\":\"p\"}"
				}
				journal += fmt.Sprintf("{\"type\":\"item\",\"data\":{\"Item\":{\"Sequence\":%d,%s}}}\n", i, data)
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, id+".session.jsonl"), []byte(journal), 0o600))
			for i := range n {
				run := fmt.Sprintf("run-%03d", i)
				d := filepath.Join(root, "runs", run)
				require.NoError(t, os.MkdirAll(d, 0o700))
				dto := stream.SummaryDTO{RunID: run, SessionID: id, StartedAt: time.Unix(int64(i)+1, 0), Status: string(core.StatusOK)}
				b, err := json.Marshal(dto)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(d, harness.SummaryFile), b, 0o600))
				var events string
				if i == tc.first {
					events = fmt.Sprintf("{\"Sequence\":%d,\"Kind\":\"input\",\"Data\":{\"ID\":\"now\",\"Kind\":\"external\",\"Payload\":\"now\"}}\n", tc.sequence)
				}
				require.NoError(t, os.WriteFile(filepath.Join(d, harness.EventsFile), []byte(events), 0o600))
			}
			all, err := store.Load(ctx, root, id)
			require.NoError(t, err)
			require.Len(t, all, n+tc.extra)
			eager, _ := state.Reduce(state.New(time.Now()), state.HistoryLoaded{SessionID: id, Runs: all})
			require.Equal(t, n+tc.extra, eager.Totals.Runs)
			page, err := store.Recent(ctx, root, id, HistoryPageSize)
			require.NoError(t, err)
			require.Len(t, page.Runs, HistoryPageSize)
			m := New(ctx, Deps{})
			m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: id, Runs: page.Runs, OlderRuns: page.Older.Len(), OlderStats: page.OlderStats})
			for {
				assert.Equal(t, eager.Totals, m.st.Totals, "with %d deferred directories", page.Older.Len())
				if page.Older == nil {
					break
				}
				page, err = page.Older.Previous(ctx, HistoryPageSize)
				require.NoError(t, err)
				m.st, _ = state.Reduce(m.st, state.HistoryPrepended{Runs: page.Runs, Remaining: page.Older.Len(), OlderStats: page.OlderStats})
			}
		})
	}
}

// A converted transcript can hold the only successful answer. The
// context meter must agree with eager replay before any scroll and
// while an intermediate page of failed runs is on screen.
func TestPagedImportedContextMeter(t *testing.T) {
	const id = "import-meter"
	for _, tc := range []struct {
		name                 string
		fork, reset, success int
		want                 int64
	}{
		{"billed failures", 0, 0, -1, 50_003},
		{"success after fork", 2, 0, -1, 50_003},
		{"parent usage only", 4, 0, -1, 0},
		{"compacted before response", 0, 25, -1, 50_003},
		{"compacted at response", 0, 30, -1, 0},
		{"compacted after response", 0, 35, -1, 0},
		{"deferred reset", 0, 110, -1, 0},
		{"latest reset", 0, 140, -1, 0},
		{"deferred success", 0, 0, 1, 100_003},
		{"latest success", 0, 0, 4, 100_003},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, ctx := t.TempDir(), t.Context()
			dir := filepath.Join(root, "sessions")
			require.NoError(t, os.MkdirAll(dir, 0o700))
			response := func(seq, sec, input int) string {
				failure := "null"
				if input < 0 {
					failure, input = `{"Code":"retry","Message":"offline"}`, -input
				}
				return fmt.Sprintf(`{"Sequence":%d,"RecordedAt":%q,"Kind":"model_response","Data":{"Response":{"Usage":{"InputTokens":%d,"OutputTokens":3},"Failure":%s}}}`, seq, time.Unix(int64(sec), 0).UTC().Format(time.RFC3339), input, failure)
			}
			journal := fmt.Sprintf(`{"type":"session","data":{"Version":2,"Session":{"ID":%q}}}`+"\n", id)
			for i, n := range []int{20, -900, 50_000, -800, -700} {
				item := response(i+1, 10*(i+1), n)
				if i+1 == tc.fork {
					item = fmt.Sprintf(`{"Sequence":%d,"Kind":"fork","Data":{"ParentID":"parent"}}`, i+1)
				}
				journal += `{"type":"item","data":{"Item":` + item + "}}\n"
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, id+".session.jsonl"), []byte(journal), 0o600))
			if tc.reset != 0 {
				require.NoError(t, compaction.OpenLog(dir, id).Append(compaction.Record{At: time.Unix(int64(tc.reset), 0), Trigger: compaction.TriggerClear, Covered: 1, Hash: "saved"}))
			}
			size := 2
			if tc.name == "billed failures" {
				size = HistoryPageSize // also exercise the shipped 32-run boundary
			}
			for i := range 2*size + 1 {
				run := fmt.Sprintf("run-%d", i)
				d := filepath.Join(root, "runs", run)
				require.NoError(t, os.MkdirAll(d, 0o700))
				input := -900
				if tc.success == i {
					input = 100_000
				}
				line := response(i+6, 101+10*i, input)
				stats := core.NewStatsCollector()
				for _, e := range harness.NewDecoder().Decode([]byte(line)) {
					stats.Add(e)
				}
				dto := stream.SummaryToDTO(core.Result{Request: core.Request{SessionID: id, RunID: run}, StartedAt: time.Unix(int64(100+10*i), 0), Status: core.StatusFailed, Stats: stats.Stats()})
				data, err := json.Marshal(dto)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(d, harness.SummaryFile), data, 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(d, harness.EventsFile), []byte(line+"\n"), 0o600))
			}
			all, err := store.Load(ctx, root, id)
			require.NoError(t, err)
			eager, _ := state.Reduce(state.New(time.Now()), state.HistoryLoaded{SessionID: id, Runs: all})
			require.Equal(t, tc.want, eager.ContextUsed)
			left, visible := eager.ContextLeft()
			page, err := store.Recent(ctx, root, id, size)
			require.NoError(t, err)
			require.Equal(t, size+1, page.Older.Len())
			s, _ := state.Reduce(state.New(eager.Now), state.HistoryLoaded{SessionID: id, Runs: page.Runs, OlderRuns: page.Older.Len(), OlderStats: page.OlderStats})
			for {
				got, shown := s.ContextLeft()
				assert.Equal(t, eager.ContextUsed, s.ContextUsed, "with %d deferred runs", page.Older.Len())
				assert.Equal(t, visible, shown)
				assert.Equal(t, left, got)
				assert.Equal(t, eager.Totals, s.Totals)
				if page.Older == nil {
					break
				}
				page, err = page.Older.Previous(ctx, size)
				require.NoError(t, err)
				s, _ = state.Reduce(s, state.HistoryPrepended{Runs: page.Runs, Remaining: page.Older.Len(), OlderStats: page.OlderStats})
			}
		})
	}
}

// singleMessagePages returns the latest run and a real cursor over the rest.
func singleMessagePages(t *testing.T, id string, count int) session.HistoryPage {
	t.Helper()

	return messagePages(t, id, count, false)
}

func messagePages(t *testing.T, id string, count int, answers bool) session.HistoryPage {
	t.Helper()
	root := t.TempDir()
	var dirs []string
	for i := range count {
		dir := filepath.Join(root, fmt.Sprintf("run-%d", i))
		dirs = append(dirs, dir)
		require.NoError(t, os.MkdirAll(dir, 0o700))
		dto := stream.SummaryDTO{RunID: fmt.Sprint(i), SessionID: id, StartedAt: time.Unix(int64(i), 0), Status: string(core.StatusOK)}
		data, err := json.Marshal(dto)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), data, 0o600))
		seq := i + 1
		if answers {
			seq += i
		}
		row := fmt.Sprintf(`{"Sequence":%d,"RecordedAt":"2026-10-17T10:00:00Z","Kind":"input","Data":{"ID":"m%d","Kind":"external","Payload":"needle %d"}}`+"\n", seq, i, i)
		if answers && i < count-1 {
			row += fmt.Sprintf(`{"Sequence":%d,"RecordedAt":"2026-10-17T10:00:01Z","Kind":"model_response","Data":{"Response":{"Stop":"complete","Output":[{"Type":"message","Data":{"Role":"assistant","Text":%q,"Phase":"final_answer"}}]}}}`+"\n", seq+1, linkText)
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, harness.EventsFile), []byte(row), 0o600))
	}
	page, err := session.RecentRuns(t.Context(), root, id, dirs, 1)
	require.NoError(t, err)

	return page
}

func TestPageSearchCanStopBetweenReads(t *testing.T) {
	const id, count = "search", 2*HistoryPageSize + 2
	page := singleMessagePages(t, id, count)
	m := New(t.Context(), Deps{})
	m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: id, Runs: page.Runs, OlderRuns: page.Older.Len()})
	m.pages.reset(page.Older)
	m.ticking = true
	open := func() term.Cmd {
		m.st, _ = state.Reduce(m.st, state.FindOpen{Query: "needle"})
		return m.requestHistory()
	}
	first := open()().(olderMsg)
	require.NoError(t, first.err)
	require.Nil(t, first.page.Runs, "the worker must deliver prepared items, not pending event replay")
	require.Equal(t, HistoryPageSize+1, first.page.Older.Len())
	next, read := m.Update(first)
	m = next.(Model)
	require.True(t, m.st.Find.Searching)
	require.NotNil(t, read)
	require.Equal(t, HistoryPageSize+1, m.st.OlderRuns)
	m.st, _ = state.Reduce(m.st, state.FindCancel{})
	require.Nil(t, m.requestHistory())
	require.Nil(t, m.pages.active)
	again := open()
	late := read().(olderMsg)
	require.ErrorIs(t, late.err, context.Canceled)
	pageUpdate(&m, late)
	require.Equal(t, HistoryPageSize+1, m.st.OlderRuns)
	require.True(t, m.st.Find.Searching)
	for _, remaining := range []int{1, 0} {
		next, again = m.Update(again())
		m = next.(Model)
		require.Equal(t, remaining, m.st.OlderRuns)
		require.NotNil(t, again)
	}
	pageUpdate(&m, again())
	require.False(t, m.st.Find.Searching)
	require.Len(t, m.st.Find.Keys, count)
	assert.Equal(t, "msg:m0", m.st.Find.Keys[0])
}

func TestPageSearchWorkerKeepsLiveAndOlderKeysDistinct(t *testing.T) {
	m, _ := pageWindow(t, 1)
	m.st.OlderRuns = 2
	for remaining := 1; remaining >= 0; remaining-- {
		run := pagedRun(fmt.Sprint(remaining), 1)
		run.Events = append(run.Events, core.AssistantMessage{Text: fmt.Sprint("prior", remaining), Final: true})
		event := state.HistoryLoaded{SessionID: "page", Runs: []session.LoadedRun{run}, OlderRuns: remaining}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := state.PrepareHistory(ctx, m.st.Now, "", event)
		require.ErrorIs(t, err, context.Canceled)
		prepared, err := state.PrepareHistory(t.Context(), m.st.Now, "", event)
		require.NoError(t, err)
		m.st, _ = state.Reduce(m.st, core.AssistantMessage{Text: fmt.Sprint("live", remaining), Final: true})
		m.st, _ = state.Reduce(m.st, prepared)
	}
	var texts []string
	for i, it := range m.st.Items {
		require.Equal(t, i, m.st.Order(it.Key))
		if it.Kind == state.KindAssistant {
			texts = append(texts, it.Text)
		}
	}
	assert.Equal(t, []string{"prior0", "prior1", "live1", "live0"}, texts)
}

func TestPageLinksExtractedOffUpdate(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "here.go"), []byte("hello"), 0o600))
	m, _ := pageWindow(t, 1)
	m.st.FileLinks = state.LinksPeek
	m.st.Settings.Workspace = root
	run := pagedRun("links", 1)
	const text = "Use here.go:1 or missing.go.\n~~~\nskip.go\n~~~"
	run.Events = append(run.Events, core.AssistantMessage{Text: text, Final: true})
	prepared, err := state.PrepareHistory(t.Context(), m.st.Now, "", state.HistoryLoaded{SessionID: "page", Runs: []session.LoadedRun{run}})
	require.NoError(t, err)
	s, effects := state.Reduce(m.st, prepared)
	require.Len(t, effects, 1)
	ask := effects[0].(state.EffResolveLinks)
	require.Len(t, ask.Messages, 1)
	msg := ask.Messages[0]
	assert.Nil(t, msg.Words, "the reducer handed off the text without parsing it")
	assert.Equal(t, text, msg.Text)
	m.st = s
	cmd := term.Batch(m.apply(effects)...)
	require.NotNil(t, cmd)
	pageUpdate(m, cmd())
	got, ok := m.st.Item(msg.Key)
	require.True(t, ok)
	require.Len(t, got.Links, 1)
	assert.Equal(t, state.FileLink{Path: filepath.Join(root, "here.go"), Line: 1}, got.Links["here.go:1"])
}
