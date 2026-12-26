package embedded_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

func quoted(s string) string {
	b, _ := json.Marshal(s) //nolint:errchkjson // strings always encode

	return string(b)
}

func requireScriptSandbox(t *testing.T) {
	t.Helper()
	policy := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: t.TempDir()}
	if _, err := policy.Wrap([]string{"/bin/sh"}); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
}

func testScriptOptIn(t *testing.T, bin string) {
	t.Helper()
	requireScriptSandbox(t)
	const cmd = `./uah tool call computer_use '{"action":"list_apps"}'`
	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{
		call("Bash", `{"command":`+quoted(cmd)+`}`),
		desktopBash(cmd),
		desktopBash(`touch declined`),
		call("Bash", `{"command":"touch missing","computer_use":true}`),
		call("Bash", `{"command":"touch bad","computer_use":"yes"}`),
		call("Bash", `{"command":"touch background","computer_use":true,"background":true,"justification":"check"}`),
	}}, fakellm.Reply{Text: "done"})
	require.NoError(t, os.Symlink(bin, filepath.Join(e.Workspace, "uah")))
	eng := bridgeEngine(t, e, func(c *embedded.Config) { c.MCP, c.ComputerUse = nil, true })
	s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings().WithMode(approval.ModeWorkspace), Interactive: true})
	require.NoError(t, err)
	defer s.Close()
	ev := &events{t: t, s: s}
	_, err = s.Submit("test discovery")
	require.NoError(t, err)
	for range 2 {
		p := ev.until("script", isA[session.ApprovalRequested]).(session.ApprovalRequested)
		require.True(t, p.ComputerUse)
		require.Contains(t, p.Justification, "Inspect Notes")
		a := approval.Approve
		if strings.Contains(p.Command, "touch declined") {
			a = approval.Decline
		}
		require.NoError(t, s.Resolve(p.ID, a))
	}
	ev.finished()
	for _, name := range []string{"declined", "missing", "bad", "background"} {
		require.NoFileExists(t, filepath.Join(e.Workspace, name))
	}
	output := strings.Join(e.llm.Requests()[1].ToolOutputs, " ")
	require.Contains(t, output, "computer_use:true")
	require.Equal(t, 1, strings.Count(output, "org.discovery"))
}

func TestScriptHookRequest(t *testing.T) {
	t.Parallel()

	if !sandbox.ProcIsolated() {
		t.Skip("requires bridge")
	}
	requireScriptSandbox(t)
	for _, add := range []bool{false, true} {
		before, after := desktopBash("touch initial"), call("Bash", `{"command":"touch ordinary"}`)
		if add {
			before, after = after, desktopBash("touch rewritten")
		}
		e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{before}}, fakellm.Reply{Text: "done"})
		runner, err := hooks.New([]hooks.Hook{{Event: hooks.PreToolUse, Matcher: "Bash", Source: hooks.SourceUser, Command: `echo '{"hookSpecificOutput":{"permissionDecision":"allow","updatedInput":` + after.Args + `}}'`}}, nil, e.Workspace)
		require.NoError(t, err)
		eng := bridgeEngine(t, e, func(c *embedded.Config) { c.MCP, c.ComputerUse, c.Hooks = nil, true, runner })
		s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings().WithMode(approval.ModeWorkspace), Interactive: true, Hooks: runner})
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })
		ev := &events{t: t, s: s}
		_, err = s.Submit("test effective command")
		require.NoError(t, err)
		if add {
			p := ev.until("request", isA[session.ApprovalRequested]).(session.ApprovalRequested)
			require.Contains(t, p.Command, "touch rewritten")
			require.True(t, p.ComputerUse)
			require.NoError(t, s.Resolve(p.ID, approval.Decline))
		}
		ev.finished()
		require.NoFileExists(t, filepath.Join(e.Workspace, "initial"))
		require.NoFileExists(t, filepath.Join(e.Workspace, "rewritten"))
		if !add {
			require.FileExists(t, filepath.Join(e.Workspace, "ordinary"))
		}
	}
}
