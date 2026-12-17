package session_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// rewindingEngine is the fake engine with a Rewind that records its calls
// and hands back held texts.
type rewindingEngine struct {
	*fakeEngine
	rewinds []string
	held    []core.UserInput
}

func (e *rewindingEngine) Rewind(_ context.Context, _, messageID string) (engine.Rewound, []core.UserInput, error) {
	e.rewinds = append(e.rewinds, messageID)

	return engine.Rewound{At: time.Now(), MessageID: messageID}, e.held, nil
}

// TestRewind_NeedsTheEngine: an engine that is no engine.Rewinder, such as
// a subagent's, cannot go back.
func TestRewind_NeedsTheEngine(t *testing.T) {
	h := newHarness(t, fakeCaps{})
	require.ErrorIs(t, h.s.Rewind("m1"), session.ErrNoRewind)
}

func TestRewind_WaitsForAnIdleSessionAndSendsHeldTextsAgain(t *testing.T) {
	eng := &rewindingEngine{fakeEngine: newFakeEngine(fakeCaps{}), held: []core.UserInput{{ID: "earlier", Text: "a note"}}}
	s, err := session.Open(context.Background(), eng, session.Options{Settings: settings()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	h := &harness{t: t, eng: eng.fakeEngine, s: s}

	in, err := s.Submit("first")
	require.NoError(t, err)
	run := h.nextRun()
	require.ErrorIs(t, s.Rewind(in.ID), session.ErrRewindBusy, "not while the agent works")
	run.finish(core.StatusOK)
	h.until(isType[session.Idle])

	require.NoError(t, s.Rewind(in.ID))
	ev := h.until(isType[engine.Rewound]).(engine.Rewound)
	assert.Equal(t, in.ID, ev.MessageID)
	assert.Equal(t, []string{in.ID}, eng.rewinds)

	_, err = s.Submit("first, edited")
	require.NoError(t, err)
	next := h.nextRun()
	require.Len(t, next.req.Messages, 2)
	assert.Equal(t, "a note", next.req.Messages[0].Text, "what went with the message goes again first")
	assert.NotEqual(t, in.ID, next.req.Messages[0].ID)
	assert.Equal(t, "first, edited", next.req.Messages[1].Text)
}

func TestRewind_HeldOriginSurvivesResume(t *testing.T) {
	const text = "<subagent_notification>identical</subagent_notification>"
	for _, legacy := range []bool{false, true} {
		dir := t.TempDir()
		eng := &rewindingEngine{fakeEngine: newFakeEngine(fakeCaps{}), held: []core.UserInput{
			{ID: "ordinary", Text: text}, {ID: session.InjectedIDPrefix + "original", Text: text},
		}}
		opts := session.Options{Settings: settings(), SessionsDir: dir, Source: session.SourceRun}
		s, err := session.Open(t.Context(), eng, opts)
		require.NoError(t, err)
		if !legacy {
			require.NoError(t, s.Rewind("last"))
		}
		require.NoError(t, s.Close())
		if legacy {
			writeHeld(t, dir, s.ID(), text, text)
		}
		sc, _, err := session.ReadSidecar(dir, s.ID())
		require.NoError(t, err)
		assert.Equal(t, []string{text, text}, sc.Held)
		if !legacy {
			require.Len(t, sc.HeldIDs, 2)
			assert.Empty(t, sc.HeldIDs[0])
			assert.True(t, strings.HasPrefix(sc.HeldIDs[1], session.InjectedIDPrefix))
			assert.NotEqual(t, session.InjectedIDPrefix+"original", sc.HeldIDs[1])
		}
		opts.ID, opts.Resumed = s.ID(), true
		resumed, err := session.Open(t.Context(), eng, opts)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resumed.Close() })
		h := &harness{t: t, eng: eng.fakeEngine, s: resumed}
		_, err = resumed.Submit("continue")
		require.NoError(t, err)
		run := h.nextRun()
		require.Len(t, run.req.Messages, 3)
		for i, message := range run.req.Messages {
			assert.Equal(t, !legacy && i == 1, strings.HasPrefix(message.ID, session.InjectedIDPrefix))
			assert.NotEqual(t, session.InjectedIDPrefix+"original", message.ID)
			if !legacy && i == 1 {
				assert.Equal(t, sc.HeldIDs[i], message.ID)
			}
		}
		run.finish(core.StatusOK)
		h.until(isType[session.Idle])
	}
}
