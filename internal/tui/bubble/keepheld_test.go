package bubble_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/codereview"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/bubble"
	"github.com/viktordanov/uah/internal/tui/term"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// TestTUI_ReviewFindingsSurviveARestart: a review's hand-over that was
// held when the session closed (as after /review and a quit, or after
// uah review) is restored on resume: the TUI says the findings wait, and
// the next message takes them to the agent, shown as the hand-over note
// (ledger item 166).
func TestTUI_ReviewFindingsSurviveARestart(t *testing.T) {
	llm := fakellm.New(t, fakellm.Reply{Text: "on it"})
	env := harnesstest.NewEnv(t)
	getenv := func(key string) string {
		if key == "OPENAI_API_KEY" {
			return "test-key"
		}

		return env.Getenv(key)
	}
	eng := embedded.New(embedded.Config{StateDir: env.StateDir, Provider: "openai", Getenv: getenv})
	settings := session.Settings{Provider: "openai", Model: "gpt-test", Effort: "high", Workspace: env.Workspace, BaseURL: llm.URL}
	sessionsDir := filepath.Join(env.StateDir, "sessions")
	deps := bubble.Deps{
		Open: func(ctx context.Context, id string) (*session.Session, []session.LoadedRun, error) {
			s, err := session.Open(ctx, eng, session.Options{
				ID: id, Resumed: id != "", Settings: settings, Interactive: true, Stream: true,
				SessionsDir: sessionsDir, Source: session.SourceTUI,
			})

			return s, nil, err
		},
		Sessions: func() ([]session.Info, error) { return nil, nil },
	}
	d := start(t, deps)
	d.until("the session is open", func() bool { return d.m.(bubble.Model).Exit().SessionID != "" })
	id := d.m.(bubble.Model).Exit().SessionID
	d.key('c', term.ModCtrl)
	d.waitQuit()
	handOver := codereview.ExitMessage(codereview.Output{
		OverallExplanation: "One bug.", Findings: []codereview.Finding{{Title: "[P1] Check the error", Body: "It is dropped."}},
	}, false)
	path := filepath.Join(sessionsDir, id+".uah.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var sc map[string]any
	require.NoError(t, json.Unmarshal(data, &sc))
	sc["held"] = []string{handOver}
	data, err = json.Marshal(sc)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))

	deps.SessionID = id
	d = start(t, deps)
	d.waitFor("the review's findings go to the agent with the next message")
	d.waitIdle()
	d.typeText("fix the P1")
	d.key(term.KeyEnter, 0)
	d.waitFor("• on it")
	assert.Contains(t, d.view(), "the review went to the main agent with this message")
	reqs := llm.Requests()
	require.NotEmpty(t, reqs)
	texts := reqs[len(reqs)-1].UserTexts
	require.Len(t, texts, 2, "the hand-over, then the message")
	assert.True(t, strings.Contains(texts[0], "User initiated a review task") && strings.Contains(texts[0], "Check the error"), "the findings went with the message")
	assert.Equal(t, "fix the P1", texts[1])
	d.waitIdle()
	d.typeText("/quit")
	d.key(term.KeyEnter, 0)
	d.waitQuit()
}
