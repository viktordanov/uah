package embedded_test

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A disabled run can have startup tasks and live steers. They remain in
// history, but neither supplies paths for a later unrelated continuation.
func TestPreparedContextDisabledTasks(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	finish := sync.OnceFunc(func() { close(gate) })
	defer finish()
	e := newEnv(t, fakellm.Reply{Text: "initial"}, waitingTool(gate), fakellm.Reply{Text: "disabled"}, fakellm.Reply{Text: "still off"}, fakellm.Reply{Text: "enabled"}, fakellm.Reply{Text: "reopened"}, fakellm.Reply{Text: "explicit"})
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "inspect prior/one.go")
	id := s.ID()
	require.NoError(t, s.Close())
	cfg.ContextPreparation = false
	s, ev = preparedSession(t, cfg, settings, id)
	_, err := s.Submit("inspect private/one.go")
	require.NoError(t, err)
	waitSeen(t, e.llm, 2)
	_, err = s.SteerNow("also live/two.go")
	require.NoError(t, err)
	finish()
	ev.finished()
	ev.idle()
	send(t, s, ev, "later private/other.go")
	require.NoError(t, s.Close())
	ruleFile(t, e.Workspace, "prior/AGENTS.md", "old enabled path")
	ruleFile(t, e.Workspace, "private/AGENTS.md", "disabled path only")
	ruleFile(t, e.Workspace, "live/AGENTS.md", "disabled steer only")
	cfg.ContextPreparation = true
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "continue")
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "again")
	send(t, s, ev, "read private/one.go and live/two.go")
	req := e.llm.Requests()
	require.Len(t, req, 7)
	for _, i := range []int{1, 2, 3} {
		assert.Equal(t, req[0].DeveloperTexts, req[i].DeveloperTexts, "the disabled period adds no guidance")
	}
	assert.Contains(t, req[4].UserTexts, "also live/two.go")
	assert.Equal(t, req[3].Input, req[4].Input[:len(req[3].Input)], "cached prefix unchanged")
	text := func(i int) string { return strings.Join(req[i].DeveloperTexts, "\n") }
	for _, i := range []int{4, 5} {
		assert.Contains(t, text(i), "old enabled path")
		assert.NotContains(t, text(i), "disabled path only")
		assert.NotContains(t, text(i), "disabled steer only")
	}
	assert.Equal(t, 1, strings.Count(text(6), "disabled path only"))
	assert.Equal(t, 1, strings.Count(text(6), "disabled steer only"))
}

// The withdrawn worker is still inside a non-cancellable probe. The
// next steer must be deliverable before that probe exits.
func TestPreparedContextWithdrawSteer(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	finish := sync.OnceFunc(func() { close(gate) })
	defer finish()
	e := newEnv(t, waitingTool(gate), fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "again"})
	cfg, arm, wait, resume := gatedProbe(t, e)
	defer resume()
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := openInteractivePrepared(t, cfg, settings)
	_, err := s.Submit("initial")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "needed")
	ruleFile(t, e.Workspace, "private/AGENTS.md", "withdrawn only")
	arm()
	first, err := s.SteerNow("drop api/one.go and private/one.go")
	require.NoError(t, err)
	wait()
	next, err := s.SteerNow("keep api/two.go")
	require.NoError(t, err)
	ok, err := s.Withdraw(first.ID)
	require.NoError(t, err)
	require.True(t, ok)
	ev.until("next steer sent", func(event core.Event) bool {
		sent, ok := event.(session.InputSent)
		return ok && slices.Contains(sent.IDs, next.ID)
	})
	resume()
	finish()
	ev.finished()
	ev.idle()
	id := s.ID()
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "continue")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	for _, r := range req[1:] {
		assert.NotContains(t, r.UserTexts, first.Text)
		assert.Contains(t, r.UserTexts, next.Text)
		text := strings.Join(r.DeveloperTexts, "\n")
		assert.Equal(t, 1, strings.Count(text, "needed"))
		assert.NotContains(t, text, "withdrawn only")
	}
}
