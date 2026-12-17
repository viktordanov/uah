package state_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/tui/state"
)

func TestPromptIndexTracksPagesAndCuts(t *testing.T) {
	history := savedRuns(8)
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: history.SessionID, Runs: history.Runs[6:], OlderRuns: 6})
	check := func() {
		t.Helper()
		var want *state.Item
		for i := range s.Items {
			if s.Items[i].Kind == state.KindFinish {
				want = nil
			}
			if s.Items[i].Kind == state.KindUser {
				want = &s.Items[i]
			}
			require.Same(t, want, s.PromptAt(i), "row %d", i)
		}
		assert.Nil(t, s.PromptAt(len(s.Items)))
	}
	check()
	for n := 5; n >= 0; n-- {
		s, _ = apply(s, state.HistoryPrepended{Runs: history.Runs[n : n+1], Remaining: n}, core.UserMessage{ID: fmt.Sprintf("live%d", n), Text: "live"})
		check()
	}
	s, _ = apply(s, engine.Rewound{MessageID: "m5"})
	check()
	s, _ = apply(s, engine.TextDelta{ItemID: "gone", Text: "stream"}, core.UserMessage{ID: "new", Text: "hello"}, engine.StreamReset{})
	check()
	assert.Equal(t, "msg:new", s.PromptAt(len(s.Items)-1).Key)
}
