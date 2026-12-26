package embedded_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A repeated target gets its own current read. It must leave the
// historical budget to other scopes, including descendants.
func TestPreparedContextHistoryRuleBudget(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"new", "existing", "initially clipped", "shared parent", "alias", "hard link", "missing", "unreadable", "failed scan"} {
		t.Run(action, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"})
			cfg := preparedConfig(e)
			const full = "0123456789"
			cfg.InstructionScope.MaxBytes = len(full)
			first, other := "aaa/main.go", "bbb/new.go"
			if action == "shared parent" {
				first, other = "aaa/sub/main.go", "aaa/other/new.go"
			}
			main := ruleFile(t, e.Workspace, "aaa/AGENTS.md", full)
			next := filepath.Join(filepath.Dir(other), "AGENTS.md")
			if action == "existing" {
				require.NoError(t, os.Remove(main))
				ruleFile(t, e.Workspace, next, "old rule")
			}
			if action == "initially clipped" {
				ruleFile(t, e.Workspace, next, "new rule")
			}
			s, ev := preparedSession(t, cfg, e.settings(), "")
			send(t, s, ev, "inspect "+first+" and "+other)
			id := s.ID()
			require.NoError(t, s.Close())
			if action != "hard link" && action != "initially clipped" {
				ruleFile(t, e.Workspace, next, "new rule")
			}
			switch action {
			case "existing":
				ruleFile(t, e.Workspace, "aaa/AGENTS.md", full)
			case "alias":
				if _, err := os.Stat(filepath.Join(e.Workspace, "AAA")); err == nil {
					first = "AAA/main.go"
				}
			case "hard link":
				require.NoError(t, os.MkdirAll(filepath.Join(e.Workspace, "bbb"), 0700))
				require.NoError(t, os.Link(main, filepath.Join(e.Workspace, next)))
			case "missing":
				require.NoError(t, os.Remove(main))
			case "unreadable":
				require.NoError(t, os.WriteFile(main, []byte("\xff"), 0600))
			case "failed scan":
				// An unreadable final byte spends the whole current source
				// budget. Retrying it must not crowd out the old task.
				f, err := os.OpenFile(main, os.O_WRONLY, 0600)
				require.NoError(t, err)
				_, err = f.WriteAt([]byte("\xff"), (8<<20)-1)
				require.NoError(t, f.Close())
				require.NoError(t, err)
			}
			s, ev = preparedSession(t, cfg, e.settings(), id)
			send(t, s, ev, "continue with "+first)
			req := e.llm.Requests()
			require.Len(t, req, 2)
			notes := strings.Join(req[1].DeveloperTexts, "\n")
			if action == "hard link" {
				require.Equal(t, 2, strings.Count(notes, full), "the same file has two scopes")
			} else {
				require.Equal(t, 1, strings.Count(notes, "new rule"))
			}
			require.Equal(t, action == "unreadable" || action == "failed scan", strings.Contains(notes, "Could not check task instructions"))
			require.Equal(t, action == "missing", strings.Contains(notes, "no longer applies"))
			if action == "initially clipped" {
				require.Contains(t, strings.Join(req[0].DeveloperTexts, "\n"), "Truncated at the instruction limit")
				require.Greater(t, strings.Index(notes, "new rule"), strings.LastIndex(notes, "Truncated at the instruction limit"))
			} else {
				require.NotContains(t, notes, "Truncated at the instruction limit")
			}
		})
	}
}

// A small user task can have a large resource or hook result. On reopen,
// discover only its own paths even when the file appeared after submit.
func TestPreparedContextAttachedTaskReplay(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"hook", "MCP", "both"} {
		t.Run(action, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"})
			cfg := preparedConfig(e)
			s, ev := preparedSession(t, cfg, e.settings(), "")
			task := "Провери \"api/main.go\" and \\escaped"
			body := "hidden/last.go " + strings.Repeat("x", 1<<20)
			if action != "hook" {
				task += "\n\n<resource server=\"test\" uri=\"task\">\n" + body + "\n</resource>"
			}
			full := task
			if action != "MCP" {
				full += "\n\n" + body
			}
			_, err := s.SendWithContext(full, len(task), session.SendNow)
			require.NoError(t, err)
			ev.finished()
			ev.idle()
			id := s.ID()
			require.NoError(t, s.Close())
			ruleFile(t, e.Workspace, "api/AGENTS.md", "visible task policy")
			ruleFile(t, e.Workspace, "hidden/AGENTS.md", "attachment-only policy")
			s, ev = preparedSession(t, cfg, e.settings(), id)
			send(t, s, ev, "continue")
			req := e.llm.Requests()
			require.Len(t, req, 2)
			notes := strings.Join(req[1].DeveloperTexts, "\n")
			require.NotContains(t, notes, "attachment-only policy")
			require.Equal(t, 1, strings.Count(notes, "visible task policy"))
		})
	}
}
