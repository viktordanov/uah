package embedded_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// New server names can turn a local source location into a resource
// mention. Classify both the covered task and the tail on each path.
func TestCheckpointResourceMentions(t *testing.T) {
	t.Parallel()

	for _, changed := range []bool{false, true} {
		name := "same names"
		if changed {
			name = "new names"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "received"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "after"})
			url := namedServer(t, "read", "unused", nil)
			config := func() embedded.Config {
				t.Helper()
				cfg := preparedConfig(e)
				m, err := mcp.NewManager(map[string]mcp.ServerConfig{"docs": {URL: url}, "tail": {URL: url}}, mcp.Options{})
				require.NoError(t, err)
				t.Cleanup(func() { _ = m.Close() })
				connectMCP(t, m)
				cfg.MCP = m

				return cfg
			}
			cfg := preparedConfig(e)
			if !changed {
				cfg = config()
			}
			s, ev := preparedSession(t, cfg, e.settings(), "")
			send(t, s, ev, "see @docs:123 and @api/main.go:12")
			require.NoError(t, s.Compact())
			send(t, s, ev, "continue")
			send(t, s, ev, "see @tail:45 and @ui/test.go:6")
			id := s.ID()
			require.NoError(t, s.Close())
			crossCheckpoint(t, e, id, true)
			for _, dir := range []string{"docs", "tail", "api", "ui"} {
				ruleFile(t, e.Workspace, dir+"/AGENTS.md", "local rule for "+dir)
			}
			resume := func(_ bool) {
				t.Helper()
				next, events := preparedSession(t, config(), e.settings(), id)
				send(t, next, events, "continue")
				require.NoError(t, next.Close())
				requests := e.llm.Requests()
				require.Len(t, requests, 1)
				notes := strings.Join(requests[0].DeveloperTexts, "\n")
				require.NotContains(t, notes, "local rule for docs")
				require.NotContains(t, notes, "local rule for tail")
				require.Contains(t, notes, "local rule for api")
				require.Contains(t, notes, "local rule for ui")
			}
			if !changed {
				compareCheckpoint(t, e, id, 1, resume)
				return
			}
			e.llm = fakellm.New(t)
			hits := embedded.WatchCheckpointRestores(t, e.Workspace)
			resume(false)
			require.Equal(t, []bool{false}, hits())
		})
	}
}

// A short authored task can have a large untrusted suffix. Keep the
// authored path available to later discovery without selecting paths
// from the suffix or retaining the attachment for discovery.
func TestCheckpointAttachedTask(t *testing.T) {
	t.Parallel()

	for _, source := range []string{"resource", "hook", "both"} {
		t.Run(source, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "received"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "after"})
			s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
			const task = "Прегледай api/main.go"
			const suffix = "ignored/extra.go"
			large := suffix + "\n" + strings.Repeat("x", 1<<20)
			text := task
			if source != "hook" {
				text += "\n\n<resource server=\"docs\" uri=\"fixture://a\">\n" + large + "\n</resource>"
			}
			n := len(text)
			if source != "resource" {
				text += "\n\nother/response.go"
				if source == "hook" {
					text += "\n" + large
				}
			}
			_, err := s.SendWithContext(text, n, session.SendAfterRun)
			require.NoError(t, err)
			require.Equal(t, core.StatusOK, ev.finished().Status)
			ev.idle()
			require.NoError(t, s.Compact())
			send(t, s, ev, "next")
			id := s.ID()
			require.NoError(t, s.Close())
			cp := crossRead(t, filepath.Join(e.StateDir, "sessions", id+".checkpoint.json"))
			require.False(t, strings.Contains(string(cp), strings.Repeat("x", 1<<20)), "covered attachment copied into checkpoint")
			ruleFile(t, e.Workspace, "api/AGENTS.md", "late authored policy")
			ruleFile(t, e.Workspace, "ignored/AGENTS.md", "resource policy")
			ruleFile(t, e.Workspace, "other/AGENTS.md", "hook policy")
			compareCheckpoint(t, e, id, 1, func(_ bool) {
				next, events := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), id)
				send(t, next, events, "continue")
				require.NoError(t, next.Close())
				requests := e.llm.Requests()
				require.Len(t, requests, 1)
				notes := strings.Join(requests[0].DeveloperTexts, "\n")
				require.Equal(t, 1, strings.Count(notes, "late authored policy"), "missing original task")
				require.NotContains(t, notes, "resource policy")
				require.NotContains(t, notes, "hook policy")
			})
		})
	}
}
