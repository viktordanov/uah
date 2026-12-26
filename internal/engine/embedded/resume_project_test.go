package embedded_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A checkpoint can cover the opening settings and the baseline even
// though the model received the project text only in its host prompt.
// Reopening rebuilds that prompt and must not lose a verified include.
func TestCheckpointStartupInstructions(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"user inside workspace", "missing", "clear after failure", "after clear", "unchanged clear", "new workspace", "removed", "unchanged", "off before checkpoint", "off after checkpoint"} {
		t.Run(kind, func(t *testing.T) {
			ok := fakellm.Reply{Text: "ok"}
			replies := []fakellm.Reply{ok, {Text: "SUMMARY"}, ok}
			switch kind {
			case "after clear", "unchanged clear", "off before checkpoint":
				replies = append([]fakellm.Reply{ok}, replies...)
			case "off after checkpoint":
				replies = append(replies, ok)
			}
			e := newEnv(t, replies...)
			const policy = "verified startup fixture"
			const earlier = "older project instructions before clear"
			root := ruleFile(t, e.Workspace, "AGENTS.md", "@guide.md")
			guide := ruleFile(t, e.Workspace, "guide.md", policy)
			var user []string
			if kind == "user inside workspace" {
				user = []string{ruleFile(t, e.Workspace, ".codex/AGENTS.md", "old user policy")}
			}
			open := func(id string) (*session.Session, *events) {
				t.Helper()
				cfg, settings := projectSetup(t, e, user...)

				return preparedSession(t, cfg, settings, id)
			}
			id := ""
			if kind == "after clear" || kind == "unchanged clear" {
				if kind == "after clear" {
					ruleFile(t, e.Workspace, "guide.md", earlier)
				}
				old, events := open("")
				send(t, old, events, "before")
				id = old.ID()
				require.NoError(t, old.Close())
				ruleFile(t, e.Workspace, "guide.md", policy)
			}
			s, ev := open(id)
			if id != "" {
				require.NoError(t, s.Clear())
			}
			send(t, s, ev, "start")
			start := e.llm.Requests()
			first := start[len(start)-1]
			require.Contains(t, first.System, policy)
			// A changed digest needs one verified correction on reset,
			// even when startup also displays the new file. An unchanged
			// policy should be recoverable from the new baseline alone.
			atReset := workspaceUpdates(first.DeveloperTexts)
			if kind == "after clear" {
				require.Len(t, atReset, 1)
				require.Contains(t, atReset[0], "Project source version")
				require.Contains(t, atReset[0], policy)
				require.NotContains(t, atReset[0], earlier)
			} else {
				require.Empty(t, atReset)
			}
			disabled := func() (*session.Session, *events) {
				t.Helper()
				require.NoError(t, os.Remove(guide))
				cfg, settings := projectSetup(t, e)
				cfg.ContextPreparation = false
				next, events := preparedSession(t, cfg, settings, id)
				send(t, next, events, "with preparation disabled")

				return next, events
			}
			if kind == "off before checkpoint" {
				id = s.ID()
				require.NoError(t, s.Close())
				s, ev = disabled()
			}
			require.NoError(t, s.Compact())
			send(t, s, ev, "continue")
			id = s.ID()
			require.NoError(t, s.Close())
			switch kind {
			case "missing", "clear after failure", "after clear", "unchanged clear":
				require.NoError(t, os.Remove(guide))
			case "off after checkpoint":
				off, _ := disabled()
				require.NoError(t, off.Close())
			case "new workspace":
				e.Workspace = t.TempDir()
				ruleFile(t, e.Workspace, "AGENTS.md", "@guide.md")
			case "removed":
				require.NoError(t, os.Remove(root))
			case "user inside workspace":
				ruleFile(t, e.Workspace, ".codex/AGENTS.md", "new user policy")
			}
			runs := 2
			if kind == "clear after failure" {
				// The clear writes a new checkpoint. Compare the first
				// recovery against its original full replay independently.
				runs = 1
			}
			compareCheckpoint(t, e, id, runs, func(_ bool) {
				e.llm.Script(ok, ok)
				for range runs {
					s, ev = open(id)
					if kind == "clear after failure" {
						require.NoError(t, s.Clear())
					}
					send(t, s, ev, "again")
					require.NoError(t, s.Close())
				}
				requests := e.llm.Requests()
				require.Len(t, requests, runs)
				for _, r := range requests {
					notes := strings.Join(r.DeveloperTexts, "\n")
					switch kind {
					case "missing", "clear after failure", "after clear", "unchanged clear":
						require.NotContains(t, r.System, policy)
						require.NotContains(t, notes, earlier)
						require.Equal(t, 1, strings.Count(notes, policy), "the original instruction must survive exactly once")
						require.Contains(t, notes, "Could not refresh the workspace instructions")
					case "user inside workspace":
						require.Contains(t, r.System, "new user policy")
						require.NotContains(t, r.System, "old user policy")
						require.NotContains(t, notes, "user policy")
						require.Equal(t, 1, strings.Count(notes, policy))
					case "unchanged":
						require.Contains(t, r.System, policy)
						require.NotContains(t, notes, policy)
					default:
						require.NotContains(t, r.System, policy)
						require.NotContains(t, notes, policy)
						if strings.HasPrefix(kind, "off ") {
							require.Contains(t, notes, "No verified copy")
						}
					}
				}
			})
		})
	}
}
