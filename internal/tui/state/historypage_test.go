package state_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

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
	assert.Contains(t, s.Status, "retry")
	s, _ = apply(s, state.HistoryPrepended{Runs: all.Runs[:1]})
	assert.Empty(t, s.Status)
	assert.Zero(t, s.OlderRuns)
}
