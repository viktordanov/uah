package embedded_test

import (
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/oauthserver"
)

// The interactive session and the login command use separate handles to
// the same disposable file. No real browser or keychain is involved.
func openLoginSession(t *testing.T, e *env, srv *oauthserver.Server, signedIn bool) (*session.Session, *events, func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "login.json")
	cfg := mcp.ServerConfig{URL: srv.MCPURL(), DefaultToolsApprovalMode: mcp.ApprovalPrompt}
	login := func() {
		t.Helper()
		require.NoError(t, mcp.Login(t.Context(), "remote", cfg, mcp.LoginOptions{
			Store: &mcp.FileStore{Path: path}, OpenBrowser: oauthserver.Browser, Out: io.Discard, Timeout: 10 * time.Second,
		}))
	}
	want := mcp.StateNeedsLogin
	if signedIn {
		login()
		want = mcp.StateReady
	}
	m, err := mcp.NewManager(map[string]mcp.ServerConfig{"remote": cfg}, mcp.Options{
		Workspace: e.Workspace, Getenv: e.getenv, Credentials: &mcp.FileStore{Path: path},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	s, err := session.Open(t.Context(), e.withMCP(m, nil), session.Options{Settings: e.settings(), Interactive: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	start := ev.until("MCP startup", isA[session.MCPStarted]).(session.MCPStarted)
	require.Len(t, start.Servers, 1)
	require.Equal(t, want, start.Servers[0].State)

	return s, ev, login
}

func TestEmbedded_MCPReauthDuringRun(t *testing.T) {
	t.Parallel()
	run := fakellm.Reply{Calls: []fakellm.Call{call("mcp__remote__whoami", "{}")}}
	e := newEnv(t, run, run, run, fakellm.Reply{Text: "done"})
	srv := oauthserver.New(t)
	s, ev, login := openLoginSession(t, e, srv, true)
	_, err := s.Submit("Check who is signed in")
	require.NoError(t, err)

	// A refused call must finish. Each new call still needs approval.
	first := ev.until("first call", isA[session.ApprovalRequested]).(session.ApprovalRequested)
	srv.Revoke()
	require.NoError(t, s.Resolve(first.ID, approval.Approve))
	second := ev.until("second call", isA[session.ApprovalRequested]).(session.ApprovalRequested)
	require.Contains(t, strings.Join(e.llm.Requests()[1].ToolOutputs, "\n"), "uah mcp login remote")
	login() // no /mcp, new prompt or restart
	require.NoError(t, s.Resolve(second.ID, approval.Decline))
	third := ev.until("third call", isA[session.ApprovalRequested]).(session.ApprovalRequested)
	require.Contains(t, strings.Join(e.llm.Requests()[2].ToolOutputs, "\n"), "the user declined")
	require.NoError(t, s.Resolve(third.ID, approval.Approve))
	require.Equal(t, "done", ev.finished().Answer)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 4)
	require.Equal(t, reqs[0].Tools, reqs[3].Tools)
	require.Contains(t, reqs[3].ToolOutputs, "authorized")
}

func TestEmbedded_MCPFirstLoginDuringRun(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	e := newEnv(t,
		fakellm.Reply{Gate: gate, Calls: []fakellm.Call{call("mcp__remote__whoami", "{}")}},
		fakellm.Reply{Text: "first"},
		fakellm.Reply{Calls: []fakellm.Call{call("mcp__remote__whoami", "{}")}},
		fakellm.Reply{Text: "second"},
	)
	s, ev, login := openLoginSession(t, e, oauthserver.New(t), false)
	_, err := s.Submit("Check available tools")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	login()
	require.Eventually(t, func() bool {
		servers, ok := s.MCPServers() // /mcp can see the change before this run ends
		return ok && len(servers) == 1 && servers[0].State == mcp.StateReady
	}, waitTimeout, 10*time.Millisecond)
	release()
	require.Equal(t, "first", ev.finished().Answer)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	require.NotContains(t, reqs[0].Tools, "mcp__remote__whoami")
	require.Equal(t, reqs[0].Tools, reqs[1].Tools)
	require.Contains(t, strings.Join(reqs[1].ToolOutputs, "\n"), "is not available")

	_, err = s.Submit("Call mcp__remote__whoami now")
	require.NoError(t, err)
	req := ev.until("new tool", isA[session.ApprovalRequested]).(session.ApprovalRequested)
	require.NoError(t, s.Resolve(req.ID, approval.Approve))
	require.Equal(t, "second", ev.finished().Answer)
	reqs = e.llm.Requests()
	require.Len(t, reqs, 4)
	require.Contains(t, reqs[2].Tools, "mcp__remote__whoami")
	require.Contains(t, reqs[3].ToolOutputs, "authorized")
}
