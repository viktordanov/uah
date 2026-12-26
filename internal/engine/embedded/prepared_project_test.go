package embedded_test

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/testing/fakellm"
)

// The refusal is the only copy of the newer rules. A failed refresh
// must preserve both of them even when a summary drops the tool result.
func TestPatchRulesUnreadableAfterNotice(t *testing.T) {
	t.Parallel()

	for _, when := range []string{"reopen", "live"} {
		t.Run(when, func(t *testing.T) {
			first, second := make(chan struct{}), make(chan struct{})
			allow := sync.OnceFunc(func() { close(first) })
			finish := sync.OnceFunc(func() { close(second) })
			defer allow()
			defer finish()
			patch := applyPatch(apiPatch)[0]
			patch.Gate = first
			e := newEnv(t, patch, fakellm.Reply{Text: "paused", Gate: second}, fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "compacted"}, fakellm.Reply{Text: "continued"}, fakellm.Reply{Text: "recovered"}, fakellm.Reply{Text: "stable"})
			cfg, settings := preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace)
			setRules := func(prefix string) {
				ruleFile(t, e.Workspace, "AGENTS.md", prefix+" root")
				ruleFile(t, e.Workspace, "api/AGENTS.md", prefix+" leaf")
			}
			setRules("older")
			s, ev := preparedSession(t, cfg, settings, "")
			_, err := s.Submit("add api/new.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			setRules("last readable")
			allow()
			waitSeen(t, e.llm, 2)
			id := s.ID()
			if when == "reopen" {
				finish()
				ev.finished()
				ev.idle()
				require.NoError(t, s.Close())
				s, ev = preparedSession(t, cfg, settings, id)
			}
			setRules("\xff")
			require.NoError(t, s.Compact())
			if when == "live" {
				_, err = s.SteerNow("continue")
				require.NoError(t, err)
				waitSeen(t, e.llm, 3)
				finish()
				ev.finished()
				ev.idle()
			} else {
				send(t, s, ev, "continue")
			}
			require.NoError(t, s.Close())
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "after reopen")
			repaired := "repaired"
			if when == "reopen" {
				repaired = "last readable"
			}
			setRules(repaired)
			send(t, s, ev, "after repair")
			send(t, s, ev, "unchanged")
			req := e.llm.Requests()
			require.Len(t, req, 7)
			require.Len(t, req[1].ToolOutputs, 1)
			assert.Contains(t, req[1].ToolOutputs[0], "apply_patch paused")
			assert.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
			text := func(i int) string { return strings.Join(req[i].DeveloperTexts, "\n") }
			for _, part := range []string{"root", "leaf"} {
				assert.Contains(t, text(0), "older "+part)
				assert.Contains(t, req[1].ToolOutputs[0], "last readable "+part)
				assert.Equal(t, 1, strings.Count(text(3), "last readable "+part), part)
				assert.Greater(t, strings.LastIndex(text(3), "last readable "+part), strings.LastIndex(text(3), "older "+part))
				assert.Equal(t, 1, strings.Count(text(5), repaired+" "+part), "a repair that restores identical text needs no duplicate rule")
			}
			assert.Empty(t, req[3].ToolOutputs)
			assert.Contains(t, text(3), "Could not refresh the workspace instructions")
			assert.Contains(t, text(3), "Could not check task instructions")
			assert.Equal(t, text(3), text(4))
			assert.Equal(t, text(5), text(6))
		})
	}
}

func TestPreparedContextUnreadableProjectClear(t *testing.T) {
	t.Parallel()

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
