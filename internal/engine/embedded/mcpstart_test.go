package embedded_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/toolbridge"
	"github.com/viktordanov/uah/internal/toolpolicy"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// The first model response is held until discovery finishes. Even then,
// both the direct tools and the socket use exactly the first snapshot.
func TestEmbedded_MCPPendingUntilNextRun(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	e := newEnv(t,
		fakellm.Reply{Gate: gate, Calls: []fakellm.Call{
			call("mcp__fast__echo", `{"text":"already here"}`),
			call("mcp__slow__echo", `{"text":"too soon"}`),
			call(mcp.ListResourcesTool, `{}`),
			call(mcp.ReadResourceTool, `{"server":"slow","uri":"test://greeting"}`),
		}},
		fakellm.Reply{Text: "first"},
		fakellm.Reply{Calls: []fakellm.Call{call("mcp__slow__echo", `{"text":"now ready"}`)}},
		fakellm.Reply{Text: "second"},
	)
	server := harnesstest.MCPServer(t)
	m, err := mcp.NewManager(map[string]mcp.ServerConfig{
		"fast": {Command: server},
		"slow": {Command: server, Env: map[string]string{"MCPSERVER_START_DELAY": "650ms"}},
	}, mcp.Options{Workspace: e.Workspace})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	_, err = m.RunCatalog(t.Context(), map[string]bool{"fast": true})
	require.NoError(t, err)
	eng := bridgeEngine(t, e, func(c *embedded.Config) { c.MCP = m })
	s, ev := e.open(t, eng, "")
	_, err = s.Submit("check what is available")
	require.NoError(t, err)
	notice := ev.until("pending MCP servers", isA[session.Notice]).(session.Notice)
	assert.Equal(t, session.LevelInfo, notice.Level)
	assert.Contains(t, notice.Message, "slow")
	assert.NotContains(t, notice.Message, "fast")
	assert.Contains(t, notice.Message, "next run")
	require.Eventually(t, func() bool { return len(e.llm.Requests()) == 1 }, waitTimeout, 10*time.Millisecond)
	first := e.llm.Requests()[0]
	assert.Contains(t, first.Tools, "mcp__fast__echo")
	assert.NotContains(t, first.Tools, "mcp__slow__echo")
	_, err = m.Tools(t.Context()) // the slow server is now ready
	require.NoError(t, err)
	dir := session.TempDir(filepath.Join(e.StateDir, "sessions"), s.ID())
	do := func(op, name, args string) toolbridge.Response {
		resp, err := toolbridge.Do(t.Context(), dir, toolbridge.Request{
			Op: op, Token: embedded.BridgeToken(eng, s.ID()), Name: name, Arguments: json.RawMessage(args),
		})
		require.NoError(t, err)

		return resp
	}
	assert.True(t, do(toolbridge.OpDescribe, "mcp__fast__echo", "").OK)
	assert.False(t, do(toolbridge.OpDescribe, "mcp__slow__echo", "").OK)
	list := do(toolbridge.OpCall, mcp.ListResourcesTool, `{}`)
	require.True(t, list.OK, list.Error)
	assert.Contains(t, list.Text, `"server":"fast"`)
	assert.NotContains(t, list.Text, `"server":"slow"`)
	assert.False(t, do(toolbridge.OpCall, mcp.ReadResourceTool, `{"server":"slow","uri":"test://greeting"}`).OK)
	release()
	assert.Equal(t, "first", ev.finished().Answer)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, first.Tools, reqs[1].Tools)
	out := strings.Join(reqs[1].ToolOutputs, "\n")
	assert.Contains(t, out, "echo: already here")
	assert.Contains(t, out, `tool "mcp__slow__echo" is not available`)
	assert.Contains(t, out, "was not ready for this run")
	assert.NotContains(t, out, `"server":"slow"`)

	_, err = s.Submit("again")
	require.NoError(t, err)
	assert.Equal(t, "second", ev.finished().Answer)
	reqs = e.llm.Requests()
	require.Len(t, reqs, 4)
	assert.Contains(t, reqs[2].Tools, "mcp__slow__echo")
	assert.Contains(t, strings.Join(reqs[3].ToolOutputs, "\n"), "echo: now ready")
	assert.True(t, do(toolbridge.OpDescribe, "mcp__slow__echo", "").OK)
}

// A qualified tool named in the current request gets its full startup
// timeout even when the server is optional.
func TestEmbedded_MCPWaitsForNamedTool(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call("mcp__test__echo", `{"text":"named"}`)}}, fakellm.Reply{Text: "done"})
	m := startingMCP(t, e, mcp.ServerConfig{Env: map[string]string{"MCPSERVER_START_DELAY": "500ms"}})
	s, ev := e.open(t, e.withMCP(m, nil), "")
	_, err := s.Submit("Call `mcp__test__echo`.")
	require.NoError(t, err)
	assert.Equal(t, core.StatusOK, ev.finished().Status)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	assert.Contains(t, reqs[0].Tools, "mcp__test__echo")
	assert.Contains(t, reqs[1].ToolOutputs[0], "echo: named")
}

// A required connection matters only to runs that can use it. A reviewer
// cannot expose the server by naming it or by calling through Bash.
func TestEmbedded_MCPFiltersBeforeRequiredStartup(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", mcp.MaxNameLength)
	shortened := toolpolicy.Policy{Allow: []string{"Bash", "mcp__broken__" + long}}
	for _, tc := range []struct {
		name    string
		enabled []string
		scope   engine.Scope
		policy  toolpolicy.Policy
	}{
		{name: "review", scope: engine.Scope{Tools: []string{"Bash", "ViewImage"}, NeverAsk: true, CommandTimeout: time.Minute}},
		{name: "closed", scope: engine.Scope{NoTools: true}},
		{name: "role", scope: engine.Scope{Tools: []string{"Bash"}}},
		{name: "approval cannot offer", scope: engine.Scope{Tools: []string{"Bash"}, Approve: []string{"mcp__broken__echo"}}},
		{name: "denied", policy: toolpolicy.Policy{Deny: []string{"mcp__broken__*"}}},
		{name: "allowlist", policy: toolpolicy.Policy{Allow: []string{"Bash", "ViewImage"}}},
		{name: "shortened", policy: shortened},
		{name: "shortened configured", policy: shortened, enabled: []string{long}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "done"})
			m, err := mcp.NewManager(map[string]mcp.ServerConfig{
				"broken": {Command: "/nonexistent/mcp-server", Required: true, EnabledTools: tc.enabled},
			}, mcp.Options{Workspace: e.Workspace})
			require.NoError(t, err)
			t.Cleanup(func() { _ = m.Close() })
			eng := bridgeEngine(t, e, func(c *embedded.Config) { c.MCP, c.Tools = m, tc.policy })
			s, ev := e.open(t, eng, "")
			eng.SetScope(s.ID(), tc.scope)
			_, err = s.Submit("Use mcp__broken__echo")
			require.NoError(t, err)
			ev.until("idle", isA[session.Idle])
			reqs := e.llm.Requests()
			require.Len(t, reqs, 1)
			assert.NotContains(t, reqs[0].Tools, mcp.ReadResourceTool)
			assert.Empty(t, embedded.BridgeToken(eng, s.ID()))
			assert.Zero(t, countKind[session.Notice](ev.all))
			if strings.HasPrefix(tc.name, "shortened") {
				assert.Equal(t, 1, strings.Count(e.stderrLogs(t), "its exposed name is shortened"))
			}
			if tc.name == "review" {
				eng.SetScope(s.ID(), engine.Scope{})
				_, err = s.Submit("again")
				require.NoError(t, err)
				n := ev.until("required failure", isA[session.Notice]).(session.Notice)
				assert.True(t, n.StartFailed)
				assert.Contains(t, n.Message, "required MCP server broken failed to start")
				assert.Len(t, e.llm.Requests(), 1)
			}
		})
	}
}

// The bridge preflight and catalog both select servers. Only the catalog
// should report the ambiguous name, once per excluded server.
func TestEmbedded_MCPReportsExcludedServersOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakellm.Reply{Text: "done"})
	required := mcp.ServerConfig{Command: "/nonexistent/mcp-server", Required: true}
	m, err := mcp.NewManager(map[string]mcp.ServerConfig{
		"a-b": required, "a.b": required, "other-1": required, "other.1": required,
	}, mcp.Options{Workspace: e.Workspace})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	eng := bridgeEngine(t, e, func(c *embedded.Config) {
		c.MCP = m
		c.Tools = toolpolicy.Policy{Allow: []string{"Bash", "mcp__a_b__*"}}
	})
	s, ev := e.open(t, eng, "")
	_, err = s.Submit("Use mcp__a_b__read")
	require.NoError(t, err)
	require.Equal(t, "done", ev.finished().Answer)
	assert.Empty(t, embedded.BridgeToken(eng, s.ID()))
	logs := e.stderrLogs(t)
	assert.Equal(t, 2, strings.Count(logs, "mcp> tool policy: left out "))
	for _, server := range []string{"a-b", "a.b"} {
		assert.Contains(t, logs, `mcp__a_b__* (server "`+server+`"): its server's name is ambiguous`)
	}
}

// A wildcard accepts any usable tool. No name starting with mcp__a___
// can belong unambiguously to a_ when a also exists.
func TestEmbedded_MCPWildcardOverlappingServer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakellm.Reply{Text: "done"})
	required := mcp.ServerConfig{Command: "/nonexistent/mcp-server", Required: true}
	m, err := mcp.NewManager(map[string]mcp.ServerConfig{"a": required, "a_": required}, mcp.Options{Workspace: e.Workspace})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	eng := bridgeEngine(t, e, func(c *embedded.Config) { c.MCP = m })
	s, ev := e.open(t, eng, "")
	eng.SetScope(s.ID(), engine.Scope{Tools: []string{"mcp__a___*"}})
	_, err = s.Submit("use a_")
	require.NoError(t, err)
	require.Equal(t, "done", ev.finished().Answer)
	assert.Empty(t, embedded.BridgeToken(eng, s.ID()))
	assert.Zero(t, countKind[session.Notice](ev.all))
}
