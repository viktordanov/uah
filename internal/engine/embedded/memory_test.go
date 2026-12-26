package embedded_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/agents"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// The auto-reviewer's reset and the subagent manager's settings callback
// both used to keep the last run alive. Attach a real manager even though
// this conversation never spawns a child.
func TestEmbedded_FinishedRunIsFreed(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"})
	reachable := embedded.WatchRuns(t, e.Workspace)
	mgr := agents.New(agents.Config{MaxDepth: 1})
	eng := embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, Subagents: mgr})
	t.Cleanup(func() { _ = eng.Close() })
	opts := session.Options{Settings: e.settings(), Interactive: true}
	mgr.Bind(eng, opts)
	s, err := session.Open(context.Background(), eng, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}

	for _, text := range []string{"first", "second", "third"} {
		_, err := s.Submit(text)
		require.NoError(t, err)
		ev.idle()
	}

	require.Len(t, e.llm.Requests(), 3)
	assert.False(t, eng.HoldsConversation(s.ID()), "the idle context meter needs counts only")
	_, ok := s.ContextUsage()
	assert.True(t, ok, "/context still works after idle")
	assert.Eventually(t, func() bool { return reachable() == 0 }, waitTimeout, 10*time.Millisecond,
		"the finished runs are freed while the session stays open")
}
