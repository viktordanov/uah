package embedded_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/toolbridge"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// namedServer offers exactly one tool, optionally delaying discovery.
func namedServer(t *testing.T, raw, result string, start func()) string {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: raw, InputSchema: map[string]any{"type": "object"}}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: result}}}, nil
	})
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if start != nil {
			once.Do(start)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	return srv.URL
}

func TestEmbedded_MCPPendingServerCannotPassRoleApproval(t *testing.T) {
	t.Parallel()

	const ambiguous = "mcp__a_b__echo"
	const unique = "mcp__ok__echo"
	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call(ambiguous, "{}"), call(unique, "{}")}}, fakellm.Reply{Text: "done"})
	delayed := make(chan struct{})
	release := sync.OnceFunc(func() { close(delayed) })
	defer release()
	config := func(result string, start func()) mcp.ServerConfig {
		return mcp.ServerConfig{URL: namedServer(t, "echo", result, start), DefaultToolsApprovalMode: mcp.ApprovalPrompt}
	}
	manager, err := mcp.NewManager(map[string]mcp.ServerConfig{
		"a-b": config("original owner", func() { <-delayed }),
		"a.b": config("wrong server", nil),
		"ok":  config("unique succeeded", nil),
	}, mcp.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	_, err = manager.RunCatalog(t.Context(), map[string]bool{"a.b": true, "ok": true})
	require.NoError(t, err)
	eng := bridgeEngine(t, e, func(cfg *embedded.Config) {
		cfg.MCP = manager
		cfg.Sandbox.Mode = sandbox.WorkspaceWrite
	})
	s, ev := e.open(t, eng, "")
	eng.SetScope(s.ID(), engine.Scope{Approve: []string{ambiguous, unique}})
	_, err = s.Submit("check the available tools")
	require.NoError(t, err)
	require.Equal(t, "done", ev.finished().Answer)
	requests := e.llm.Requests()
	require.Len(t, requests, 2)
	require.Contains(t, requests[0].Tools, ambiguous)
	out := strings.Join(requests[1].ToolOutputs, "\n")
	require.NotContains(t, out, "wrong server")
	require.Contains(t, out, "not run")
	require.Contains(t, out, "unique succeeded")
	release()
	all, err := manager.Tools(t.Context())
	require.NoError(t, err)
	require.Equal(t, "a-b", all[0].Server)
	require.Equal(t, ambiguous, all[0].Name)
	dir := session.TempDir(filepath.Join(e.StateDir, "sessions"), s.ID())
	for _, name := range []string{ambiguous, unique} {
		response, err := toolbridge.Do(t.Context(), dir, toolbridge.Request{Op: toolbridge.OpCall, Token: embedded.BridgeToken(eng, s.ID()), Name: name, Arguments: json.RawMessage("{}")})
		require.NoError(t, err)
		require.Equal(t, name == unique, response.OK, response.Error)
	}
}

func TestEmbedded_MCPWaitsForShortenedTool(t *testing.T) {
	t.Parallel()

	raw := strings.Repeat("look_up_", 7)
	name := mcp.Qualify([]mcp.Tool{{Server: "documents", Tool: raw}})[0].Name
	require.Len(t, name, mcp.MaxNameLength)
	testWaitsForExposedTool(t, raw, name, mcp.ServerConfig{EnabledTools: []string{raw}})
}

func TestEmbedded_MCPWaitsForSanitizedTool(t *testing.T) {
	t.Parallel()

	testWaitsForExposedTool(t, "read-file", "mcp__documents__read_file", mcp.ServerConfig{DisabledTools: []string{"read_file"}})
}

func testWaitsForExposedTool(t *testing.T, raw, name string, cfg mcp.ServerConfig) {
	t.Helper()
	for _, role := range []bool{false, true} {
		t.Run(map[bool]string{false: "prompt", true: "role"}[role], func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call(name, "{}")}}, fakellm.Reply{Text: "done"})
			server := cfg
			server.URL = namedServer(t, raw, "tool called", func() { time.Sleep(430 * time.Millisecond) })
			server.DefaultToolsApprovalMode = mcp.ApprovalApprove
			m, err := mcp.NewManager(map[string]mcp.ServerConfig{"documents": server}, mcp.Options{})
			require.NoError(t, err)
			t.Cleanup(func() { _ = m.Close() })
			eng := e.withMCP(m, nil)
			s, ev := e.open(t, eng, "")
			prompt := "call " + name
			if role {
				eng.SetScope(s.ID(), engine.Scope{Tools: []string{name}})
				prompt = "continue"
			}
			_, err = s.Submit(prompt)
			require.NoError(t, err)
			require.Equal(t, "done", ev.finished().Answer)
			requests := e.llm.Requests()
			require.Len(t, requests, 2)
			require.Contains(t, requests[0].Tools, name)
			require.Contains(t, requests[1].ToolOutputs[0], "tool called")
			require.Zero(t, countKind[session.Notice](ev.all))
		})
	}
}

func TestEmbedded_MCPScopedResourceUsesRawServer(t *testing.T) {
	t.Parallel()

	server := harnesstest.MCPServer(t)
	for _, tools := range [][]string{{mcp.ReadResourceTool}, {mcp.ReadResourceTool, "mcp__a_b__echo"}} {
		t.Run(strings.Join(tools, "-"), func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{
				call(mcp.ReadResourceTool, `{"server":"a.b","uri":"test://greeting"}`),
			}}, fakellm.Reply{Text: "done"})
			m, err := mcp.NewManager(map[string]mcp.ServerConfig{
				"a-b": {Command: server}, "a.b": {Command: server},
			}, mcp.Options{Workspace: e.Workspace})
			require.NoError(t, err)
			t.Cleanup(func() { _ = m.Close() })
			eng := e.withMCP(m, nil)
			s, ev := e.open(t, eng, "")
			eng.SetScope(s.ID(), engine.Scope{Tools: tools})
			_, err = s.Submit("read @a.b:test://greeting")
			require.NoError(t, err)
			require.Equal(t, "done", ev.finished().Answer)
			reqs := e.llm.Requests()
			require.Len(t, reqs, 2)
			require.Contains(t, reqs[0].Tools, mcp.ReadResourceTool)
			require.NotContains(t, reqs[0].Tools, "mcp__a_b__echo")
			require.Contains(t, reqs[1].ToolOutputs[0], "hello from the resource")
		})
	}
}

func TestEmbedded_MCPWaitsForCollision(t *testing.T) {
	t.Parallel()

	tools := mcp.Qualify([]mcp.Tool{{Server: "a-b", Tool: "echo"}, {Server: "a.b", Tool: "echo"}})
	name := tools[1].Name
	require.NotEqual(t, "mcp__a_b__echo", name)
	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call(name, "{}")}}, fakellm.Reply{Text: "done"})
	cfg := func(result string, delay time.Duration) mcp.ServerConfig {
		return mcp.ServerConfig{
			EnabledTools: []string{"echo"}, DefaultToolsApprovalMode: mcp.ApprovalApprove,
			URL: namedServer(t, "echo", result, func() { time.Sleep(delay) }),
		}
	}
	m, err := mcp.NewManager(map[string]mcp.ServerConfig{
		"a-b": cfg("first", 600*time.Millisecond), "a.b": cfg("second", 410*time.Millisecond),
	}, mcp.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	s, ev := e.open(t, e.withMCP(m, nil), "")
	_, err = s.Submit("Call " + name)
	require.NoError(t, err)
	require.Equal(t, "done", ev.finished().Answer)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	require.Contains(t, reqs[0].Tools, name)
	require.Contains(t, reqs[1].ToolOutputs[0], "second")
	require.Zero(t, countKind[session.Notice](ev.all))
}

func TestEmbedded_MCPWaitsForApprovalOnly(t *testing.T) {
	t.Parallel()

	const name = "mcp__documents__echo"
	for _, approval := range []string{name, "mcp__documents", "mcp__documents__*"} {
		t.Run(approval, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call(name, "{}")}}, fakellm.Reply{Text: "done"})
			m, err := mcp.NewManager(map[string]mcp.ServerConfig{
				"documents": {
					URL:                      namedServer(t, "echo", "approved", func() { time.Sleep(400 * time.Millisecond) }),
					DefaultToolsApprovalMode: mcp.ApprovalPrompt,
				},
			}, mcp.Options{})
			require.NoError(t, err)
			t.Cleanup(func() { _ = m.Close() })
			eng := e.withMCP(m, nil)
			s, ev := e.open(t, eng, "")
			eng.SetScope(s.ID(), engine.Scope{Approve: []string{approval}})
			_, err = s.Submit("continue")
			require.NoError(t, err)
			require.Equal(t, "done", ev.finished().Answer)
			reqs := e.llm.Requests()
			require.Len(t, reqs, 2)
			require.Contains(t, reqs[0].Tools, name)
			require.Contains(t, reqs[1].ToolOutputs[0], "approved")
			require.Zero(t, countKind[session.Notice](ev.all))
		})
	}
}
