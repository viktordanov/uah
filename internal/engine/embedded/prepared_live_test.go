package embedded_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A mode change while the provider is answering must not cancel the
// answer or trigger a new one. The next tool result sees the change,
// and the next submit records just one durable correction.
func TestPreparedContextLiveMode(t *testing.T) {
	gate := make(chan struct{})
	e := newEnv(t, fakellm.Reply{Commands: []string{"echo live"}, Gate: gate}, fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "again"})
	cfg := preparedConfig(e)
	if _, err := cfg.Sandbox.Wrap([]string{"/bin/sh"}); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	_, err := s.Submit("check")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	_, err = s.SetSettings(settings.WithMode(approval.ModeReadOnly))
	require.NoError(t, err)
	close(gate)
	ev.finished()
	ev.idle()
	send(t, s, ev, "again")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	require.Len(t, req[1].ToolOutputs, 1, "the pending response was kept")
	for _, r := range req[1:] {
		assert.Equal(t, 1, strings.Count(strings.Join(r.DeveloperTexts, "\n"), "Sandbox: read-only"))
	}
}
