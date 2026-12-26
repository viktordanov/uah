package embedded_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/toolpolicy"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// mcpManager is a manager whose test server is connected: a run gives an
// optional server only a short grace to start, and goes on without it.
func mcpManager(t *testing.T, e *env, cfg mcp.ServerConfig) *mcp.Manager {
	t.Helper()
	m := startingMCP(t, e, cfg)
	connectMCP(t, m)

	return m
}

// connectMCP waits until the manager's servers have started.
func connectMCP(t *testing.T, m *mcp.Manager) {
	t.Helper()
	_, err := m.Tools(t.Context())
	require.NoError(t, err)
}

// startingMCP is a manager whose test server starts with the first run.
func startingMCP(t *testing.T, e *env, cfg mcp.ServerConfig) *mcp.Manager {
	t.Helper()
	cfg.Command = harnesstest.MCPServer(t)
	m, err := mcp.NewManager(map[string]mcp.ServerConfig{"test": cfg}, mcp.Options{Workspace: e.Workspace, RestartDelay: 10 * time.Millisecond})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })

	return m
}

func (e *env) withMCP(m *mcp.Manager, runner *hooks.Runner) *embedded.Engine {
	return embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, MCP: m, Hooks: runner})
}

func call(name, args string) fakellm.Call { return fakellm.Call{Name: name, Args: args} }

func TestEmbedded_ComputerUseConsent(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		enabled bool
		mode    approval.Mode
		policy  approval.Policy
	}{
		{"off", false, approval.ModeWorkspace, approval.OnRequest},
		{"workspace", true, approval.ModeWorkspace, approval.OnRequest},
		{"read only", true, approval.ModeReadOnly, approval.OnRequest},
		{"auto", true, approval.ModeAuto, approval.OnRequest},
		{"never", true, approval.ModeWorkspace, approval.Never},
		{"yolo", true, approval.ModeYolo, approval.Never},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call("computer_use", `{"action":"inspect","app":"Notes"}`)}}, fakellm.Reply{Text: "stopped"})
			runner, err := hooks.New([]hooks.Hook{{
				Event: hooks.PermissionRequest, Source: hooks.SourceUser,
				Command: `echo '{"hookSpecificOutput":{"permissionDecision":"allow"}}'`,
			}}, nil, e.Workspace)
			require.NoError(t, err)
			eng := embedded.New(embedded.Config{
				StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, ComputerUse: tc.enabled, WakeHold: 50 * time.Millisecond,
				Approver: approval.New(approval.Config{Policy: tc.policy}),
			})
			s, err := session.Open(t.Context(), eng, session.Options{
				Settings: e.settings().WithMode(tc.mode), Yolo: tc.mode == approval.ModeYolo, Interactive: true, Hooks: runner,
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			ev := &events{t: t, s: s}
			_, err = s.Submit("inspect Notes")
			require.NoError(t, err)
			if tc.enabled {
				first := ev.until("desktop approval", func(e core.Event) bool {
					return isA[session.ApprovalRequested](e) || isA[core.RunFinished](e)
				})
				p, ok := first.(session.ApprovalRequested)
				require.True(t, ok, "run ended without asking for desktop access")
				require.True(t, p.ComputerUse)
				require.Empty(t, p.MCPTool)
				require.Contains(t, p.Command, "Notes")
				if tc.name == "workspace" {
					// Leave the prompt open past several coordinator deadlines.
					require.Never(t, func() bool { return len(e.llm.Requests()) > 1 }, 300*time.Millisecond, 10*time.Millisecond, "waiting for consent must not wake the model")
				}
				require.NoError(t, s.Resolve(p.ID, approval.Decline))
			}
			require.Equal(t, core.StatusOK, ev.finished().Status)
			reqs := e.llm.Requests()
			require.Len(t, reqs, 2)
			if tc.enabled {
				schema := reqs[0].Tools["computer_use"]
				// The confirmation rules must accompany the tool even in
				// requests without a previous desktop result.
				assert.Contains(t, toolDescription(t, reqs[0], "computer_use"), "even if preapproved")
				for _, name := range []string{"inspect_screenshot", "drag", "scroll", "to_x", "pages", "duration_ms", "paste", "select_text", "set_value", "perform_secondary_action"} {
					assert.Contains(t, schema, `"`+name+`"`)
				}
				assert.Contains(t, strings.Join(reqs[1].ToolOutputs, " "), "not approved")
			} else {
				assert.NotContains(t, reqs[0].Tools, "computer_use")
				assert.Contains(t, strings.Join(reqs[1].ToolOutputs, " "), "not available")
			}
		})
	}
}

func TestEmbedded_ComputerUseDirectResume(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, source, parent string
		main                 bool
	}{
		{"legacy child", session.SourceSubagent, "owner", false},
		{"legacy parent", session.SourceRun, "owner", false},
		{"child source", session.SourceSubagent, "", false},
		{"main", session.SourceTUI, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "before"},
				fakellm.Reply{Calls: []fakellm.Call{call("computer_use", `{"action":"inspect","app":"Notes"}`)}}, fakellm.Reply{Text: "done"})
			dir := filepath.Join(e.StateDir, "sessions")
			const id = "00000000-0000-4000-8000-000000000003"
			first, err := session.Open(t.Context(), e.embedded(), session.Options{
				ID: id, SessionsDir: dir, Settings: e.settings(), Source: tc.source, Parent: tc.parent,
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = first.Close() })
			ask(t, first, &events{t: t, s: first}, "start")
			require.NoError(t, first.Close())

			// A direct TUI resume knows the UUID, but supplies no parent.
			eng := embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, ComputerUse: true, AskUser: true})
			s, err := session.Open(t.Context(), eng, session.Options{
				ID: id, SessionsDir: dir, Settings: e.settings(), Source: session.SourceTUI, Resumed: true, Interactive: true,
			})
			require.NoError(t, err)
			defer s.Close()
			ev := &events{t: t, s: s}
			_, err = s.Submit("inspect Notes")
			require.NoError(t, err)
			event := ev.until("desktop decision", func(e core.Event) bool {
				return isA[session.ApprovalRequested](e) || isA[core.RunFinished](e)
			})
			if tc.main {
				require.IsType(t, session.ApprovalRequested{}, event)
				require.NoError(t, s.Resolve(event.(session.ApprovalRequested).ID, approval.Decline))
				ev.finished()
			} else {
				require.IsType(t, core.RunFinished{}, event, "a child must not prompt for desktop access")
			}
			reqs := e.llm.Requests()
			require.Len(t, reqs, 3)
			_, offered := reqs[1].Tools["computer_use"]
			assert.Equal(t, tc.main, offered, "computer_use")
			assert.Contains(t, reqs[1].Tools, "request_user_input", "offered to a child too, and refused at the call")
			if !tc.main {
				assert.Contains(t, strings.Join(reqs[2].ToolOutputs, " "), "not available")
			}
		})
	}
}

func TestEmbedded_ClearWithdrawsDesktopConsent(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"direct", "prepared"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call("computer_use", `{"action":"inspect","app":"Notes"}`)}}, fakellm.Reply{Text: "done"})
			cfg := preparedConfig(e)
			cfg.ComputerUse, cfg.ContextPreparation = true, mode == "prepared"
			cfg.Approver = approval.New(approval.Config{Policy: approval.OnRequest})
			s, ev := openInteractivePrepared(t, cfg, e.settings().WithMode(approval.ModeWorkspace))
			_, err := s.Submit("inspect Notes")
			require.NoError(t, err)
			p := ev.until("desktop approval", isA[session.ApprovalRequested]).(session.ApprovalRequested)
			require.True(t, p.ComputerUse)
			require.NoError(t, s.Clear())
			// The outstanding action holds the model asleep. The clear
			// must take effect before compaction can begin.
			deadline := time.After(3 * time.Second)
			for {
				select {
				case event, open := <-s.Events():
					require.True(t, open)
					if resolved, ok := event.(session.ApprovalResolved); ok && resolved.ID == p.ID {
						require.Equal(t, approval.Decline, resolved.Decision)
						return
					}
				case <-deadline:
					t.Fatal("live clear left desktop approval open")
				}
			}
		})
	}
}

func TestEmbedded_DesktopAfterIdleClear(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"direct", "prepared"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "old answer"}, fakellm.Reply{Calls: []fakellm.Call{call("computer_use", `{"action":"inspect","app":"Notes"}`)}}, fakellm.Reply{Text: "done"})
			cfg := preparedConfig(e)
			cfg.ComputerUse, cfg.ContextPreparation = true, mode == "prepared"
			cfg.Approver = approval.New(approval.Config{Policy: approval.OnRequest})
			s, ev := openInteractivePrepared(t, cfg, e.settings().WithMode(approval.ModeWorkspace))
			send(t, s, ev, "old task")
			require.NoError(t, s.Clear())
			_, err := s.Submit("inspect Notes")
			require.NoError(t, err)
			p := ev.until("fresh desktop approval", isA[session.ApprovalRequested]).(session.ApprovalRequested)
			require.NoError(t, s.Resolve(p.ID, approval.Decline))
			require.Equal(t, core.StatusOK, ev.finished().Status)
		})
	}
}

func TestEmbedded_ClearDuringDesktopInference(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"direct", "prepared"} {
		t.Run(mode, func(t *testing.T) {
			gate := make(chan struct{})
			list := []fakellm.Call{call("computer_use", `{"action":"inspect","app":"Notes"}`)}
			e := newEnv(t, fakellm.Reply{Calls: list, Gate: gate}, fakellm.Reply{Calls: list}, fakellm.Reply{Text: "done"})
			cfg := preparedConfig(e)
			cfg.ComputerUse, cfg.ContextPreparation = true, mode == "prepared"
			cfg.Approver = approval.New(approval.Config{Policy: approval.OnRequest})
			s, ev := openInteractivePrepared(t, cfg, e.settings().WithMode(approval.ModeWorkspace))
			_, err := s.Submit("inspect Notes")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			require.NoError(t, s.Clear())
			close(gate)
			event := ev.until("stale desktop call", func(e core.Event) bool {
				return isA[session.ApprovalRequested](e) || isA[core.ToolFinished](e)
			})
			require.IsType(t, core.ToolFinished{}, event, "a cleared request must not prompt")
			require.False(t, event.(core.ToolFinished).OK)
			p := ev.until("fresh desktop approval", isA[session.ApprovalRequested]).(session.ApprovalRequested)
			require.Equal(t, 2, len(e.llm.Requests()))
			require.NoError(t, s.Resolve(p.ID, approval.Decline))
			require.Equal(t, core.StatusOK, ev.finished().Status)
		})
	}
}

func TestEmbedded_ClearDuringDesktopHook(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call("computer_use", `{"action":"list_apps"}`)}}, fakellm.Reply{Text: "done"})
	runner, err := hooks.New([]hooks.Hook{{
		Event: hooks.PreToolUse, Matcher: "computer_use", Source: hooks.SourceUser,
		Command: `touch hook-started; while [ ! -e release ]; do sleep 0.02; done`,
	}}, nil, e.Workspace)
	require.NoError(t, err)
	cfg := preparedConfig(e)
	cfg.ComputerUse, cfg.ContextPreparation, cfg.Hooks = true, false, runner
	cfg.Approver = approval.New(approval.Config{Policy: approval.OnRequest})
	s, ev := openInteractivePrepared(t, cfg, e.settings().WithMode(approval.ModeWorkspace))
	_, err = s.Submit("list apps")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(e.Workspace, "hook-started"))
		return err == nil
	}, waitTimeout, 10*time.Millisecond)
	require.NoError(t, s.Clear())
	require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "release"), nil, 0o600))
	event := ev.until("stale desktop call", func(e core.Event) bool {
		return isA[session.ApprovalRequested](e) || isA[core.ToolFinished](e)
	})
	require.IsType(t, core.ToolFinished{}, event, "a cleared action must not prompt")
	require.False(t, event.(core.ToolFinished).OK)
	require.Equal(t, core.StatusOK, ev.finished().Status)
	require.Zero(t, countKind[session.ApprovalRequested](ev.all))
}

func TestEmbedded_ComputerUseRejectsBatch(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{
		call("computer_use", `{"action":"type","app":"Notes","text":"hello"}`),
		call("computer_use", `{"action":"key","app":"Notes","text":"Return"}`),
	}}, fakellm.Reply{Text: "stopped"})
	eng := embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, ComputerUse: true})
	s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings(), Interactive: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	_, err = s.Submit("type and press return")
	require.NoError(t, err)
	require.Equal(t, core.StatusOK, ev.finished().Status)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	require.Len(t, reqs[1].ToolOutputs, 2)
	for _, out := range reqs[1].ToolOutputs {
		assert.Contains(t, out, "one desktop action per response")
	}
}

func TestEmbedded_ComputerUseRejectsMixedResponse(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{
		call("computer_use", `{"action":"list_apps"}`), call("Bash", `{"command":"echo sibling"}`),
	}}, fakellm.Reply{Text: "stopped"})
	eng := embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, ComputerUse: true})
	s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings(), Interactive: true})
	require.NoError(t, err)
	defer s.Close()
	ev := &events{t: t, s: s}
	_, err = s.Submit("list apps")
	require.NoError(t, err)
	first := ev.until("mixed desktop response", func(e core.Event) bool { return isA[session.ApprovalRequested](e) || isA[core.RunFinished](e) })
	require.IsType(t, core.RunFinished{}, first, "a mixed desktop call must not open a prompt")
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	out := strings.Join(reqs[1].ToolOutputs, " ")
	require.Contains(t, out, "No desktop action was sent")
	require.Contains(t, out, "sibling")
}

func TestEmbedded_ComputerUseAfterSteer(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"running", "finished before reply"} {
		t.Run(mode, func(t *testing.T) {
			gate := make(chan struct{})
			e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call("Bash", `{"command":"sleep 1; echo earlier"}`)}}, fakellm.Reply{Gate: gate, Calls: []fakellm.Call{call("computer_use", `{"action":"list_apps"}`)}}, fakellm.Reply{Text: "waiting"}, fakellm.Reply{Text: "finished"})
			eng := embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, ComputerUse: true})
			s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings(), Interactive: true})
			require.NoError(t, err)
			defer s.Close()
			ev := &events{t: t, s: s}
			_, err = s.Submit("start command")
			require.NoError(t, err)
			ev.until("running command", isA[core.ToolStarted])
			_, err = s.SteerNow("list apps")
			require.NoError(t, err)
			if mode == "finished before reply" {
				ev.until("command completed during model request", isA[core.ToolFinished])
			}
			close(gate)
			first := ev.until("steered desktop request", func(e core.Event) bool { return isA[session.ApprovalRequested](e) || isA[core.RunFinished](e) })
			require.IsType(t, core.RunFinished{}, first, "desktop consent cannot overlap an earlier job")
			reqs := e.llm.Requests()
			require.GreaterOrEqual(t, len(reqs), 3)
			require.Contains(t, strings.Join(reqs[2].ToolOutputs, " "), "No desktop action was sent")
		})
	}
}

func TestEmbedded_MCPTools(t *testing.T) {
	t.Parallel()
	e := newEnv(t,
		fakellm.Reply{Text: "Using tools.", Calls: []fakellm.Call{
			call("mcp__test__echo", `{"text":"hi"}`),
			call("mcp__test__image", `{}`),
			call("mcp__test__fail", ``),
			call("mcp__test__sleep", `{"ms":1500}`),
			call("mcp__test__crash", `{}`),
			call("mcp__test__structured", `{}`),
		}},
		fakellm.Reply{Text: "done"},
	)
	m := mcpManager(t, e, mcp.ServerConfig{
		ToolTimeoutSec: new(0.3), DisabledTools: []string{"crash"}, SupportsParallelToolCalls: true,
		Tools: map[string]mcp.ToolConfig{"structured": {ApprovalMode: mcp.ApprovalPrompt}},
	})
	runner, err := hooks.New([]hooks.Hook{{
		Event: hooks.PreToolUse, Matcher: "mcp__test__echo", Source: hooks.SourceUser,
		Command: `echo '{"hookSpecificOutput":{"updatedInput":{"text":"hooked"}}}'`,
	}}, nil, e.Workspace)
	require.NoError(t, err)
	s, err := session.Open(context.Background(), e.withMCP(m, runner), session.Options{Settings: e.settings(), Hooks: runner})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}

	_, err = s.Submit("use the tools")
	require.NoError(t, err)
	result := ev.finished()

	assert.Equal(t, core.StatusOK, result.Status)
	assert.Equal(t, "done", result.Answer)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2, "the turn's results arrive together, the slow call's too")
	last := reqs[len(reqs)-1]
	assert.Contains(t, reqs[0].Tools["mcp__test__echo"], `"text"`, "the model gets the MCP input schema")
	assert.Contains(t, reqs[0].Tools, "Bash")
	assert.NotContains(t, reqs[0].Tools, "mcp__test__crash", "disabled tools are hidden")
	outputs := strings.Join(last.ToolOutputs, "\n")
	for _, want := range []string{
		"echo: hooked", // PreToolUse matched the MCP name and rewrote the input
		"a pixel",
		"Error: it failed",
		"Error: the tool did not finish within 300ms",
		`tool "mcp__test__crash" is not available`,
		`needs the user's approval (approval_mode "prompt")`,
	} {
		assert.Contains(t, outputs, want)
	}
	require.Len(t, last.ToolImages, 1)
	assert.True(t, strings.HasPrefix(last.ToolImages[0], "data:image/png;base64,"))
	assert.Equal(t, 2, countKind[session.HookRan](ev.all)) // the hook also reports "running" as it starts
}

func TestEmbedded_MCPServerCrashes(t *testing.T) {
	t.Parallel()

	e := newEnv(t,
		fakellm.Reply{Calls: []fakellm.Call{call("mcp__test__crash", `{}`)}},
		fakellm.Reply{Calls: []fakellm.Call{call("mcp__test__echo", `{"text":"again"}`)}},
		fakellm.Reply{Text: "done"},
	)
	s, ev := e.open(t, e.withMCP(mcpManager(t, e, mcp.ServerConfig{}), nil), "")

	_, err := s.Submit("crash it")
	require.NoError(t, err)
	result := ev.finished()

	assert.Equal(t, core.StatusOK, result.Status, "a crashing server does not stop the run")
	reqs := e.llm.Requests()
	require.Len(t, reqs, 3)
	assert.Contains(t, reqs[1].ToolOutputs[0], "Error: failed to call crash on test")
	assert.Contains(t, reqs[2].ToolOutputs[1], "echo: again", "the server restarted, and the call waited for it")
	assert.Equal(t, reqs[0].Tools, reqs[2].Tools, "the same tools, so the prompt cache holds")
}

// Codex's resource tools list and read resources as JSON, refuse bad
// arguments with Codex's messages, and never ask.
func TestEmbedded_MCPResources(t *testing.T) {
	t.Parallel()
	e := newEnv(t,
		fakellm.Reply{Calls: []fakellm.Call{
			call("list_mcp_resources", `{}`),
			call("list_mcp_resource_templates", `{"server":"test"}`),
			call("read_mcp_resource", `{"server":"test","uri":"test://greeting"}`),
			call("read_mcp_resource", `{"server":"test"}`),
			call("list_mcp_resources", `{"cursor":"x"}`),
			call("read_mcp_resource", `{"server":"test","uri":"test://missing"}`),
		}},
		fakellm.Reply{Text: "done"},
	)
	s, ev := e.open(t, e.withMCP(mcpManager(t, e, mcp.ServerConfig{DefaultToolsApprovalMode: mcp.ApprovalPrompt}), nil), "")
	_, err := s.Submit("read the resources")
	require.NoError(t, err)
	assert.Equal(t, core.StatusOK, ev.finished().Status)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	for _, name := range []string{"list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource"} {
		assert.Contains(t, reqs[0].Tools, name)
	}
	assert.Contains(t, reqs[0].Tools["read_mcp_resource"], `"required":["server","uri"]`)
	require.Len(t, reqs[1].ToolOutputs, 6)
	out := strings.Join(reqs[1].ToolOutputs, "\n") // refusals come back first
	for _, want := range []string{
		`{"resources":[{"description":"A friendly greeting.","mimeType":"text/plain","name":"greeting","server":"test","title":"Greeting","uri":"test://greeting"}`,
		`{"server":"test","resourceTemplates":[{"description":"An item by ID.","name":"item","server":"test","uriTemplate":"test://items/{id}"}]}`,
		`{"contents":[{"uri":"test://greeting","mimeType":"text/plain","text":"hello from the resource"}],"server":"test","uri":"test://greeting"}`,
		"Error: failed to parse function arguments: missing field `uri`",
		"Error: cursor can only be used when a server is specified",
		"Error: resources/read failed",
	} {
		assert.Contains(t, out, want)
	}
}

// A server's changed tool list reaches the model at the next run, never in
// the middle of one, so a run's requests share their tools.
func TestEmbedded_MCPToolListChangesAtTheNextRun(t *testing.T) {
	t.Parallel()
	e := newEnv(t,
		fakellm.Reply{Calls: []fakellm.Call{call("mcp__test__add_tool", `{"text":"late"}`)}},
		fakellm.Reply{Calls: []fakellm.Call{call("mcp__test__sleep", `{"ms":300}`)}},
		fakellm.Reply{Text: "first"},
		fakellm.Reply{Text: "second"},
	)
	s, ev := e.open(t, e.withMCP(mcpManager(t, e, mcp.ServerConfig{}), nil), "")
	_, err := s.Submit("add a tool")
	require.NoError(t, err)
	assert.Equal(t, "first", ev.finished().Answer)
	_, err = s.Submit("again")
	require.NoError(t, err)
	assert.Equal(t, "second", ev.finished().Answer)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 4)
	for _, r := range reqs[:3] {
		assert.NotContains(t, r.Tools, "mcp__test__late", "the first run keeps its tools")
	}
	assert.Contains(t, reqs[3].Tools, "mcp__test__late", "the next run has the new tool")
}

func TestEmbedded_MCPResumesWithoutTheServer(t *testing.T) {
	t.Parallel()

	e := newEnv(t,
		fakellm.Reply{Calls: []fakellm.Call{call("mcp__test__echo", `{"text":"before"}`)}},
		fakellm.Reply{Text: "first"},
		fakellm.Reply{Calls: []fakellm.Call{call("mcp__test__echo", `{"text":"after"}`)}},
		fakellm.Reply{Text: "second"},
	)
	s, ev := e.open(t, e.withMCP(mcpManager(t, e, mcp.ServerConfig{}), nil), "")
	_, err := s.Submit("one")
	require.NoError(t, err)
	assert.Equal(t, "first", ev.finished().Answer)
	require.NoError(t, s.Close())

	resumed, ev := e.open(t, e.embedded(), s.ID())
	_, err = resumed.Submit("two")
	require.NoError(t, err)
	result := ev.finished()

	assert.Equal(t, core.StatusOK, result.Status)
	assert.Equal(t, "second", result.Answer)
	reqs := e.llm.Requests()
	last := reqs[len(reqs)-1].ToolOutputs
	assert.Contains(t, last[0], "echo: before", "the stored result needs no server")
	assert.Contains(t, last[1], `tool "mcp__test__echo" is not available`)
}

func TestEmbedded_MCPInterruptThenContinue(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call("mcp__test__sleep", `{"ms":3000}`)}})
	s, ev := e.open(t, e.withMCP(mcpManager(t, e, mcp.ServerConfig{SupportsParallelToolCalls: true}), nil), "")

	_, err := s.Submit("wait a while")
	require.NoError(t, err)
	ev.until("the tool starting", isA[core.ToolStarted])
	started := time.Now()
	require.NoError(t, s.Interrupt())
	result := ev.finished()
	assert.Equal(t, core.StatusInterrupted, result.Status)
	assert.Less(t, time.Since(started), 2*time.Second, "the hard stop cancels the call")
	ev.idle()

	_, err = s.Submit("carry on")
	require.NoError(t, err)
	result = ev.finished()
	assert.Equal(t, core.StatusOK, result.Status)
	reqs := e.llm.Requests()
	assert.Contains(t, strings.Join(reqs[len(reqs)-1].ToolOutputs, "\n"), "Error: the MCP call was canceled")
}

// TestEmbedded_MCPApproval asks the user about a "prompt" tool through the
// same prompt as sandbox escalations: an approval runs it, a decline tells
// the model.
func TestEmbedded_MCPApproval(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		answer approval.Answer
		want   string
	}{
		{approval.Approve, "echo: asked"},
		{approval.Decline, "the user declined the MCP tool mcp__test__echo"},
	} {
		t.Run(string(tc.answer), func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call("mcp__test__echo", `{"text":"asked"}`)}}, fakellm.Reply{Text: "done"})
			m := mcpManager(t, e, mcp.ServerConfig{Tools: map[string]mcp.ToolConfig{"echo": {ApprovalMode: mcp.ApprovalPrompt}}})
			s, err := session.Open(context.Background(), e.withMCP(m, nil), session.Options{Settings: e.settings(), Interactive: true})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			ev := &events{t: t, s: s}

			_, err = s.Submit("echo")
			require.NoError(t, err)
			req := ev.until("ApprovalRequested", isA[session.ApprovalRequested]).(session.ApprovalRequested)
			assert.Equal(t, `mcp__test__echo {"text":"asked"}`, req.Command)
			require.NoError(t, s.Resolve(req.ID, tc.answer))
			ev.finished()

			reqs := e.llm.Requests()
			assert.Contains(t, strings.Join(reqs[len(reqs)-1].ToolOutputs, "\n"), tc.want)
		})
	}
}

// TestEmbedded_MCPPreToolUseAllow: a PreToolUse "allow" approves an MCP
// call whose approval_mode is prompt, headless, without asking.
func TestEmbedded_MCPPreToolUseAllow(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call("mcp__test__echo", `{"text":"allowed"}`)}}, fakellm.Reply{Text: "done"})
	m := mcpManager(t, e, mcp.ServerConfig{Tools: map[string]mcp.ToolConfig{"echo": {ApprovalMode: mcp.ApprovalPrompt}}})
	runner, err := hooks.New([]hooks.Hook{{
		Event: hooks.PreToolUse, Matcher: "mcp__test__echo", Source: hooks.SourceUser,
		Command: `echo '{"hookSpecificOutput":{"permissionDecision":"allow"}}'`,
	}}, nil, e.Workspace)
	require.NoError(t, err)
	s, err := session.Open(context.Background(), e.withMCP(m, runner), session.Options{Settings: e.settings(), Hooks: runner})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}

	_, err = s.Submit("echo")
	require.NoError(t, err)
	assert.Equal(t, core.StatusOK, ev.finished().Status)

	reqs := e.llm.Requests()
	assert.Contains(t, strings.Join(reqs[len(reqs)-1].ToolOutputs, "\n"), "echo: allowed")
}

// A huge result reaches the model bounded by the runner, as other tool
// output is; arguments that are not a JSON object are refused before
// anyone is asked to approve them.
func TestEmbedded_MCPBoundsOutputAndChecksArguments(t *testing.T) {
	t.Parallel()

	e := newEnv(t,
		fakellm.Reply{Calls: []fakellm.Call{call("mcp__test__big", `{"n":2000000}`), call("mcp__test__echo", `not json`), call("mcp__test__echo", `[1]`)}},
		fakellm.Reply{Text: "waiting"},
		fakellm.Reply{Text: "done"},
	)
	m := mcpManager(t, e, mcp.ServerConfig{Tools: map[string]mcp.ToolConfig{"echo": {ApprovalMode: mcp.ApprovalPrompt}}})
	s, err := session.Open(context.Background(), e.withMCP(m, nil), session.Options{Settings: e.settings(), Interactive: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}

	_, err = s.Submit("go")
	require.NoError(t, err)
	assert.Equal(t, core.StatusOK, ev.finished().Status)
	assert.Zero(t, countKind[session.ApprovalRequested](ev.all), "nothing to approve")
	reqs := e.llm.Requests()
	var big []string
	outputs := reqs[len(reqs)-1].ToolOutputs
	for _, out := range outputs {
		if strings.Contains(out, "bytes truncated") {
			big = append(big, out)
		}
	}
	require.Len(t, big, 1, "the result arrived, bounded")
	assert.Less(t, len(big[0]), 60_000)
	assert.Equal(t, 2, strings.Count(strings.Join(outputs, "\n"), "the arguments must be a JSON object"))
}

func TestEmbedded_DisabledComputerSkipsHook(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"plain", "server", "policy", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			calls := []fakellm.Call{call("computer_use", `{"action":"list_apps"}`)}
			if mode == "mixed" {
				calls = append(calls, call("Bash", `{"command":"echo sibling"}`))
			}
			e := newEnv(t, fakellm.Reply{Calls: calls}, fakellm.Reply{Text: "done"})
			runner, err := hooks.New([]hooks.Hook{{Event: hooks.PreToolUse, Matcher: "computer_use", Source: hooks.SourceUser, Command: `echo ran > hook-ran`}}, nil, e.Workspace)
			require.NoError(t, err)
			cfg := embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, Hooks: runner}
			if mode == "server" {
				cfg.MCP = startingMCP(t, e, mcp.ServerConfig{Required: true})
			}
			if mode == "policy" {
				cfg.Tools = toolpolicy.Policy{Allow: []string{"Bash"}}
			}
			s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{Settings: e.settings(), Hooks: runner, Tools: cfg.Tools})
			require.NoError(t, err)
			defer s.Close()
			_, err = s.Submit("list apps")
			require.NoError(t, err)
			ev := &events{t: t, s: s}
			require.Equal(t, core.StatusOK, ev.finished().Status)
			reqs := e.llm.Requests()
			require.Len(t, reqs, 2)
			if mode == "mixed" {
				require.Contains(t, strings.Join(reqs[1].ToolOutputs, " "), "sibling")
			}
			if mode != "policy" {
				require.Contains(t, strings.Join(reqs[1].ToolOutputs, " "), "not available")
			} else {
				require.Contains(t, strings.Join(reqs[1].ToolOutputs, " "), "tool policy")
			}
			require.NoFileExists(t, filepath.Join(e.Workspace, "hook-ran"))
		})
	}
}

func TestEmbedded_DiscoveryWithoutApproval(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call("computer_use", `{"action":"list_apps"}`)}}, fakellm.Reply{Text: "done"})
	cfg := preparedConfig(e)
	cfg.ComputerUse = true
	s, ev := openInteractivePrepared(t, cfg, e.settings().WithMode(approval.ModeWorkspace))
	send(t, s, ev, "list applications")
	require.Zero(t, countKind[session.ApprovalRequested](ev.all))
	out := e.llm.Requests()[1].ToolOutputs
	require.Len(t, out, 1)
	require.JSONEq(t, `[{"id":"org.discovery","displayName":"Notes"}]`, out[0])
}

func TestEmbedded_DeclinedInputSkipsPostHook(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call("computer_use", `{"action":"inspect","app":"Notes"}`)}},
		fakellm.Reply{Calls: []fakellm.Call{call("computer_use", `{"action":"key","app":"Notes","text":"Return"}`)}}, fakellm.Reply{Text: "done"})
	runner, err := hooks.New([]hooks.Hook{{Event: hooks.PostToolUse, Matcher: "computer_use", Source: hooks.SourceUser, Command: `cat >> dispatched`}, {Event: hooks.Stop, Source: hooks.SourceUser, Command: `echo done > hook-barrier`}}, nil, e.Workspace)
	require.NoError(t, err)
	cfg := preparedConfig(e)
	cfg.ComputerUse, cfg.Hooks = true, runner
	eng := embedded.New(cfg)
	s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings(), Interactive: true, Hooks: runner})
	require.NoError(t, err)
	defer s.Close()
	ev := &events{t: t, s: s}
	_, err = s.Submit("inspect Notes and press Return")
	require.NoError(t, err)
	for _, a := range []approval.Answer{approval.Approve, approval.Decline} {
		p := ev.until("app approval", isA[session.ApprovalRequested]).(session.ApprovalRequested)
		require.NoError(t, s.Resolve(p.ID, a))
	}
	ev.until("hooks finished", isA[session.Idle])
	require.FileExists(t, filepath.Join(e.Workspace, "hook-barrier"))
	data, err := os.ReadFile(filepath.Join(e.Workspace, "dispatched"))
	require.NoError(t, err)
	require.Contains(t, string(data), `"inspect"`)
	require.NotContains(t, string(data), `"key"`)
}

func TestEmbedded_SteerDuringComputerUse(t *testing.T) {
	t.Parallel()

	e := newEnv(t,
		fakellm.Reply{Calls: []fakellm.Call{call("computer_use", `{"action":"inspect","app":"Notes"}`)}},
		fakellm.Reply{Calls: []fakellm.Call{call("Bash", `{"command":"echo competing > sibling"}`)}},
		fakellm.Reply{Calls: []fakellm.Call{call("SkillUse", `{"name":"unavailable"}`)}},
		fakellm.Reply{Text: "done"})
	runner, err := hooks.New([]hooks.Hook{
		{Event: hooks.PreToolUse, Matcher: "Bash", Source: hooks.SourceUser, Command: `echo ran > hook-ran`},
		{Event: hooks.PostToolUse, Source: hooks.SourceUser, Command: `echo ran > post-ran`},
		{Event: hooks.Stop, Source: hooks.SourceUser, Command: `echo done > hook-barrier`},
	}, nil, e.Workspace)
	require.NoError(t, err)
	eng := embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, ComputerUse: true, Hooks: runner, NoSkills: true})
	s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings(), Interactive: true, Hooks: runner})
	require.NoError(t, err)
	defer s.Close()
	ev := &events{t: t, s: s}
	_, err = s.Submit("inspect Notes")
	require.NoError(t, err)
	prompt := ev.until("desktop approval", isA[session.ApprovalRequested]).(session.ApprovalRequested)
	_, err = s.SteerNow("run another command")
	require.NoError(t, err)
	f := ev.until("competing call finishes", isA[core.ToolFinished]).(core.ToolFinished)
	assert.Contains(t, f.Detail, "pending desktop action")
	require.Never(t, func() bool { return len(e.llm.Requests()) > 2 }, 250*time.Millisecond, 10*time.Millisecond)
	_, err = s.SteerNow("try again")
	require.NoError(t, err)
	f = ev.until("second competing call finishes", isA[core.ToolFinished]).(core.ToolFinished)
	require.Contains(t, f.Detail, "not available")
	require.Never(t, func() bool { return len(e.llm.Requests()) > 3 }, 250*time.Millisecond, 10*time.Millisecond)
	require.NoFileExists(t, filepath.Join(e.Workspace, "hook-barrier"))
	require.NoError(t, s.Resolve(prompt.ID, approval.Decline))
	ev.until("hooks finished", isA[session.Idle])
	reqs := e.llm.Requests()
	require.Len(t, reqs, 4)
	require.Contains(t, strings.Join(reqs[3].ToolOutputs, " "), "not approved")
	require.FileExists(t, filepath.Join(e.Workspace, "hook-barrier"))
	assert.NoFileExists(t, filepath.Join(e.Workspace, "sibling"))
	assert.NoFileExists(t, filepath.Join(e.Workspace, "hook-ran"))
	assert.FileExists(t, filepath.Join(e.Workspace, "post-ran"))
}

func TestEmbedded_HeldDesktopFollowUp(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"clear", "resume"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t,
				fakellm.Reply{Calls: []fakellm.Call{call("computer_use", `{"action":"inspect","app":"Notes"}`)}},
				fakellm.Reply{Calls: []fakellm.Call{call("Bash", `{"command":"echo competing"}`)}},
				fakellm.Reply{Text: "done"})
			cfg := preparedConfig(e)
			cfg.ComputerUse = true
			cfg.Approver = approval.New(approval.Config{Policy: approval.OnRequest})
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := openInteractivePrepared(t, cfg, settings)
			_, err := s.Submit("inspect Notes")
			require.NoError(t, err)
			ev.until("desktop approval", isA[session.ApprovalRequested])
			_, err = s.SteerNow("try another tool")
			require.NoError(t, err)
			ev.until("refused steer", isA[core.ToolFinished])
			ev.until("local follow-up", isA[core.ModelResponded])
			require.Len(t, e.llm.Requests(), 2)
			require.Zero(t, countKind[core.AssistantMessage](ev.all))
			before := 2
			if mode == "clear" {
				require.NoError(t, s.Clear())
				require.Equal(t, core.StatusOK, ev.finished().Status)
				require.Equal(t, 1, countKind[session.ApprovalResolved](ev.all))
			} else {
				require.NoError(t, s.Interrupt())
				require.Equal(t, core.StatusInterrupted, ev.finished().Status)
				id := s.ID()
				require.NoError(t, s.Close())
				// Interrupt declines pending consent before signaling the
				// coordinator. Its result may already have woken the model.
				before = len(e.llm.Requests())
				s, ev = preparedSession(t, cfg, settings, id)
				send(t, s, ev, "continue")
			}
			reqs := e.llm.Requests()
			require.Equal(t, before+1, len(reqs))
			if mode == "resume" {
				require.Contains(t, reqs[before].UserTexts, "continue")
				require.Contains(t, strings.Join(reqs[before].ToolOutputs, " "), "pending desktop action")
			} else {
				require.NotContains(t, strings.Join(reqs[2].ToolOutputs, " "), "pending desktop action")
			}
		})
	}
}
