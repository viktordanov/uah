package app_test

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/app"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// TestSetup_RefusesAReviewer: a /review's reviewer does not resume, since
// it would come back with uah's prompt and write tools; the refusal names
// the session its findings went to.
func TestSetup_RefusesAReviewer(t *testing.T) {
	_, in := setupEnv(t)
	t.Setenv("OPENAI_API_KEY", "test-key")
	llm := fakellm.New(t)
	in.Provider, in.Model, in.BaseURL = "openai", "gpt-test", llm.URL
	res, err := app.Setup(context.Background(), in, io.Discard)
	require.NoError(t, err)
	opts := res.Options
	opts.ID, opts.Source, opts.Parent, opts.Review = session.NewSubagentID(), session.SourceSubagent, "11111111-2222-4333-8444-555555555555", true
	s, err := session.Open(context.Background(), res.Engine, opts)
	require.NoError(t, err)
	require.NoError(t, s.Close())

	in.SessionRef = opts.ID
	_, err = app.Setup(context.Background(), in, io.Discard)
	require.Error(t, err)
	assert.Equal(t, "session "+opts.ID+" is a /review's reviewer, which cannot be resumed: it would no longer be read-only. "+
		"Session 11111111-2222-4333-8444-555555555555 ran the review, and gets its findings when it answered; continue there: uah exec --state-dir '"+in.StateDir+
		"' -s 11111111-2222-4333-8444-555555555555", err.Error(), "the state directory, not the default")
	assert.Empty(t, llm.Requests())

	report, err := app.Inspect(context.Background(), in)
	require.NoError(t, err, "inspecting its settings opens nothing, so it is not refused")
	assert.NotEmpty(t, report)
}
