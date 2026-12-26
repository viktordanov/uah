package embedded_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A resumed session can change both its host prompt and instruction
// policy. Preserve the prefix until compaction, but revoke its rules once.
func TestPreparedContextRetireRules(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                  string
		off, custom, disabled bool
	}{
		{"instructions off", true, false, false},
		{"custom prompt", false, true, false},
		{"both off", true, false, true},
		{"custom without preparation", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "four"}, fakellm.Reply{Text: "five"}, fakellm.Reply{Text: "six"})
			ruleFile(t, e.Workspace, "AGENTS.md", "ROOT RULE")
			ruleFile(t, e.Workspace, "api/AGENTS.md", "API RULE")
			cfg := preparedConfig(e)
			cfg.HostPrompt = "base"
			settings := e.settings().WithMode(approval.ModeWorkspace)
			settings.SystemPrompt = cfg.HostPrompt
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "check api/file.go")
			id := s.ID()
			require.NoError(t, s.Close())
			cfg.InstructionsOff = tc.off
			cfg.ContextPreparation = !tc.disabled
			if tc.custom {
				settings.SystemPrompt = "replacement"
			}
			ruleFile(t, e.Workspace, "api/AGENTS.md", "SECRET NEW RULE")
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "inspect api/file.go")
			send(t, s, ev, "continue")
			require.NoError(t, s.Compact())
			send(t, s, ev, "after compaction")
			require.NoError(t, s.Close())
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "after reopen")
			require.NoError(t, s.Close())
			cfg.InstructionsOff = false
			cfg.ContextPreparation = true
			settings.SystemPrompt = cfg.HostPrompt
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "check api/file.go")
			requests := e.llm.Requests()
			require.Len(t, requests, 7)
			text := func(i int) string { return strings.Join(requests[i].DeveloperTexts, "\n") }
			const withdrawal = "Earlier workspace and directory instructions no longer apply."
			assert.Contains(t, text(0), "ROOT RULE")
			assert.Contains(t, text(0), "API RULE")
			assert.True(t, strings.HasPrefix(text(1), text(0)), "keep the old request prefix")
			assert.Greater(t, strings.Index(text(1), withdrawal), strings.Index(text(1), "API RULE"))
			assert.Equal(t, text(1), text(2))
			for _, i := range []int{1, 2, 4, 5} {
				assert.Equal(t, 1, strings.Count(text(i), withdrawal), "request %d", i)
				assert.NotContains(t, text(i), "SECRET NEW RULE")
			}
			for _, i := range []int{4, 5} {
				assert.NotContains(t, text(i), "ROOT RULE")
				assert.NotContains(t, text(i), "API RULE")
			}
			assert.Contains(t, text(6), "SECRET NEW RULE")
			assert.Contains(t, text(6), "ROOT RULE")
		})
	}
}

// A failed workspace check can coexist with successful directory
// discovery. Reopening must recover paths mentioned since that check,
// ignore older opted-out mentions and withdraw the new rules once.
func TestPreparedContextReenabledFailure(t *testing.T) {
	t.Parallel()

	for _, optout := range []string{"instructions off", "custom prompt", "both off"} {
		t.Run(optout, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "off"}, fakellm.Reply{Text: "failed"}, fakellm.Reply{Text: "continued"}, fakellm.Reply{Text: "off again"}, fakellm.Reply{Text: "stable"}, fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "after compact"}, fakellm.Reply{Text: "enabled again"}, fakellm.Reply{Text: "readable"})
			ruleFile(t, e.Workspace, "AGENTS.md", "@missing.md")
			ruleFile(t, e.Workspace, "api/AGENTS.md", "verified nested rule")
			ruleFile(t, e.Workspace, "private/AGENTS.md", "disabled path only")
			cfg := preparedConfig(e)
			cfg.HostPrompt = "base"
			cfg.InstructionsOff = true
			settings := e.settings().WithMode(approval.ModeWorkspace)
			settings.SystemPrompt = cfg.HostPrompt
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "check private/file.go")
			id := s.ID()
			require.NoError(t, s.Close())
			cfg.InstructionsOff = false
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "read api/main.go and empty/main.go")
			require.NoError(t, s.Close())
			ruleFile(t, e.Workspace, "empty/AGENTS.md", "new after re-enable")
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "continue")
			require.NoError(t, s.Close())
			cfg.InstructionsOff = optout != "custom prompt"
			cfg.ContextPreparation = optout != "both off"
			if optout == "custom prompt" {
				settings.SystemPrompt = "other"
			}
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "check private/file.go")
			send(t, s, ev, "continue")
			require.NoError(t, s.Compact())
			send(t, s, ev, "after compact")
			require.NoError(t, s.Close())
			cfg.InstructionsOff = false
			cfg.ContextPreparation = true
			settings.SystemPrompt = cfg.HostPrompt
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "continue")
			ruleFile(t, e.Workspace, "missing.md", "workspace recovered")
			send(t, s, ev, "check api/main.go")
			got := e.llm.Requests()
			require.Len(t, got, 9)
			text := func(i int) string { return strings.Join(got[i].DeveloperTexts, "\n") }
			withdrawal := contextprep.WithdrawRules()
			assert.NotContains(t, text(0), withdrawal)
			assert.Contains(t, text(1), "Could not refresh the workspace instructions")
			assert.Contains(t, text(1), "verified nested rule")
			assert.Contains(t, text(2), "new after re-enable")
			assert.Greater(t, strings.LastIndex(text(3), withdrawal), strings.LastIndex(text(3), "verified nested rule"))
			assert.Equal(t, text(3), text(4))
			for _, i := range []int{3, 4, 6, 7, 8} {
				assert.Equal(t, 1, strings.Count(text(i), withdrawal), "request %d", i)
			}
			for _, i := range []int{6, 7} {
				assert.NotContains(t, text(i), "verified nested rule")
				assert.NotContains(t, text(i), "new after re-enable")
			}
			assert.NotContains(t, text(6), "Could not refresh the workspace instructions")
			assert.Contains(t, text(7), "Could not refresh the workspace instructions")
			assert.Contains(t, text(8), "workspace recovered")
			assert.Contains(t, text(8), "verified nested rule")
			for i := range got {
				assert.NotContains(t, text(i), "disabled path only", "request %d", i)
			}
		})
	}
}
