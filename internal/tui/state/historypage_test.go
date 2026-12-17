package state_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/cmdparse"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

func TestHistoryPageEvictsAndRestoresPresentation(t *testing.T) {
	all := savedRuns(9)
	special := &all.Runs[3]
	special.Events = []core.Event{
		messageWith("m3", ref('a')),
		called("1", "Bash", "date"), called("2", "Bash", "pwd"),
		finishCommand(1), finishCommand(2),
		engine.AgentUpdated{At: t0, ID: "helper", Nickname: "Ada", State: engine.AgentRunning},
	}
	tail := state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[8:], OlderRuns: 8}
	s, _ := apply(opened(), state.GraphicsReported{Base: 91}, tail)
	var sources [8]state.HistorySource
	read := func(i int) (state.HistoryPrepended, error) {
		t.Helper()
		p, err := state.PrepareHistory(t.Context(), t0, "", state.HistoryLoaded{
			SessionID: all.SessionID, Runs: all.Runs[i : i+1], OlderRuns: i,
		})
		require.NoError(t, err)
		err = p.From(t.Context(), &sources[i], "")

		return p, err
	}
	for i := 7; i >= 0; i-- {
		p, err := read(i)
		require.NoError(t, err)
		s, _ = answer(apply(s, p))
	}
	require.Negative(t, s.Order("msg:m3"))
	require.Len(t, s.Agents(), 1)
	s, _ = apply(s, engine.AgentUpdated{At: t0, ID: "helper", State: engine.AgentCompleted})
	require.Equal(t, engine.AgentCompleted, s.Agents()[0].Detail)

	load := func() {
		t.Helper()
		s, _ = apply(s, state.ScrollBy{Lines: 1}, state.Anchored{At: at("msg:m3", 2, 0), Scroll: 18, Width: 100})
		for steps := 0; s.HistoryNeeded() != nil; steps++ {
			require.Less(t, steps, 3)
			for i := range sources {
				if s.HistoryNeeded() == &sources[i] {
					p, err := read(i)
					require.NoError(t, err)
					s, _ = answer(apply(s, p))
					break
				}
			}
		}
	}
	load()
	totals := s.Totals
	require.False(t, groupFor(t, &s, 1).Expanded)
	s, _ = apply(s, state.ToggleToolGroup{Key: "call:1"}, state.MousePress{At: at("msg:m3", 2, 0), When: t0}, state.MouseDrag{At: at("msg:m4", 2, 1)}, state.ScrollToBottom{})
	require.GreaterOrEqual(t, s.Order("msg:m3"), 0)
	require.True(t, groupFor(t, &s, 1).Expanded)
	s, _ = apply(s, state.ClearSelection{})
	require.Negative(t, s.Order("msg:m3"))
	_, found := s.Graphics.Image(ref('a'))
	require.False(t, found)
	load()
	require.True(t, groupFor(t, &s, 1).Expanded)
	_, found = s.Graphics.Image(ref('a'))
	require.True(t, found)
	require.Len(t, s.Agents(), 1)
	require.Equal(t, engine.AgentCompleted, s.Agents()[0].Detail)
	require.Equal(t, totals, s.Totals)

	// A replacement log must not borrow the previous image or open group.
	special.Events[0] = core.UserMessage{ID: "m3", Text: "repaired"}
	_, err := read(3)
	require.ErrorContains(t, err, "changed")
}

func TestHistoryPageKeepsLiveRowsSelectionImagesAndTotals(t *testing.T) {
	all := savedRuns(3)
	all.Runs[0].Events[0] = messageWith("m0", ref('a'))
	all.Runs[0].Record.Result.Stats.Tokens.InputTokens = 71
	tail := state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[1:], OlderRuns: 1, OlderStats: session.RunStats{Tokens: all.Runs[0].Record.Result.Stats.Tokens}}
	anchor := at("msg:m1", 2, 0)
	s, _ := apply(opened(), state.GraphicsReported{Base: 91}, tail,
		state.ScrollBy{Lines: 3}, state.Anchored{At: anchor, Scroll: 3, Width: 100},
		state.MousePress{At: at("msg:m1", 2, 2), When: t0}, state.MouseDrag{At: at("msg:m2", 2, 4)},
		core.RunStarted{RunID: "active", At: t0}, engine.TextDelta{ItemID: "part", Text: "before "})
	require.NotNil(t, s.Selection)
	require.Equal(t, 3, s.Totals.Runs)
	require.EqualValues(t, 71, s.Totals.Tokens.InputTokens)
	active := s.Items[len(s.Items)-1].Key
	s, effects := apply(s, state.HistoryPrepended{Runs: all.Runs[:1]}, engine.TextDelta{ItemID: "part", Text: "after"})
	require.NotNil(t, s.Live)
	assert.Equal(t, "active", s.Live.RunID)
	assert.Equal(t, anchor, s.Anchor)
	assert.Equal(t, []int{2, 99}, cols(s, "msg:m1", 2))
	assert.Equal(t, []int{0, 5}, cols(s, "msg:m2", 2))
	assert.Equal(t, 3, s.Totals.Runs)
	assert.EqualValues(t, 71, s.Totals.Tokens.InputTokens)
	item, ok := s.Item(active)
	require.True(t, ok)
	assert.Equal(t, "before after", item.Text)
	require.Len(t, shows(effects), 1)
	assert.Equal(t, ref('a'), shows(effects)[0].Ref)
	for i, it := range s.Items {
		assert.Equal(t, i, s.Order(it.Key), "unique key for %s", it.Key)
	}
}

func TestHistoryPageDoesNotRetryFailedImages(t *testing.T) {
	all := savedRuns(4)
	for i, run := range all.Runs {
		run.Events[0] = messageWith(fmt.Sprintf("m%d", i), ref('a'))
	}
	all.Runs[0].Events[0] = messageWith("m0", ref('a'), ref('b'))
	tail := state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[3:], OlderRuns: 3}
	s, effects := apply(opened(), tail, state.GraphicsReported{Base: 41})
	require.Len(t, shows(effects), 1)
	first := shows(effects)[0]
	require.Equal(t, ref('a'), first.Ref)
	s, _ = apply(s, state.ImageNotShown{Ref: first.Ref, ID: first.ID, Err: assert.AnError})

	for i := 2; i > 0; i-- {
		s, effects = apply(s, state.HistoryPrepended{Runs: all.Runs[i : i+1], Remaining: i})
		require.Empty(t, shows(effects), "another historical reference cannot restore a file")
	}
	s, effects = apply(s, state.HistoryPrepended{Runs: all.Runs[:1]})
	s, requested := answer(s, effects)
	require.Equal(t, []string{ref('b')}, refsOf(requested), "still discover unseen images")

	_, effects = apply(s, messageWith("fresh", ref('a')))
	require.Equal(t, []state.ImageToShow{first}, shows(effects), "pasting again can restore the file")
}

func TestHistoryPageDefersSearchAndNavigatesEarlierTargets(t *testing.T) {
	all := savedRuns(3)
	tail := state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[2:], OlderRuns: 2}
	s, effects := apply(opened(), tail, state.FindOpen{Query: "list"})
	require.NotNil(t, s.Find)
	require.True(t, s.Find.Searching)
	assert.Empty(t, effects)
	s, effects = apply(s, state.HistoryPrepended{Runs: all.Runs[:2]})
	require.Len(t, effects, 1)
	search, ok := effects[0].(state.EffFindInTranscript)
	require.True(t, ok)
	keys := state.FindIn(search.Docs, search.Query, func() bool { return false })
	assert.Equal(t, []string{"msg:m0", "msg:m1", "msg:m2"}, keys)
	s, _ = apply(s, state.Found{Gen: search.Gen, Keys: keys})
	assert.Equal(t, "msg:m2", s.Find.Key())

	s, effects = apply(opened(), tail, state.Submit{Text: "/rewind"}, state.BacktrackMove{Delta: -2}, state.BacktrackSelect{})
	assert.Empty(t, effects, "do not rewind to the wrong message while the page is pending")
	require.NotNil(t, s.Backtrack)
	assert.Equal(t, 2, s.Backtrack.Earlier)
	s, _ = apply(s, state.HistoryPrepended{Runs: all.Runs[1:2], Remaining: 1})
	assert.Equal(t, 1, s.Backtrack.Earlier)
	s, _ = apply(s, state.HistoryPrepended{Runs: all.Runs[:1]})
	assert.Equal(t, "msg:m0", s.Backtrack.Key)
	_, effects = apply(s, state.BacktrackSelect{})
	assert.Contains(t, effects, state.EffRewind{ID: "m0"})
}

func TestHistoryPageAfterClearIsDiscarded(t *testing.T) {
	all := savedRuns(2)
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[1:], OlderRuns: 1}, state.Submit{Text: "/clear"})
	before := len(s.Items)
	s, _ = apply(s, state.HistoryPrepended{Runs: all.Runs[:1]})
	assert.Len(t, s.Items, before)
	assert.Zero(t, s.OlderRuns)
	assert.Equal(t, -2, s.Order("msg:m0"))
}

func TestHistoryPageErrorDoesNotClaimCompleteResults(t *testing.T) {
	all := savedRuns(2)
	s, effects := apply(opened(), state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[1:], OlderRuns: 1}, state.FindOpen{Query: "list"}, state.HistoryPrepended{Err: errors.New("unable to open events")})
	assert.Empty(t, effects)
	assert.Nil(t, s.Find)
	assert.Equal(t, 1, s.OlderRuns)
	assert.Empty(t, s.Status)
	require.NotNil(t, s.Toast)
	assert.Contains(t, s.Toast.Text, "retry")
	for _, intent := range []any{state.ScrollToBottom{}, state.Submit{Text: "continue"}, state.Submit{Text: "/clear"}} {
		next, _ := apply(s, intent)
		assert.Nil(t, next.Toast, "%T", intent)
	}
	s, _ = apply(s, state.HistoryPrepended{Runs: all.Runs[:1]})
	assert.Nil(t, s.Toast)
	assert.Zero(t, s.OlderRuns)
}

func TestHistoryPageContextUsage(t *testing.T) {
	usage := func(tokens int64) core.ModelResponded {
		return core.ModelResponded{At: t0, Turn: 1, Usage: core.Tokens{InputTokens: tokens, OutputTokens: 3}}
	}
	for _, tc := range []struct {
		name         string
		middle, live core.Event
		want         int64
	}{
		{"failed and empty responses", core.ModelResponded{}, nil, 53},
		{"newer response", usage(70), nil, 73},
		{"live response", usage(70), usage(100), 103},
		{"compacted", engine.Compacted{Trigger: compaction.TriggerManual}, nil, 0},
		{"clear", engine.Compacted{Trigger: compaction.TriggerClear}, nil, 0},
		{"failed compaction", engine.Compacted{Trigger: compaction.TriggerAuto, Err: "failed"}, nil, 53},
		{"interrupted", engine.Compacted{Interrupted: true}, nil, 53},
		{"live reset", usage(70), engine.Compacted{Trigger: compaction.TriggerAuto}, 0},
		{"rewind reset", usage(70), engine.Rewound{MessageID: "m64"}, 0},
		{"rewind meter", usage(70), engine.Rewound{MessageID: "m64", Tokens: 11}, 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := savedRuns(65)
			for i := range h.Runs {
				h.Runs[i].Events[4] = core.ModelResponded{At: t0, Turn: 1, Failure: "offline", Usage: core.Tokens{InputTokens: 900}}
			}
			h.Runs[0].Events[4] = usage(50)
			h.Runs[1].Events[4] = tc.middle
			eager, _ := apply(opened(), h)
			s, _ := apply(opened(), state.HistoryLoaded{SessionID: h.SessionID, Runs: h.Runs[33:], OlderRuns: 33})
			if tc.live != nil {
				s, _ = apply(s, tc.live)
				eager, _ = apply(eager, tc.live)
			}
			s, _ = apply(s, state.HistoryPrepended{Runs: h.Runs[1:33], Remaining: 1}, state.HistoryPrepended{Runs: h.Runs[:1]})
			require.Equal(t, tc.want, eager.ContextUsed)
			assert.Equal(t, eager.ContextUsed, s.ContextUsed)
		})
	}
}

func TestHistoryPagePreservesHomeAndRunWorkspace(t *testing.T) {
	all := savedRuns(2)
	for i, id := range []string{"old", "recent"} {
		all.Runs[i].Record.Result.Request.Workspace = "/w"
		all.Runs[i].Events = []core.Event{called(id, "Bash", `{"command":"cat /w/file.go /home/me/notes.md"}`)}
	}
	s := state.New(t0)
	s.Home = "/home/me"
	s, _ = apply(s, state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[1:], OlderRuns: 1},
		session.SessionOpened{ID: all.SessionID, Settings: session.Settings{Workspace: "/now"}},
		state.HistoryPrepended{Runs: all.Runs[:1]})
	for _, key := range []string{"call:recent", "call:old"} {
		assert.Equal(t, "file.go, ~/notes.md", cmdparse.Summary{Parts: item(t, s, key).Parts}.Text())
	}
}

func TestHistoryPageAmortizesPrependAndKeepsPositions(t *testing.T) {
	const n = 64
	all := savedRuns(n)
	for i := range all.Runs {
		all.Runs[i].Events = append(all.Runs[i].Events, engine.AgentUpdated{ID: fmt.Sprint(i), State: engine.AgentCompleted})
	}
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[n-1:], OlderRuns: n - 1})
	moves := 0
	for i := n - 2; i >= 0; i-- {
		last := &s.Items[len(s.Items)-1]
		s, _ = apply(s, state.HistoryPrepended{Runs: all.Runs[i : i+1], Remaining: i})
		if last != &s.Items[len(s.Items)-1] {
			moves++
		}
	}
	t.Logf("%d live-tail moves for %d page prepends", moves, n-1)
	assert.Less(t, moves, n/4, "the live tail moved on every page")
	agents := s.Agents()
	require.Len(t, agents, n)
	for i, agent := range agents {
		require.Equal(t, fmt.Sprint(i), agent.Agent.ID)
	}
	s, _ = apply(s, core.RunStarted{RunID: "next"}, engine.TextDelta{ItemID: "draft", Text: "discard me"},
		engine.AgentUpdated{ID: "last", State: engine.AgentRunning}, engine.StreamReset{},
		engine.AgentUpdated{ID: "0", State: engine.AgentErrored}, core.RunFinished{Result: core.Result{Request: core.Request{RunID: "next"}}})
	assert.Equal(t, engine.AgentErrored, s.Agents()[0].Detail)
	assert.Equal(t, "last", s.Agents()[n].Agent.ID)
	for i, it := range s.Items {
		require.Equal(t, i, s.Order(it.Key))
		got, ok := s.Item(it.Key)
		require.True(t, ok)
		require.Equal(t, it.Key, got.Key)
	}
	s, _ = apply(s, engine.Rewound{MessageID: "m32"})
	assert.Len(t, s.Agents(), 32)
	assert.Equal(t, -2, s.Order("msg:m32"))
	require.Positive(t, s.Order("msg:m31"))
	s, _ = apply(s, state.Submit{Text: "/clear"}, core.UserMessage{ID: "fresh", Text: "new"})
	assert.Empty(t, s.Agents())
	assert.Equal(t, "msg:fresh", s.Items[s.Order("msg:fresh")].Key)
}

func TestHistoryPageAfterLiveGrowth(t *testing.T) {
	h := savedRuns(3)
	for i := range h.Runs {
		h.Runs[i].Events = append(h.Runs[i].Events, engine.AgentUpdated{ID: fmt.Sprint(i), State: engine.AgentCompleted})
	}
	// The same agent appears in two pages. Keep the more recent update.
	h.Runs[0].Events = append(h.Runs[0].Events, engine.AgentUpdated{ID: "2", State: engine.AgentErrored})
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: h.SessionID, Runs: h.Runs[2:], OlderRuns: 2},
		state.HistoryPrepended{Runs: h.Runs[1:2], Remaining: 1}, core.RunStarted{RunID: "active"})
	// Force both the transcript and agent list to outgrow tail capacity.
	for i := range 80 {
		s, _ = apply(s, engine.AgentUpdated{ID: fmt.Sprintf("live-%d", i), State: engine.AgentRunning})
	}
	s, _ = apply(s, engine.TextDelta{ItemID: "draft", Text: "discard me"}, core.UserMessage{ID: "kept", Text: "still here"},
		engine.StreamReset{}, core.AssistantMessage{Text: "file.go", Final: true})
	last := &s.Items[len(s.Items)-1]
	key := last.Key
	s, _ = apply(s, state.HistoryPrepended{Runs: h.Runs[:1]},
		state.LinksResolved{Generation: s.TranscriptGen, Messages: []state.ResolvedLinks{{Key: key, Text: "file.go", Links: map[string]state.FileLink{"file.go": {Path: "/w/file.go"}}}}})
	require.Same(t, last, &s.Items[len(s.Items)-1], "a tail append lost the space reserved for the next page")
	assert.Equal(t, "/w/file.go", last.Links["file.go"].Path)
	assert.Equal(t, "still here", item(t, s, "msg:kept").Text)
	agents := s.Agents()
	require.Len(t, agents, 83)
	require.Equal(t, "0", agents[0].Agent.ID)
	require.Equal(t, "2", agents[2].Agent.ID)
	require.Equal(t, engine.AgentCompleted, agents[2].Detail)
	require.Equal(t, "live-79", agents[82].Agent.ID)
	for i, it := range s.Items {
		require.Equal(t, i, s.Order(it.Key))
	}
}

func BenchmarkHistoryPagePrepend(b *testing.B) {
	const pageSize = 32
	for _, n := range []int{256, 1024} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			h := savedRuns(n)
			b.ReportAllocs()
			for b.Loop() {
				s, _ := state.Reduce(opened(), state.HistoryLoaded{SessionID: h.SessionID, Runs: h.Runs[n-pageSize:], OlderRuns: n - pageSize})
				for end := n - pageSize; end > 0; end -= pageSize {
					s, _ = state.Reduce(s, state.HistoryPrepended{Runs: h.Runs[end-pageSize : end], Remaining: end - pageSize})
				}
			}
		})
	}
}

func TestRewindMovesWhileInitialPagePending(t *testing.T) {
	all := savedRuns(5)
	all.Runs[4].Events = all.Runs[4].Events[1:]
	all.Runs[3].Events = all.Runs[3].Events[1:]
	s, effects := apply(opened(), state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[4:], OlderRuns: 4},
		state.Submit{Text: "/rewind"}, state.BacktrackMove{Delta: 1}, state.BacktrackMove{Delta: -3}, state.BacktrackMove{Delta: 1}, state.BacktrackSelect{})
	require.Empty(t, effects)
	require.NotNil(t, s.Backtrack)
	assert.Equal(t, 3, s.Backtrack.Earlier)
	s, _ = apply(s, state.HistoryPrepended{Runs: all.Runs[3:4], Remaining: 3})
	require.NotNil(t, s.Backtrack)
	assert.Equal(t, 3, s.Backtrack.Earlier)
	s, effects = apply(s, state.HistoryPrepended{Runs: all.Runs[1:3], Remaining: 1}, state.BacktrackSelect{})
	require.Empty(t, effects)
	require.NotNil(t, s.Backtrack)
	assert.Equal(t, 1, s.Backtrack.Earlier)
	_, effects = apply(s, state.HistoryPrepended{Runs: all.Runs[:1]}, state.BacktrackSelect{})
	assert.Contains(t, effects, state.EffRewind{ID: "m0"})
}

func TestHistoryPageErrorPreservesLoadedRewind(t *testing.T) {
	all := savedRuns(2)
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[1:], OlderRuns: 1}, state.Submit{Text: "/rewind"})
	require.NotNil(t, s.Backtrack)
	before := s.Status
	s, _ = apply(s, state.HistoryPrepended{Err: errors.New("background read failed")})
	require.NotNil(t, s.Backtrack)
	assert.Equal(t, before, s.Status)
	assert.Nil(t, s.Toast)
	_, effects := apply(s, state.BacktrackSelect{})
	assert.Contains(t, effects, state.EffRewind{ID: "m1"})
}

func TestHistoryPageSearchEscFindsDeferredRewind(t *testing.T) {
	h := savedRuns(3)
	h.Runs[1].Events = nil
	h.Runs[2].Events = nil
	for _, tc := range []struct {
		name, query string
		exit        any
	}{
		{"empty search", "", state.FindEsc{}},
		{"pending search", "list", state.Esc{Empty: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tail := state.HistoryLoaded{SessionID: h.SessionID, Runs: h.Runs[2:], OlderRuns: 2}
			s, effects := apply(opened(), tail, state.FindOpen{Query: tc.query})
			require.Empty(t, effects)
			require.NotNil(t, s.Find)
			assert.Equal(t, tc.query != "", s.Find.Searching)
			s, effects = apply(s, tc.exit, state.Found{Gen: 1, Keys: []string{"stale"}}, state.BacktrackSelect{})
			require.Empty(t, effects)
			require.Nil(t, s.Find)
			require.Equal(t, &state.Backtrack{Earlier: 1}, s.Backtrack)
			s, _ = apply(s, state.HistoryPrepended{Runs: h.Runs[1:2], Remaining: 1})
			require.Equal(t, &state.Backtrack{Earlier: 1}, s.Backtrack)
			s, effects = apply(s, state.HistoryPrepended{Runs: h.Runs[:1]})
			require.Empty(t, effects, "do not restart the canceled search")
			require.Equal(t, &state.Backtrack{Key: "msg:m0"}, s.Backtrack)
			_, effects = apply(s, state.BacktrackSelect{})
			assert.Contains(t, effects, state.EffRewind{ID: "m0"})
		})
	}
}

func TestHistoryPageErrorClearsPendingRewindStatus(t *testing.T) {
	h := savedRuns(2)
	h.Runs[1].Events = nil
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: h.SessionID, Runs: h.Runs[1:], OlderRuns: 1}, state.Submit{Text: "/rewind"})
	require.NotNil(t, s.Backtrack)
	require.NotEmpty(t, s.Status)
	s, _ = apply(s, state.HistoryPrepended{Err: errors.New("page unavailable")})
	assert.Nil(t, s.Backtrack)
	assert.Empty(t, s.Status)
	require.NotNil(t, s.Toast)
	s.ShowToast("copied", s.Now)
	s, _ = apply(s, state.HistoryPrepended{Runs: h.Runs[:1]}, state.ScrollToBottom{})
	require.NotNil(t, s.Toast)
	assert.Equal(t, "copied", s.Toast.Text)
}

func TestHistoryPageSearchYieldsDuringDocumentCollection(t *testing.T) {
	s := opened()
	for i := range 2500 {
		s, _ = apply(s, core.UserMessage{ID: fmt.Sprint(i), Text: "needle"})
	}
	s, effects := apply(s, state.FindOpen{Query: "needle"})
	require.Len(t, effects, 1)
	_, copied := effects[0].(state.EffFindInTranscript)
	require.False(t, copied, "yield before copying the whole transcript")
	stale := effects[0]
	switched, dropped := apply(s, state.HistoryLoaded{SessionID: "another"}, stale)
	require.Nil(t, switched.Find)
	require.Empty(t, dropped)
	s, effects = apply(s, state.FindType{Text: "x"})
	s, ignored := apply(s, stale)
	require.Empty(t, ignored)
	for range 32 {
		require.Len(t, effects, 1)
		if search, ok := effects[0].(state.EffFindInTranscript); ok {
			assert.Equal(t, "needlex", search.Query)
			assert.Len(t, search.Docs, 2500)
			return
		}
		s, effects = apply(s, effects[0])
	}
	t.Fatal("document collection did not finish")
}

func TestHistoryPageSearchRestartsAfterStreamReset(t *testing.T) {
	s, _ := apply(opened(), core.RunStarted{RunID: "active"}, engine.TextDelta{ItemID: "draft", Text: "needle discarded"})
	for len(s.Items) < 512 {
		s, _ = apply(s, core.UserMessage{ID: fmt.Sprint(len(s.Items)), Text: "other"})
	}
	s, _ = apply(s, core.UserMessage{ID: "boundary", Text: "needle kept"}, core.UserMessage{ID: "end", Text: "other"})
	require.Equal(t, 512, s.Order("msg:boundary"))
	s, effects := apply(s, state.FindOpen{Query: "needle"})
	require.Len(t, effects, 1)
	step, ok := effects[0].(state.ContinueFind)
	require.True(t, ok)
	s, _ = apply(s, engine.StreamReset{})
	require.Equal(t, 511, s.Order("msg:boundary"))
	s, effects = apply(s, step)
	for range 4 {
		require.Len(t, effects, 1)
		if search, ok := effects[0].(state.EffFindInTranscript); ok {
			assert.Equal(t, []string{"msg:boundary"}, state.FindIn(search.Docs, search.Query, nil))
			return
		}
		s, effects = apply(s, effects[0])
	}
	t.Fatal("search did not complete")
}

func TestDeferredRewindDoesNotRevisitTail(t *testing.T) {
	h := savedRuns(3)
	h.Runs[2].Events = nil
	h.Runs[1].Events = nil
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: h.SessionID, Runs: h.Runs[2:], OlderRuns: 2}, state.Submit{Text: "/rewind"})
	require.Equal(t, &state.Backtrack{Earlier: 1}, s.Backtrack)
	// A new delivery while paging is newer than the requested target.
	s, _ = apply(s, core.UserMessage{ID: "new", Text: "just arrived"}, state.HistoryPrepended{Runs: h.Runs[1:2], Remaining: 1})
	assert.Equal(t, &state.Backtrack{Earlier: 1}, s.Backtrack)
	s, _ = apply(s, state.HistoryPrepended{Runs: h.Runs[:1]})
	assert.Equal(t, &state.Backtrack{Key: "msg:m0"}, s.Backtrack)
}

func TestDeferredRewindEmptyPageCost(t *testing.T) {
	// Rebuilding a slice of every loaded target allocates progressively
	// more space even when a page contributes no new messages.
	cost := func(n int) float64 {
		h := savedRuns(n)
		h.OlderRuns = 2
		s, _ := apply(opened(), h, state.Submit{Text: "/rewind"}, state.BacktrackMove{Delta: -n})
		require.Equal(t, &state.Backtrack{Key: "msg:m0", Earlier: 1}, s.Backtrack)
		allocs := testing.AllocsPerRun(10, func() {
			s, _ = state.Reduce(s, state.HistoryPrepended{Remaining: 1})
		})
		require.Equal(t, &state.Backtrack{Key: "msg:m0", Earlier: 1}, s.Backtrack)
		s, _ = apply(s, state.HistoryPrepended{})
		require.Equal(t, &state.Backtrack{Key: "msg:m0"}, s.Backtrack, "clamp at the oldest target")
		return allocs
	}
	small, large := cost(1), cost(512)
	t.Logf("empty page allocations with 1 and 512 existing targets: %.0f and %.0f", small, large)
	assert.LessOrEqual(t, large, small+2)
}

func TestHistoryPageSearchRestartsAfterSnapshot(t *testing.T) {
	s, first := apply(opened(), core.RunStarted{RunID: "active"}, engine.TextDelta{ItemID: "draft", Text: "needle discarded"}, state.FindOpen{Query: "needle"})
	result := found(t, first)
	require.NotEmpty(t, result.Keys)
	s, next := apply(s, engine.StreamReset{}, result)
	require.True(t, s.Find.Searching)
	require.Empty(t, s.Find.Keys)
	updated := found(t, next)
	require.NotEqual(t, result.Gen, updated.Gen)
	assert.Empty(t, updated.Keys)
	s, _ = apply(s, result, updated)
	assert.False(t, s.Find.Searching)
	assert.Empty(t, s.Find.Keys)
}

func TestHistoryPageSearchIgnoresLiveGrowth(t *testing.T) {
	s, _ := apply(opened(), core.RunStarted{RunID: "active"}, engine.TextDelta{ItemID: "draft", Text: "needle"})
	for len(s.Items) < 600 {
		s, _ = apply(s, core.UserMessage{ID: fmt.Sprint(len(s.Items)), Text: "other"})
	}
	s, effects := apply(s, state.FindOpen{Query: "needle"})
	require.Len(t, effects, 1)
	step, ok := effects[0].(state.ContinueFind)
	require.True(t, ok)
	s, effects = apply(s, engine.TextDelta{ItemID: "draft", Text: " again"}, core.UserMessage{ID: "late", Text: "needle"}, step)
	result := found(t, effects)
	require.Len(t, result.Keys, 1, "an append must not extend or restart a snapshot")
	s, _ = apply(s, result)
	assert.False(t, s.Find.Searching)
}

func TestDeferredRewindSkipsDuplicateAndClamps(t *testing.T) {
	h := savedRuns(4)
	h.Runs[2].Events[0] = core.UserMessage{ID: "m3", Text: "duplicate"}
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: h.SessionID, Runs: h.Runs[3:], OlderRuns: 3},
		state.Submit{Text: "/rewind"}, state.BacktrackMove{Delta: -3},
		state.HistoryPrepended{Runs: h.Runs[2:3], Remaining: 2})
	require.Equal(t, &state.Backtrack{Key: "msg:m3", Earlier: 3}, s.Backtrack)
	s, _ = apply(s, state.BacktrackMove{Delta: 1}, state.HistoryPrepended{Runs: h.Runs[1:2], Remaining: 1})
	require.Equal(t, &state.Backtrack{Key: "msg:m1", Earlier: 1}, s.Backtrack)
	s, _ = apply(s, state.BacktrackMove{Delta: 1})
	require.Equal(t, &state.Backtrack{Key: "msg:m1"}, s.Backtrack)
	s, _ = apply(s, state.BacktrackMove{Delta: -4}, state.HistoryPrepended{Runs: h.Runs[:1]})
	require.Equal(t, &state.Backtrack{Key: "msg:m0"}, s.Backtrack)
}
