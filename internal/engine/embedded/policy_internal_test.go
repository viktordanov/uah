package embedded

import (
	"encoding/json/jsontext"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/toolpolicy"
)

// policyResult is one run's MCP tools as the manager names them, and what the
// policy offers of them.
type policyResult struct {
	offered []string
	warned  []string
	r       policyRegistry
}

func policyRun(t *testing.T, p toolpolicy.Policy, servers []string, raw [][2]string) policyResult {
	t.Helper()
	var tools []mcp.Tool
	for _, x := range raw {
		tools = append(tools, mcp.Tool{Server: x[0], Tool: x[1]})
	}
	tools = mcp.Qualify(tools)
	var out policyResult
	mp := newMCPPolicy(p, servers, func(msg string) { out.warned = append(out.warned, msg) })
	allowed := mp.tools(tools)
	for _, tl := range allowed {
		out.offered = append(out.offered, tl.Server+"/"+tl.Tool)
	}
	out.r = withPolicy(nil, p, newRunTools(allowed)).(policyRegistry)

	return out
}

// TestMCPPolicy_Identity: under a policy, an MCP tool is allowed by its
// server and its own name, never by the name the model sees, and no tool
// whose exposed name is not unambiguously its own is offered.
func TestMCPPolicy_Identity(t *testing.T) {
	t.Parallel()

	allowAll := toolpolicy.Policy{Allow: []string{"mcp__docs__*", "mcp__a_b__*", "mcp__a__*", "mcp__long__*"}}

	t.Run("servers that share an exposed name, or whose name has __", func(t *testing.T) {
		got := policyRun(t, allowAll, []string{"a-b", "a.b", "a__x", "docs"},
			[][2]string{{"a-b", "read"}, {"a.b", "delete"}, {"a__x", "y"}, {"docs", "search"}})
		assert.Equal(t, []string{"docs/search"}, got.offered)
		assert.Len(t, got.warned, 2, "each left-out tool the policy names is reported; no entry can name a server with __")
		mp := newMCPPolicy(allowAll, []string{"a-b", "a.b", "a__x", "docs"}, nil)
		assert.False(t, mp.allowsServer("a-b"))
		assert.False(t, mp.allowsServer("a__x"))
		assert.True(t, mp.allowsServer("docs"))
	})

	t.Run("two tools with the same exposed name: both left out", func(t *testing.T) {
		got := policyRun(t, toolpolicy.Policy{Allow: []string{"mcp__docs__read-file", "mcp__docs__read.file", "mcp__docs__list"}}, []string{"docs"},
			[][2]string{{"docs", "read-file"}, {"docs", "read.file"}, {"docs", "list"}})
		assert.Equal(t, []string{"docs/list"}, got.offered)
		assert.False(t, got.r.allows("mcp__docs__read_file"))
	})

	t.Run("a tools/list_changed rename: the entry stays with the raw tool", func(t *testing.T) {
		p := toolpolicy.Policy{Allow: []string{"mcp__docs__read-file"}}
		before := policyRun(t, p, []string{"docs"}, [][2]string{{"docs", "read-file"}})
		after := policyRun(t, p, []string{"docs"}, [][2]string{{"docs", "read.file"}})
		assert.Equal(t, []string{"docs/read-file"}, before.offered)
		assert.Empty(t, after.offered, "read.file now has the name read_file, but the policy named read-file")
		assert.False(t, after.r.allows("mcp__docs__read_file"))
		assert.Empty(t, policyRun(t, toolpolicy.Policy{Allow: []string{"mcp__docs__read_file"}}, []string{"docs"}, [][2]string{{"docs", "read-file"}}).offered,
			"the sanitized name is not the tool's own")
	})

	t.Run("a configured competitor not in the ready catalog", func(t *testing.T) {
		servers := []string{"a", "a__b"}
		got := policyRun(t, allowAll, servers, [][2]string{{"a", "b__c"}, {"a", "plain"}})
		assert.Equal(t, []string{"a/plain"}, got.offered)
		assert.False(t, got.r.allows("mcp__a__b__c"))
		require.Len(t, got.warned, 1)
		assert.Contains(t, got.warned[0], ambiguousMCPServer)
		// A role must not acquire this ambiguous tool indirectly
		// through permission to read raw server resources.
		role := newScope(engine.Scope{Tools: []string{"mcp__a__*", mcp.ReadResourceTool}})
		mp := newMCPPolicy(toolpolicy.Policy{}, servers, nil)
		assert.Empty(t, role.mcpTools([]mcp.Tool{mcpCandidate("a", "b__c")}, mp))
	})
	t.Run("a shortened name", func(t *testing.T) {
		long := "a_tool_name_long_enough_to_need_a_hash_suffix_in_the_exposed_name"
		got := policyRun(t, allowAll, []string{"long"}, [][2]string{{"long", long}})
		assert.Empty(t, got.offered)
		require.Len(t, got.warned, 1)
		assert.Contains(t, got.warned[0], "shortened")
	})

	t.Run("an entry for a tool that does not exist allows nothing", func(t *testing.T) {
		got := policyRun(t, toolpolicy.Policy{Allow: []string{"mcp__docs__ghost"}}, []string{"docs"}, [][2]string{{"docs", "search"}})
		assert.Empty(t, got.offered)
		assert.Empty(t, got.warned, "a tool the policy does not allow anyway is not reported")
		assert.False(t, got.r.allows("mcp__docs__ghost"))
		assert.False(t, got.r.allows("mcp__docs__search"))
	})

	t.Run("a deny entry refuses by the sanitized name too", func(t *testing.T) {
		got := policyRun(t, toolpolicy.Policy{Allow: []string{"mcp__docs__*"}, Deny: []string{"mcp__docs__read_file"}}, []string{"docs"},
			[][2]string{{"docs", "read-file"}, {"docs", "list"}})
		assert.Equal(t, []string{"docs/list"}, got.offered)
	})
}

// fakeOperations records what reaches the operation manager.
type fakeOperations struct{ added []operation.Operation }

func (f *fakeOperations) Add(op operation.Operation) error {
	f.added = append(f.added, op)

	return nil
}
func (*fakeOperations) Cancel(operation.ID, string) error   { return nil }
func (*fakeOperations) Updates() <-chan operation.Operation { return nil }

// TestPolicyOperations: an operation a resumed session restores runs only
// if the current policy allows its tool: an MCP call by its identity in the
// run's table, a resource request by its server, a command by Bash. Any
// other is canceled before it starts; a terminal one is left alone.
func TestPolicyOperations(t *testing.T) {
	t.Parallel()

	remote := func(planType operation.RemoteJobPlanType, data string) operation.Operation {
		spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{Type: planType, Version: 1, Data: jsontext.Value(data)})
		require.NoError(t, err)

		return operation.Operation{MaxOutputLength: 1 << 10, ID: operation.ID(data), Type: spec.Type, Version: spec.Version, Status: operation.StatusReady, State: spec.State}
	}
	p := toolpolicy.Policy{Allow: []string{"mcp__docs__search", "read_mcp_resource", "mcp__files__*"}}
	allowed := mcp.Qualify([]mcp.Tool{{Server: "docs", Tool: "search"}, {Server: "files", Tool: "read"}})
	mp := newMCPPolicy(p, []string{"docs", "files"}, nil)
	f := &fakeOperations{}
	m := withPolicyOperations(f, operationAllowed(p, newRunTools(mp.tools(allowed)), mp.allowsServer))

	ops := map[string]operation.Operation{
		"search":         remote(mcpPlanType, `{"server":"docs","tool":"search"}`),
		"delete":         remote(mcpPlanType, `{"server":"docs","tool":"delete"}`),
		"read files":     remote(mcpPlanType, `{"server":"files","op":"resources/read","uri":"x"}`),
		"read docs":      remote(mcpPlanType, `{"server":"docs","op":"resources/read","uri":"x"}`),
		"spawn":          remote(agentPlanType, `{"tool":"spawn_agent","arguments":{}}`),
		"patch":          remote(engine.PatchPlanType, `{}`),
		"shell":          {ID: "sh", Type: operation.TypeShell, Status: operation.StatusReady},
		"done shell":     {ID: "sh2", Type: operation.TypeShell, Status: operation.StatusCompleted},
		"awaiting shell": {ID: "sh3", Type: operation.TypeShell, Status: operation.StatusAwaiting},
	}
	want := map[string]operation.Status{
		"search": operation.StatusReady, "delete": operation.StatusCanceling, "read files": operation.StatusReady,
		"read docs": operation.StatusCanceling, "spawn": operation.StatusCanceling, "patch": operation.StatusCanceling,
		"shell": operation.StatusCanceling, "done shell": operation.StatusCompleted, "awaiting shell": operation.StatusCanceling,
	}
	for name, op := range ops {
		require.NoError(t, m.Add(op))
		assert.Equal(t, want[name], f.added[len(f.added)-1].Status, name)
	}
	assert.Same(t, operation.Manager(f), withPolicyOperations(f, nil), "no policy: the manager as it is")
}

// TestPolicyOperations_Shells: a restored background shell job runs only
// as its tools are allowed: a start with Bash and wait_shell, a wait with
// wait_shell, a stop with kill_shell.
func TestPolicyOperations_Shells(t *testing.T) {
	t.Parallel()

	remote := func(data string) operation.Operation {
		spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{Type: shellPlanType, Version: 1, Data: jsontext.Value(data)})
		require.NoError(t, err)

		return operation.Operation{MaxOutputLength: 1 << 10, ID: operation.ID(data), Type: spec.Type, Version: spec.Version, Status: operation.StatusReady, State: spec.State}
	}
	start := remote(`{"op":"start","shell":"/bin/sh","command":"true"}`)
	wait := remote(`{"op":"wait","shell_ids":["shell-1"]}`)
	kill := remote(`{"op":"kill","shell_ids":["shell-1"]}`)
	cases := []struct {
		allow             []string
		start, wait, kill bool
	}{
		{[]string{"Bash", "wait_shell", "kill_shell"}, true, true, true},
		{[]string{"Bash"}, false, false, false},
		{[]string{"wait_shell", "kill_shell"}, false, true, true},
	}
	for _, c := range cases {
		allowed := operationAllowed(toolpolicy.Policy{Allow: c.allow}, runTools{}, func(string) bool { return false })
		assert.Equal(t, c.start, allowed(start), "start under %v", c.allow)
		assert.Equal(t, c.wait, allowed(wait), "wait under %v", c.allow)
		assert.Equal(t, c.kill, allowed(kill), "kill under %v", c.allow)
	}
}

// Only an eligible tool in this submission can turn a bounded wait into
// a full one. Names in attached resources and instructions do not count.
func TestMCPSelection(t *testing.T) {
	t.Parallel()

	m, err := mcp.NewManager(map[string]mcp.ServerConfig{
		"my-docs": {Command: "/unused", EnabledTools: []string{"read-file", "other", "disabled"}, DisabledTools: []string{"disabled"}},
	}, mcp.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	w := wiring{e: &Engine{cfg: Config{MCP: m, Tools: toolpolicy.Policy{Deny: []string{"mcp__my_docs__other"}}}}}
	for _, text := range []string{"@my-docs:docs://test", "Use my-docs", "MCP server my-docs", "mcp__my_docs", "mcp__my_docs__read_file()"} {
		_, want := w.selectMCP(nil, core.Request{Prompt: text}, nil)
		assert.Equal(t, map[string]bool{"my-docs": true}, want, text)
	}
	for _, text := range []string{
		"mcp__my_docs__other", "mcp__my_docs__disabled", "mcp__my_docs_more__read_file",
		"see this\n\n<resource server=foo>mcp__my_docs__read_file",
	} {
		_, want := w.selectMCP(nil, core.Request{Messages: []core.UserInput{
			{Text: "use my-docs", Role: core.RoleDeveloper}, {Text: text},
		}}, nil)
		assert.Equal(t, map[string]bool{"my-docs": false}, want, text)
	}
	role := newScope(engine.Scope{Tools: []string{"mcp__my_docs__read_file"}})
	_, want := w.selectMCP(role, core.Request{}, nil)
	assert.Equal(t, map[string]bool{"my-docs": true}, want)
	_, want = w.selectMCP(role, core.Request{DisallowedTools: []string{"mcp__my_docs__read_file"}}, nil)
	assert.Empty(t, want, "the only tool this role can see was excluded")
}

func TestMCPSelectionRawNames(t *testing.T) {
	t.Parallel()

	const exposed = "mcp__docs__read_file"
	for _, tc := range []struct {
		name              string
		enabled, disabled []string
		policy            toolpolicy.Policy
		want              bool
	}{
		{name: "unknown alias", disabled: []string{"read_file"}, want: true},
		{name: "possible alias explicitly enabled", enabled: []string{"read-file"}, disabled: []string{"read_file"}, want: true},
		{name: "only disabled spelling enabled", enabled: []string{"read_file"}, disabled: []string{"read_file"}},
		{name: "policy names disabled raw spelling", disabled: []string{"read_file"}, policy: toolpolicy.Policy{Allow: []string{exposed}}},
		{name: "deny sanitized name", policy: toolpolicy.Policy{Deny: []string{exposed}}},
		{name: "distinct allowed raw spelling", disabled: []string{"read_file"}, policy: toolpolicy.Policy{Allow: []string{"mcp__docs__read-file"}}, want: true},
		{name: "second configured spelling might be the only one offered", enabled: []string{"read-file", "read.file"}, policy: toolpolicy.Policy{Allow: []string{"mcp__docs__read.file"}}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := mcp.NewManager(map[string]mcp.ServerConfig{
				"docs": {Command: "/unused", EnabledTools: tc.enabled, DisabledTools: tc.disabled},
			}, mcp.Options{})
			require.NoError(t, err)
			t.Cleanup(func() { _ = m.Close() })
			w := wiring{e: &Engine{cfg: Config{MCP: m, Tools: tc.policy}}}
			role := newScope(engine.Scope{Tools: []string{exposed}})
			_, want := w.selectMCP(role, core.Request{}, nil)
			assert.Equal(t, tc.want, want["docs"])
			if !tc.want {
				assert.Empty(t, want, "no resource tool is in scope")
			}
			_, want = w.selectMCP(role, core.Request{DisallowedTools: []string{exposed}}, nil)
			assert.Empty(t, want, "a disallowed exposed name cannot start the server")
		})
	}
}
