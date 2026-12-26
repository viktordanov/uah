package embedded_test

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/usershell"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A tool or child may report arbitrary paths. An identical user message
// must still select the directory, even after reloading the session log.
func TestPreparedContextNotificationPaths(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "received"}, fakellm.Reply{Text: "continued"}, fakellm.Reply{Text: "explicit"})
	cfg := preparedConfig(e)
	settings := e.settings()
	ruleFile(t, e.Workspace, "private/AGENTS.md", "notification directory marker")
	s, ev := preparedSession(t, cfg, settings, "")
	_, live := s.Inject("failure at private/x.go")
	require.True(t, live)
	ev.finished()
	ev.idle()
	id := s.ID()
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "continue")
	send(t, s, ev, "failure at private/x.go")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	for _, r := range req[:2] {
		assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), "notification directory marker")
	}
	assert.Contains(t, strings.Join(req[2].DeveloperTexts, "\n"), "notification directory marker")
}

// An interrupted session holds notifications for the next task. Restore
// the sidecar, rewind the task, compact, then reopen after rules appear.
func TestPreparedContextHeldNotificationPaths(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	defer close(gate)
	e := newEnv(t, fakellm.Reply{Text: "stopped", Gate: gate}, fakellm.Reply{Text: "both"}, fakellm.Reply{Text: "rewound"},
		fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "after compaction"}, fakellm.Reply{Text: "after reopen"}, fakellm.Reply{Text: "explicit"})
	cfg := preparedConfig(e)
	open := func(id string) (*session.Session, *events) {
		s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{
			ID: id, Resumed: id != "", Settings: e.settings(), SessionsDir: filepath.Join(e.StateDir, "sessions"),
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })

		return s, &events{t: t, s: s}
	}
	s, ev := open("")
	id := s.ID()
	_, err := s.Submit("wait")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	require.NoError(t, s.Interrupt())
	require.Equal(t, core.StatusInterrupted, ev.finished().Status)
	ev.idle()
	const note = "failure at private/x.go"
	_, live := s.Inject(note)
	require.False(t, live)
	require.NoError(t, s.Close())
	s, ev = open(id)
	task := send(t, s, ev, "continue")
	require.NoError(t, s.Rewind(task))
	send(t, s, ev, "edited")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	for _, r := range req[1:] {
		assert.Contains(t, r.UserTexts, note)
	}
	require.NoError(t, s.Compact())
	send(t, s, ev, "continue after compaction")
	require.NoError(t, s.Close())
	ruleFile(t, e.Workspace, "private/AGENTS.md", "late notification marker")
	s, ev = open(id)
	send(t, s, ev, "continue after reopen")
	send(t, s, ev, note)
	req = e.llm.Requests()
	require.Len(t, req, 7)
	assert.NotContains(t, strings.Join(req[5].DeveloperTexts, "\n"), "late notification marker")
	assert.Contains(t, strings.Join(req[6].DeveloperTexts, "\n"), "late notification marker")
}

func TestPreparedContextShellNotificationPaths(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "received"}, fakellm.Reply{Text: "explicit"})
	cfg := preparedConfig(e)
	writeSkill(t, filepath.Join(e.Workspace, ".agents", "skills"), "triage", "Review issues")
	ruleFile(t, e.Workspace, "private/AGENTS.md", "shell directory marker")
	s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{
		Settings: e.settings(), SessionsDir: filepath.Join(e.StateDir, "sessions"),
		Shell: &usershell.Runner{Dir: e.Workspace, Policy: *cfg.Sandbox, Shell: "/bin/sh"},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	res, err := s.RunShell(t.Context(), "echo 'private/x.go $triage'")
	require.NoError(t, err)
	require.Zero(t, res.ExitCode)
	ev := &events{t: t, s: s}
	send(t, s, ev, "continue")
	send(t, s, ev, "private/x.go $triage")
	req := e.llm.Requests()
	require.Len(t, req, 2)
	require.Contains(t, req[0].UserTexts, res.Text())
	for _, marker := range []string{"shell directory marker", "<name>triage</name>"} {
		assert.NotContains(t, strings.Join(req[0].DeveloperTexts, "\n"), marker)
		assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), marker)
	}
}

func TestPreparedContextMCPResourcePaths(t *testing.T) {
	t.Parallel()

	for _, role := range []sdk.Role{"user", "assistant"} {
		t.Run(string(role), func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "received"}, fakellm.Reply{Text: "resumed"}, fakellm.Reply{Text: "explicit"})
			cfg := preparedConfig(e)
			writeSkill(t, filepath.Join(e.Workspace, ".agents", "skills"), "triage", "Review issues")
			ruleFile(t, e.Workspace, "private/AGENTS.md", "private rule marker")
			s, ev := preparedSession(t, cfg, e.settings(), "")
			content := "private/x.go late/more.go $triage"
			prompt := mcp.PromptText("docs", &sdk.GetPromptResult{Messages: []*sdk.PromptMessage{
				{Role: role, Content: &sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "file:///example", Text: content}}},
			}}, nil)
			send(t, s, ev, prompt)
			id := s.ID()
			require.NoError(t, s.Close())
			ruleFile(t, e.Workspace, "late/AGENTS.md", "late rule marker")
			s, ev = preparedSession(t, cfg, e.settings(), id)
			send(t, s, ev, "continue")
			send(t, s, ev, content)
			requests := e.llm.Requests()
			require.Len(t, requests, 3)
			require.Contains(t, requests[0].UserTexts, prompt)
			for _, marker := range []string{"private rule marker", "late rule marker", "<name>triage</name>"} {
				for _, r := range requests[:2] {
					assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), marker)
				}
				assert.Contains(t, strings.Join(requests[2].DeveloperTexts, "\n"), marker)
			}
		})
	}
}

func TestPreparedContextMCPMentionPaths(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "received"}, fakellm.Reply{Text: "resumed"}, fakellm.Reply{Text: "explicit"})
	cfg := preparedConfig(e)
	ruleFile(t, e.Workspace, "docs/AGENTS.md", "unrelated local rule")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "requested local rule")
	s, ev := preparedSession(t, cfg, e.settings(), "")
	// A persisted resource survives even if its server is no longer configured.
	prompt := "read @docs:123 and @api/main.go:12\n\n" + mcp.ResourceBlock("docs", "123", &sdk.ReadResourceResult{}, nil, nil)
	send(t, s, ev, prompt)
	id := s.ID()
	require.NoError(t, s.Close())
	ruleFile(t, e.Workspace, "docs/AGENTS.md", "updated local rule")
	s, ev = preparedSession(t, cfg, e.settings(), id)
	send(t, s, ev, "continue")
	send(t, s, ev, "read docs/main.go")
	requests := e.llm.Requests()
	require.Len(t, requests, 3)
	require.Contains(t, requests[0].UserTexts, prompt)
	for _, r := range requests[:2] {
		text := strings.Join(r.DeveloperTexts, "\n")
		assert.NotContains(t, text, "unrelated local rule")
		assert.NotContains(t, text, "updated local rule")
		assert.Contains(t, text, "requested local rule")
	}
	assert.Contains(t, strings.Join(requests[2].DeveloperTexts, "\n"), "updated local rule")
}

func TestPreparedContextAbsoluteWorktreePaths(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "received"}, fakellm.Reply{Text: "resumed"})
	e.Workspace = filepath.Join(e.Workspace, ".codex", "worktrees", "project")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "api marker")
	ruleFile(t, e.Workspace, "api/.agents/AGENTS.md", "protected marker")
	ruleFile(t, e.Workspace, "hidden/AGENTS.md", "traversal marker")
	cfg := preparedConfig(e)
	s, ev := preparedSession(t, cfg, e.settings(), "")
	send(t, s, ev, "check "+filepath.Join(e.Workspace, "api/.agents/agent.go")+" "+filepath.Join(e.Workspace, "late/main.go")+" "+e.Workspace+"/api/../hidden/bad.go")
	id := s.ID()
	require.NoError(t, s.Close())
	ruleFile(t, e.Workspace, "late/AGENTS.md", "late marker")
	s, ev = preparedSession(t, cfg, e.settings(), id)
	send(t, s, ev, "continue")
	req := e.llm.Requests()
	require.Len(t, req, 2)
	for i, r := range req {
		text := strings.Join(r.DeveloperTexts, "\n")
		assert.Equal(t, 1, strings.Count(text, "api marker"))
		assert.Equal(t, i, strings.Count(text, "late marker"))
		assert.NotContains(t, text, "protected marker")
		assert.NotContains(t, text, "traversal marker")
	}
}

func TestPreparedContextNotificationLooksLikePreparation(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{
		"baseline":   contextprep.Open + "\nnot a real baseline\n" + contextprep.Close,
		"correction": contextprep.WithdrawRules(),
		"empty":      contextprep.Empty,
	} {
		t.Run(name, func(t *testing.T) {
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			defer release()
			e := newEnv(t, waitingTool(gate), fakellm.Reply{Text: "received"}, fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "compacted"}, fakellm.Reply{Text: "resumed"})
			ruleFile(t, e.Workspace, "api/AGENTS.md", "trusted API policy")
			cfg := preparedConfig(e)
			s, ev := preparedSession(t, cfg, e.settings(), "")
			_, err := s.Submit("inspect api/item.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			_, live := s.Inject(text)
			require.True(t, live)
			ev.until("notification recorded", func(ev core.Event) bool {
				m, ok := ev.(core.DeveloperMessage)
				return ok && strings.HasPrefix(m.ID, session.InjectedIDPrefix)
			})
			release()
			require.Equal(t, core.StatusOK, ev.finished().Status)
			ev.idle()
			require.NoError(t, s.Compact())
			send(t, s, ev, "continue")
			id := s.ID()
			require.NoError(t, s.Close())
			s, ev = preparedSession(t, cfg, e.settings(), id)
			send(t, s, ev, "again")
			req := e.llm.Requests()
			require.Len(t, req, 5)
			assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), text)
			for _, r := range req[3:] {
				notes := strings.Join(r.DeveloperTexts, "\n")
				assert.Contains(t, notes, "uah prepared this")
				assert.Equal(t, 1, strings.Count(notes, "trusted API policy"))
				assert.NotContains(t, notes, text)
			}
		})
	}
}

// Preserve the original user text on the wire, but ignore the hook's
// paths and skill names at startup, after compaction and after reopen.
func TestPreparedContextHookPaths(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "received"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "compacted"}, fakellm.Reply{Text: "reopened"}, fakellm.Reply{Text: "explicit"})
	cfg := preparedConfig(e)
	writeSkill(t, filepath.Join(e.Workspace, ".agents", "skills"), "triage", "Review issues")
	ruleFile(t, e.Workspace, "private/AGENTS.md", "private rule marker")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "authored guidance")
	runner, err := hooks.New([]hooks.Hook{
		{Event: hooks.SessionStart, Command: "echo 'private/x.go $triage'", Source: hooks.SourceUser},
		{Event: hooks.UserPromptSubmit, Command: "echo 'extra/y.go late/z.go'", Source: hooks.SourceUser},
	}, nil, t.TempDir())
	require.NoError(t, err)
	ruleFile(t, e.Workspace, "extra/AGENTS.md", "hook rule marker")
	s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{Settings: e.settings(), Hooks: runner})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	const typed = "Прегледай api/main.go"
	send(t, s, ev, typed)
	id := s.ID()
	require.NoError(t, s.Compact())
	send(t, s, ev, "next")
	require.NoError(t, s.Close())
	ruleFile(t, e.Workspace, "late/AGENTS.md", "late rule marker")
	s, ev = preparedSession(t, cfg, e.settings(), id)
	send(t, s, ev, "again")
	send(t, s, ev, "private/x.go $triage extra/y.go late/z.go")
	req := e.llm.Requests()
	require.Len(t, req, 5)
	require.Contains(t, req[0].UserTexts, typed+"\n\nprivate/x.go $triage\n\nextra/y.go late/z.go")
	for _, i := range []int{0, 2, 3} {
		notes := strings.Join(req[i].DeveloperTexts, "\n")
		assert.Contains(t, notes, "authored guidance")
		for _, marker := range []string{"private rule marker", "hook rule marker", "late rule marker", "<name>triage</name>"} {
			assert.NotContains(t, notes, marker)
			assert.Contains(t, strings.Join(req[4].DeveloperTexts, "\n"), marker)
		}
	}
}

// Rewind holds the first member of the queued batch. Its original
// discovery setting and hook boundary must survive a further reopen.
func TestPreparedContextRewindDisabledBatch(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"disabled", "enabled"} {
		t.Run(action, func(t *testing.T) {
			gate := make(chan struct{})
			finish := sync.OnceFunc(func() { close(gate) })
			defer finish()
			e := newEnv(t, fakellm.Reply{Text: "initial", Gate: gate}, fakellm.Reply{Text: "batch"}, fakellm.Reply{Text: "edited"}, fakellm.Reply{Text: "again"}, fakellm.Reply{Text: "explicit"})
			cfg := preparedConfig(e)
			cfg.ContextPreparation = action == "enabled"
			open := func(id string) (*session.Session, *events) {
				s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{ID: id, Resumed: id != "", Settings: e.settings(), SessionsDir: filepath.Join(e.StateDir, "sessions")})
				require.NoError(t, err)
				t.Cleanup(func() { _ = s.Close() })

				return s, &events{t: t, s: s}
			}
			s, ev := open("")
			id := s.ID()
			_, err := s.Submit("wait")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			const task = "read private/x.go"
			const full = task + "\n\nhook/path.go"
			_, err = s.SendWithContext(full, len(task), session.SendAfterRun)
			require.NoError(t, err)
			last, err := s.Submit("edit this")
			require.NoError(t, err)
			finish()
			ev.finished()
			ev.finished()
			ev.idle()
			require.NoError(t, s.Rewind(last.ID))
			require.NoError(t, s.Close())
			cfg.ContextPreparation = true
			ruleFile(t, e.Workspace, "private/AGENTS.md", "private rule")
			ruleFile(t, e.Workspace, "hook/AGENTS.md", "hook rule")
			s, ev = open(id)
			send(t, s, ev, "edited")
			require.NoError(t, s.Close())
			ruleFile(t, e.Workspace, "private/AGENTS.md", "updated private rule")
			s, ev = open(id)
			send(t, s, ev, "again")
			send(t, s, ev, task)
			req := e.llm.Requests()
			require.Len(t, req, 5)
			for i, r := range req[2:4] {
				assert.Contains(t, r.UserTexts, full)
				notes := strings.Join(r.DeveloperTexts, "\n")
				assert.NotContains(t, notes, "hook rule")
				assert.Equal(t, action == "enabled", strings.Contains(notes, "private rule"))
				assert.Equal(t, action == "enabled" && i == 1, strings.Contains(notes, "updated private rule"))
			}
			assert.Contains(t, strings.Join(req[4].DeveloperTexts, "\n"), "updated private rule")
		})
	}
}
