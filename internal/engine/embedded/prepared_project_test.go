package embedded_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestPreparedContextUnreadableProjectClear(t *testing.T) {
	for _, when := range []string{"idle", "reopen", "live"} {
		t.Run(when, func(t *testing.T) {
			gate := make(chan struct{})
			finish := sync.OnceFunc(func() { close(gate) })
			defer finish()
			second := fakellm.Reply{Text: "corrected"}
			if when == "live" {
				second = waitingTool(gate)
			}
			e := newEnv(t, fakellm.Reply{Text: "start"}, second)
			root := ruleFile(t, e.Workspace, "AGENTS.md", "startup instructions")
			cfg := preparedConfig(e)
			settings := e.settings().WithMode(approval.ModeWorkspace)
			settings.SystemPrompt = instructions.HostPrompt("custom base", "## "+root+"\n\nstartup instructions", "")
			cfg.HostPrompt, cfg.InstructionFiles = settings.SystemPrompt, []string{root}
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "start")
			ruleFile(t, e.Workspace, "AGENTS.md", "last readable instructions")
			_, err := s.Submit("second")
			require.NoError(t, err)
			waitSeen(t, e.llm, 2)
			if when != "live" {
				ev.finished()
				ev.idle()
			}
			id := s.ID()
			if when == "reopen" {
				require.NoError(t, s.Close())
				s, ev = preparedSession(t, cfg, settings, id)
			}
			ruleFile(t, e.Workspace, "AGENTS.md", "\xff")
			require.NoError(t, s.Clear())
			if when == "live" {
				finish()
				ev.finished()
				ev.idle()
			} else {
				send(t, s, ev, "after clear")
			}
			require.NoError(t, s.Close())
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "after reopen")
			ruleFile(t, e.Workspace, "AGENTS.md", "last readable instructions")
			send(t, s, ev, "recovered")
			send(t, s, ev, "stable")
			req := e.llm.Requests()
			require.Len(t, req, 6)
			for i, r := range req[2:] {
				assert.NotContains(t, r.UserTexts, "start")
				assert.NotContains(t, r.UserTexts, "second")
				text := strings.Join(r.DeveloperTexts, "\n")
				assert.Equal(t, 1, strings.Count(text, "last readable instructions"), "request %d", i+3)
				assert.Equal(t, 1, strings.Count(text, "Could not refresh the workspace instructions"))
			}
			assert.Equal(t, req[2].DeveloperTexts, req[3].DeveloperTexts)
			assert.Contains(t, strings.Join(req[4].DeveloperTexts, "\n"), "checked successfully")
			assert.Equal(t, req[4].DeveloperTexts, req[5].DeveloperTexts)
		})
	}
}
