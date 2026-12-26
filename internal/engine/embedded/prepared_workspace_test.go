package embedded_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A relative mention belongs to its original workspace. Moving into
// that directory also changes who owns the top-level instructions.
func TestPreparedWorkspaceMove(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"different", "descend", "disabled", "branch"} {
		t.Run(action, func(t *testing.T) {
			ok := fakellm.Reply{Text: "ok"}
			e := newEnv(t, ok, ok, ok, fakellm.Reply{Text: "SUMMARY"}, ok, ok)
			original := e.Workspace
			nested := ruleFile(t, original, "api/AGENTS.md", "original policy")
			if action == "branch" {
				gitIn(t, original, "init", "-q", "-b", "start")
			}
			cfg := preparedConfig(e)
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "edit api/main.go")
			id := s.ID()
			require.NoError(t, s.Close())
			target := t.TempDir()
			switch action {
			case "descend":
				require.NoError(t, os.Remove(nested))
				target = filepath.Dir(nested)
			case "branch":
				gitIn(t, original, "branch", "-m", "other")
				target = original
			case "disabled":
				cfg.ContextPreparation = false
			}
			if action != "descend" {
				ruleFile(t, target, "AGENTS.md", "new project")
			}
			ruleFile(t, target, "api/AGENTS.md", "new nested policy")
			settings.Workspace = target
			cfg.Sandbox.Workspace = target
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "continue")
			require.NoError(t, s.Close())
			cfg.ContextPreparation = true
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "unrelated")
			require.NoError(t, s.Compact())
			send(t, s, ev, "after compact")
			send(t, s, ev, "now edit api/main.go")
			req := e.llm.Requests()
			require.Len(t, req, 6)
			notes := func(n int) string { return strings.Join(req[n].DeveloperTexts, "\n") }
			require.Contains(t, notes(0), "original policy")
			if action == "branch" {
				require.Contains(t, notes(1), "new nested policy")
				require.NotContains(t, notes(1), contextprep.WithdrawRules())
				return
			}
			for _, i := range []int{1, 2, 4} {
				require.NotContains(t, notes(i), "new nested policy")
			}
			withdrawal := strings.Index(notes(1), contextprep.WithdrawRules())
			require.Greater(t, withdrawal, strings.Index(notes(1), "original policy"))
			if action != "descend" {
				require.Greater(t, strings.LastIndex(notes(2), "new project"), withdrawal)
			}
			require.NotContains(t, notes(4), "original policy")
			require.Contains(t, notes(5), "new nested policy")
		})
	}
}

func TestPreparedWorkspaceMoveBeforeClear(t *testing.T) {
	t.Parallel()

	for _, move := range []bool{false, true} {
		name := "same"
		if move {
			name = "moved"
		}
		t.Run(name, func(t *testing.T) {
			ok := fakellm.Reply{Text: "ok"}
			e := newEnv(t, ok, ok, ok, ok)
			ruleFile(t, e.Workspace, "AGENTS.md", "old project policy")
			s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
			send(t, s, ev, "start")
			id := s.ID()
			require.NoError(t, s.Close())
			if move {
				e.Workspace = t.TempDir()
			}
			ruleFile(t, e.Workspace, "AGENTS.md", "@missing.md")
			for i := range 2 {
				s, ev = preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), id)
				if i == 0 {
					require.NoError(t, s.Clear())
				}
				send(t, s, ev, "continue")
				require.NoError(t, s.Close())
				notes := strings.Join(e.llm.Requests()[i+1].DeveloperTexts, "\n")
				require.Contains(t, notes, "Could not refresh the workspace instructions")
				require.Equal(t, !move, strings.Contains(notes, "old project policy"))
			}
			ruleFile(t, e.Workspace, "AGENTS.md", "current rules")
			s, ev = preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), id)
			send(t, s, ev, "recovered")
			require.Contains(t, strings.Join(e.llm.Requests()[3].DeveloperTexts, "\n"), "current rules")
		})
	}
}
