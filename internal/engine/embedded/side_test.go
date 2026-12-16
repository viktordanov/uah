package embedded

import (
	"context"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

func TestAnswerSideCodexBoundedAndIndependent(t *testing.T) {
	env := harnesstest.NewEnv(t)
	e := New(Config{Provider: "openai-codex", StateDir: env.StateDir, Getenv: env.Getenv})
	srv := fakellm.New(t,
		fakellm.Reply{Text: "a" + strings.Repeat("🍋", engine.SideAnswerBytes), TurnState: "ignore this"},
		fakellm.Reply{Fail: 400, FailBody: "echo private prompt"},
		fakellm.Reply{Text: "ignored", Calls: []fakellm.Call{{Name: "Bash", Args: "{}"}}},
		fakellm.Reply{Text: strings.Repeat("x", sideResponseBytes+1)},
	)
	ask := func(ctx context.Context) (string, error) {
		return e.AnswerSide(ctx, "openai-codex", srv.URL, "gpt-test", engine.SideInput{Question: "private prompt"})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := ask(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, srv.Requests())
	a, err := ask(t.Context())
	require.NoError(t, err)
	assert.LessOrEqual(t, len(a), engine.SideAnswerBytes)
	assert.True(t, strings.HasSuffix(a, "…") && utf8.ValidString(a))
	for _, name := range []string{"provider echo", "unsolicited tool", "oversized response"} {
		a, err = ask(t.Context())
		require.Error(t, err, "%s returned %d bytes after %d requests", name, len(a), len(srv.Requests()))
		assert.Empty(t, a)
		assert.NotContains(t, err.Error(), "private prompt")
	}
	reqs := srv.Requests()
	require.Len(t, reqs, 4)
	for i, req := range reqs {
		assert.Zero(t, srv.Arrivals()[i].Socket)
		assert.Empty(t, req.CacheKey)
		assert.Empty(t, req.Tools)
		assert.Empty(t, req.TurnState)
		assert.Equal(t, []string{"private prompt"}, req.UserTexts)
	}
	_, err = os.Stat(env.StateDir)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestSideInputBounds(t *testing.T) {
	for _, in := range []engine.SideInput{
		{}, {Question: strings.Repeat("q", engine.SideQuestionBytes+1)},
		{Question: "q", Pairs: []engine.SideMessage{{Text: "q"}}},
		{Question: "q", Pairs: []engine.SideMessage{{Text: "a", Assistant: true}, {Text: "q"}}},
		{Question: "q", Pairs: make([]engine.SideMessage, engine.SideMessages+2)},
		{Question: "q", Excerpt: []engine.SideMessage{{Text: strings.Repeat("x", engine.SideExcerptBytes+1)}}},
		{Question: "q", Pairs: []engine.SideMessage{{Text: strings.Repeat("x", engine.SideHistoryBytes)}, {Text: "a", Assistant: true}}},
	} {
		_, err := sideInput(in)
		assert.Error(t, err)
	}
}
