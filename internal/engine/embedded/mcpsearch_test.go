package embedded_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/codexauth"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/toolpolicy"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

func discoveryManager(t *testing.T, e *env, cfg mcp.ServerConfig) *mcp.Manager {
	t.Helper()
	cfg.Command = harnesstest.MCPServer(t)
	m, err := mcp.NewManager(map[string]mcp.ServerConfig{"docs": cfg}, mcp.Options{
		Workspace: e.Workspace, SearchServers: []string{"docs"},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	_, err = m.Tools(t.Context())
	require.NoError(t, err)

	return m
}

func discoveryReply(query string) fakellm.Reply {
	return fakellm.Reply{Calls: []fakellm.Call{{Search: true, Args: `{"query":"` + query + `","limit":1}`}}}
}

func searchedTools(t *testing.T, req fakellm.Request) []string {
	t.Helper()
	for _, raw := range req.Input {
		var item struct {
			Type  string `json:"type"`
			Tools []struct {
				Name     string `json:"name"`
				Deferred bool   `json:"defer_loading"`
			} `json:"tools"`
		}
		require.NoError(t, json.Unmarshal(raw, &item))
		if item.Type != "tool_search_output" {
			continue
		}
		var names []string
		for _, tool := range item.Tools {
			require.True(t, tool.Deferred)
			names = append(names, tool.Name)
		}

		return names
	}
	t.Fatal("no tool_search_output")

	return nil
}

func TestEmbedded_CodexContinuesAfterMCPDiscovery(t *testing.T) {
	t.Parallel()

	c := newCodexLogin(t, accessToken(time.Now().Add(time.Hour), 1), discoveryReply("echo"),
		fakellm.Reply{Calls: []fakellm.Call{call("mcp__docs__echo", `{"text":"found"}`)}},
		fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "again"})
	c.llm.WebSocket = true
	m := discoveryManager(t, c.env, mcp.ServerConfig{})
	eng := embedded.New(embedded.Config{
		StateDir: c.StateDir, Provider: codexauth.Provider, Getenv: c.getenv, ResponsesWebSocket: true, MCP: m,
	})
	settings := session.Settings{Provider: codexauth.Provider, Model: "gpt-6.2-sol", Effort: "high", Workspace: c.Workspace, BaseURL: c.llm.URL}
	s, err := session.Open(t.Context(), eng, session.Options{Settings: settings})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := events{t: t, s: s}
	require.Equal(t, "done", ev.send(t, "find a utility").Answer)
	require.Equal(t, "again", ev.send(t, "continue").Answer)
	reqs := c.llm.Requests()
	require.Len(t, reqs, 4)
	assert.Contains(t, reqs[0].Tools, "tool_search")
	assert.Equal(t, []string{"mcp__docs__echo"}, searchedTools(t, reqs[1]))
	assert.Contains(t, strings.Join(reqs[3].ToolOutputs, " "), "echo: found")
	arrivals := c.llm.Arrivals()
	require.Len(t, arrivals, 4)
	for i, prev := range []string{"", "resp-1", "resp-2", "resp-3"} {
		assert.Equal(t, 1, arrivals[i].Socket)
		assert.Equal(t, prev, arrivals[i].Previous, "request %d", i)
	}
}

func TestEmbedded_MCPDiscoveryThenApproval(t *testing.T) {
	t.Parallel()

	e := newEnv(t, discoveryReply("echo"),
		fakellm.Reply{Calls: []fakellm.Call{call("mcp__docs__echo", `{"text":"before"}`)}},
		fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "resumed"})
	m := discoveryManager(t, e, mcp.ServerConfig{DefaultToolsApprovalMode: mcp.ApprovalPrompt})
	runner, err := hooks.New([]hooks.Hook{{
		Event: hooks.PreToolUse, Matcher: "mcp__docs__echo", Source: hooks.SourceUser,
		Command: `echo '{"hookSpecificOutput":{"updatedInput":{"text":"after"}}}'`,
	}}, nil, e.Workspace)
	require.NoError(t, err)
	settings := e.settings()
	settings.Model = "gpt-6.2-sol"
	s, err := session.Open(context.Background(), e.withMCP(m, runner), session.Options{Settings: settings, Interactive: true, Hooks: runner})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	_, err = s.Submit("repeat a phrase")
	require.NoError(t, err)
	ask := ev.until("ApprovalRequested", isA[session.ApprovalRequested]).(session.ApprovalRequested)
	assert.Equal(t, `mcp__docs__echo {"text":"after"}`, ask.Command)
	require.NoError(t, s.Resolve(ask.ID, approval.Approve))
	require.Equal(t, core.StatusOK, ev.finished().Status)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 3)
	assert.Contains(t, reqs[0].Tools, "tool_search")
	assert.NotContains(t, reqs[0].Tools, "mcp__docs__echo")
	assert.Equal(t, reqs[0].ToolDefs, reqs[1].ToolDefs, "loaded schemas belong to the result")
	assert.Equal(t, []string{"mcp__docs__echo"}, searchedTools(t, reqs[1]))
	assert.Contains(t, strings.Join(reqs[2].ToolOutputs, " "), "echo: after")
	require.NoError(t, s.Close())

	// Resume on a different model with no server. Keep actual calls and
	// outputs, but never send unsupported native discovery exchanges.
	resumed, ev := e.open(t, e.embedded(), s.ID())
	_, err = resumed.Submit("continue")
	require.NoError(t, err)
	require.Equal(t, "resumed", ev.finished().Answer)
	last := e.llm.Requests()[3]
	assert.NotContains(t, last.Tools, "tool_search")
	assert.Contains(t, strings.Join(last.ToolOutputs, " "), "echo: after")
	for _, raw := range last.Input {
		assert.NotContains(t, string(raw), `"type":"tool_search_`)
	}
}

func discoverySession(t *testing.T, e *env, m *mcp.Manager, id string, deny ...string) *session.Session {
	t.Helper()
	eng := embedded.New(embedded.Config{
		StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, MCP: m,
		Tools: toolpolicy.Policy{Deny: deny},
	})
	settings := e.settings()
	settings.Model = "gpt-6.2-sol"
	s, err := session.Open(t.Context(), eng, session.Options{ID: id, Resumed: id != "", Settings: settings})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	return s
}

func discoveryTurn(t *testing.T, s *session.Session) {
	t.Helper()
	_, err := s.Submit("find a utility")
	require.NoError(t, err)
	ev := events{t: t, s: s}
	require.Equal(t, core.StatusOK, ev.finished().Status)
}

func TestEmbedded_MCPDiscoveryDoesNotWidenTools(t *testing.T) {
	t.Parallel()

	e := newEnv(t, discoveryReply("crash"), fakellm.Reply{Text: "done"})
	m := discoveryManager(t, e, mcp.ServerConfig{})
	discoveryTurn(t, discoverySession(t, e, m, "", "mcp__docs__crash"))
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	assert.Empty(t, searchedTools(t, reqs[1]))
}

func TestEmbedded_MCPDiscoveryResumeAfterPolicyChange(t *testing.T) {
	t.Parallel()

	e := newEnv(t, discoveryReply("echo"), fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "resumed"})
	m := discoveryManager(t, e, mcp.ServerConfig{})
	s := discoverySession(t, e, m, "")
	discoveryTurn(t, s)
	assert.Equal(t, []string{"mcp__docs__echo"}, searchedTools(t, e.llm.Requests()[1]))
	require.NoError(t, s.Close())

	// Keep search enabled on the same server. Its earlier hit is no
	// longer in the allowed view, so its schema must disappear.
	m = discoveryManager(t, e, mcp.ServerConfig{})
	discoveryTurn(t, discoverySession(t, e, m, s.ID(), "mcp__docs__echo"))
	reqs := e.llm.Requests()
	require.Len(t, reqs, 3)
	assert.Contains(t, reqs[2].Tools, "tool_search")
	assert.Empty(t, searchedTools(t, reqs[2]))
}

func TestEmbedded_MCPDiscoveryPayload(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "direct"}, discoveryReply("tool_0511"), fakellm.Reply{Text: "found"})
	cfg := mcp.ServerConfig{Env: map[string]string{"MCPSERVER_EXTRA_TOOLS": "512"}}
	direct := discoverySession(t, e, discoveryManager(t, e, cfg), "", "tool_search")
	discoveryTurn(t, direct)
	require.NoError(t, direct.Close())
	discoveryTurn(t, discoverySession(t, e, discoveryManager(t, e, cfg), ""))

	reqs := e.llm.Requests()
	require.Len(t, reqs, 3)
	const target = "mcp__docs__tool_0511"
	require.NotContains(t, reqs[0].Tools, "tool_search")
	require.Contains(t, reqs[0].Tools, target)
	require.Contains(t, reqs[1].Tools, "tool_search")
	require.NotContains(t, reqs[1].Tools, target)
	assert.Equal(t, []string{target}, searchedTools(t, reqs[2]))
	assert.Equal(t, reqs[1].ToolDefs, reqs[2].ToolDefs)
	size := func(items []json.RawMessage) int {
		data, err := json.Marshal(items)
		require.NoError(t, err)

		return len(data)
	}
	directBytes, deferredBytes := size(reqs[0].ToolDefs), size(reqs[1].ToolDefs)
	t.Logf("tools JSON with 512 extra tools: direct %d tools, %d bytes, search %d tools, %d bytes, additional input after one hit %d bytes",
		len(reqs[0].ToolDefs), directBytes, len(reqs[1].ToolDefs), deferredBytes, size(reqs[2].Input)-size(reqs[1].Input))
	assert.Less(t, deferredBytes, directBytes/2)
}

func TestEmbedded_MCPDiscoveryEagerFallback(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ model, prompt string }{
		{"gpt-test", "repeat this"},
		{"gpt-6.2-sol", "please use mcp__docs__echo"},
	} {
		t.Run(tt.model, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "done"})
			m := discoveryManager(t, e, mcp.ServerConfig{})
			settings := e.settings()
			settings.Model = tt.model
			s, err := session.Open(context.Background(), e.withMCP(m, nil), session.Options{Settings: settings})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			_, err = s.Submit(tt.prompt)
			require.NoError(t, err)
			ev := events{t: t, s: s}
			require.Equal(t, core.StatusOK, ev.finished().Status)
			req := e.llm.Requests()[0]
			assert.Contains(t, req.Tools, "mcp__docs__echo")
			assert.NotContains(t, req.Tools, "tool_search")
		})
	}
}
