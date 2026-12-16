package state_test

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/tui/state"
)

func TestSideDraftNeverBecomesAPrompt(t *testing.T) {
	s := withPrompts("normal")
	s.Busy = true
	for _, ev := range []any{
		state.Submit{Text: "/btw private"},
		state.Steer{Text: "  /btw\tprivate "},
		state.Submit{Text: "/btw\nprivate"},
	} {
		var effects []state.Effect
		s, effects = reduceAll(s, ev)
		require.Equal(t, []state.Effect{state.EffSide{Question: "private"}}, effects)
	}
	s, effects := reduceAll(s, state.DraftCleared{Draft: "/btw cleared"}, state.DraftChanged{Draft: "/btw @notes"}, state.EditDraft{Draft: "/btw private"})
	assert.Empty(t, effects)
	assert.Empty(t, s.Suggestions("/btw $idea"))
	assert.Empty(t, s.Queue)
	assert.Empty(t, s.Items)
	assert.False(t, state.SideDraft("/btwmore test"))
	assert.False(t, state.SideCommand("/tmp/foo.txt"))
	_, effects = apply(s, state.RecallOlder{})
	assert.Equal(t, "normal", draftOf(t, effects))
}

func TestSideCommandWhitespace(t *testing.T) {
	for _, separator := range []string{" ", "\t", "\r", "\n", "\u00a0", "\u2009", "\u3000"} {
		text := "/btw" + separator + "private"
		require.True(t, state.SideDraft(text))
		for _, busy := range []bool{false, true} {
			s := withPrompts("normal")
			s.Busy = busy
			var action any = state.Submit{Text: text}
			if busy {
				action = state.Steer{Text: text}
			}
			s, effects := reduceAll(s, action)
			require.Equal(t, []state.Effect{state.EffSide{Question: "private"}}, effects)
			_, effects = apply(s, state.RecallOlder{})
			require.Equal(t, "normal", draftOf(t, effects))
		}
	}
}

func TestSideExcerptOnlyDeliveredTextAfterClear(t *testing.T) {
	s := opened()
	s.Items = []state.Item{{Kind: state.KindUser, Text: "forgotten", Input: state.InputDelivered}}
	s, _ = apply(s, engine.Compacted{Trigger: compaction.TriggerClear})
	s.Items = append(s.Items,
		state.Item{Kind: state.KindUser, Text: "asked", Input: state.InputDelivered, Raw: "unrendered"},
		state.Item{Kind: state.KindTool, Text: "tool output"},
		state.Item{Kind: state.KindReasoning, Text: "thinking"},
		state.Item{Kind: state.KindAssistant, Text: "done"},
		state.Item{Kind: state.KindAssistant, Text: "working", Streaming: true},
		state.Item{Kind: state.KindUser, Text: "draft", Input: state.InputQueued},
	)
	chat := s.NewSideChat()
	s.Items[len(s.Items)-3].Text = "changed"
	assert.Equal(t, []engine.SideMessage{{Text: "asked"}, {Text: "done", Assistant: true}}, chat.Input("q").Excerpt)
	s.Items = append(s.Items, state.Item{Kind: state.KindAssistant, Text: strings.Repeat("🍋", engine.SideExcerptBytes) + "x"})
	excerpt := s.NewSideChat().Input("").Excerpt
	require.Len(t, excerpt, 1)
	assert.True(t, utf8.ValidString(excerpt[0].Text))
	assert.LessOrEqual(t, len(excerpt[0].Text), engine.SideExcerptBytes)
	assert.True(t, strings.HasSuffix(excerpt[0].Text, "🍋x"))
	for i := range 10 {
		s.Items = append(s.Items, state.Item{Kind: state.KindAssistant, Text: fmt.Sprint(i)})
	}
	excerpt = s.NewSideChat().Input("").Excerpt
	require.Len(t, excerpt, 6)
	assert.Equal(t, "4", excerpt[0].Text)
}

func TestSideHistoryEvictsWholeExchanges(t *testing.T) {
	var chat state.SideChat
	chat.Add("0", "\x1b[31mred\x1b[0m")
	frozen := chat.Input("next")
	for i := 1; i < 100; i++ {
		chat.Add(fmt.Sprint(i), "reply")
	}
	assert.True(t, chat.Omitted)
	require.Len(t, chat.Pairs, engine.SideMessages)
	assert.Equal(t, "94", chat.Pairs[0].Text)
	assert.Equal(t, "red", frozen.Pairs[1].Text)
	for range 50 {
		chat.Add(strings.Repeat("q", engine.SideQuestionBytes), strings.Repeat("a", engine.SideAnswerBytes))
	}
	n := 0
	for i, part := range chat.Pairs {
		n += len(part.Text)
		assert.Equal(t, i%2 == 1, part.Assistant)
	}
	assert.Len(t, chat.Pairs, 4)
	assert.LessOrEqual(t, n, engine.SideHistoryBytes)
}

func TestSideExcerptCannotCrossAnUnloadedPage(t *testing.T) {
	s := opened()
	s.Items = []state.Item{
		{Kind: state.KindAssistant, Text: "older than a possibly hidden clear"},
		{Kind: state.KindHistoryPage},
		{Kind: state.KindUser, Input: state.InputDelivered, Text: "new"},
	}
	chat := s.NewSideChat()
	req := chat.Input("ask")
	require.Equal(t, []engine.SideMessage{{Text: "new"}}, req.Excerpt)
	req.Excerpt[0].Text = "changed in flight"
	require.Equal(t, "new", chat.Input("again").Excerpt[0].Text)
}

func TestSideHistoryRejectsEmptyOrInvalidPairs(t *testing.T) {
	var chat state.SideChat
	for _, text := range []string{"", "  ", "\x1b[31m\x1b[0m", "\xff"} {
		chat.Add("question", text)
		chat.Add(text, "answer")
	}
	require.Empty(t, chat.Pairs)
}
