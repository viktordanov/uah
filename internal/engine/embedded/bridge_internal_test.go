package embedded

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool/bash"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/toolbridge"
	"github.com/viktordanov/uah/testing/harnesstest"
)

func TestBridge_DesktopBeforeStartUpdate(t *testing.T) {
	t.Parallel()

	c := newCommands(t.Context(), 0)
	computer := mcp.NewComputer(t.Context(), "test", nil, nil)
	defer computer.Close()
	c.scripts["starting"] = &desktopScript{command: computer.NewCommand("check.sh")}
	br := &bridge{state: bridgeState{desktop: c}}
	client := context.WithValue(t.Context(), commandKey{}, "42@1")
	reply := make(chan toolbridge.Response, 1)
	go func() {
		reply <- br.answer(client, toolbridge.Request{Op: toolbridge.OpDescribe, Name: mcp.ComputerTool})
	}()
	require.Eventually(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.bound != nil
	}, time.Second, time.Millisecond)
	op := operation.Operation{ID: "starting", Type: operation.TypeShell, Version: operation.VersionShell, MaxOutputLength: operation.DefaultMaxOutputLength}
	op.State = []byte(`{"ProcessGroupID":42,"ProcessGroupStart":"boot/1"}`)
	c.note(op)
	got := <-reply
	require.True(t, got.OK, got.Error)
	computer.ForgetObservation()
	require.Empty(t, br.answer(client, toolbridge.Request{Op: toolbridge.OpList}).Tools)
	require.False(t, br.answer(client, toolbridge.Request{Op: toolbridge.OpDescribe, Name: mcp.ComputerTool}).OK)
}

func TestBridge_ClearBeforeShellStart(t *testing.T) {
	t.Parallel()

	c := newCommands(t.Context(), 0)
	c.computer = mcp.NewComputer(t.Context(), "test", nil, nil)
	defer c.computer.Close()
	comp := &compactor{forgetDesktop: c.computer.ForgetObservation}
	c.clearing = comp.clearing
	op := shellStatus(t, "turn", "call", "ok").Operations[0]
	op.Status = operation.StatusReady
	script := c.computer.NewCommand("check.sh")
	c.approved = map[operation.ID]*approvedCommand{op.ID: {command: "check.sh", generation: script.Generation(), script: script}}
	comp.reserveClear()
	m := &commandManager{Manager: &fakeOperations{}, c: c}
	require.NoError(t, m.Add(op))
	require.Empty(t, c.scripts)
}

func TestBridge_RetireBeforeClientReturns(t *testing.T) {
	t.Parallel()

	c := newCommands(t.Context(), 0)
	computer := mcp.NewComputer(t.Context(), "test", nil, nil)
	defer computer.Close()
	ctx, cancel := context.WithCancel(t.Context())
	s := &desktopScript{id: "shell", peer: "42@1", command: computer.NewCommand("check.sh"), ctx: ctx, stop: cancel}
	c.scripts[s.id] = s
	require.Same(t, s, c.scriptFor(t.Context(), s.peer))
	c.note(operation.Operation{ID: s.id, Type: operation.TypeShell, Status: operation.StatusCompleted})
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.Nil(t, c.scriptFor(t.Context(), s.peer))
}

func TestBridge_ClearDuringFirstDesktopHook(t *testing.T) {
	t.Parallel()

	c := newCommands(t.Context(), 0)
	c.history = newToolHistory()
	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "cli", Name: "Bash"}}
	status := shellStatus(t, "script", "cli", "private")
	status.Operations[0].Status = operation.StatusAwaiting
	c.history.record("s", sessionstore.Item{Sequence: 1, Data: sessionstore.ModelResponse{TurnID: "script", Response: llm.Response{Output: []llm.Item{call}}}})
	c.history.record("s", sessionstore.Item{Sequence: 2, Data: status})
	computer := mcp.NewComputer(t.Context(), "test", nil, nil)
	defer computer.Close()
	c.scripts["job"] = &desktopScript{id: "job", peer: "42@1", command: computer.NewCommand("check.sh"), ctx: t.Context()}
	dir := t.TempDir()
	runner, err := hooks.New([]hooks.Hook{{Event: hooks.PreToolUse, Source: hooks.SourceUser, Matcher: mcp.ComputerTool,
		Command: "touch started\nwhile [ ! -f release ]; do sleep 0.02; done"}}, nil, dir)
	require.NoError(t, err)
	br := &bridge{state: bridgeState{desktop: c, hooks: runner, hookBase: hooks.Input{Event: hooks.PreToolUse, Cwd: dir}}}
	client, cancel := context.WithTimeout(context.WithValue(t.Context(), commandKey{}, "42@1"), 8*time.Second)
	defer cancel()
	done := make(chan toolbridge.Response, 1)
	go func() {
		done <- br.answer(client, toolbridge.Request{Op: toolbridge.OpCall, Name: mcp.ComputerTool, Arguments: json.RawMessage(`{"action":"list_apps"}`)})
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "started"))
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	computer.ForgetObservation()
	rec := compaction.Record{ClearedResults: c.history.clearedDesktopCalls([]llm.Item{call}, false)}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "release"), nil, 0o600))
	require.Contains(t, (<-done).Error, "context changed")
	require.Empty(t, compaction.ProjectTail([]llm.Item{factResult("cli", "private")}, rec))
}

func TestBridge_DesktopScope(t *testing.T) {
	t.Parallel()

	prompt := make(chan approval.Prompt, 1)
	computer := fixtureComputer(t.Context(), "test", func(ctx context.Context, p approval.Prompt) approval.Answer {
		prompt <- p
		<-ctx.Done()
		return approval.Decline
	}, nil)
	defer computer.Close()
	c := newCommands(t.Context(), 0)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	c.scripts["active"] = &desktopScript{id: "active", peer: "42@1", command: computer.NewCommand("check.sh"), ctx: ctx, stop: stop}
	br := &bridge{state: bridgeState{desktop: c, hookBase: hooks.Input{Event: hooks.PreToolUse, Cwd: t.TempDir()}}}
	req := toolbridge.Request{Op: toolbridge.OpCall, Name: mcp.ComputerTool, Arguments: json.RawMessage(`{"action":"list_apps"}`)}
	for _, peer := range []string{"", "self", "42@2", "43@1"} {
		other := context.WithValue(t.Context(), commandKey{}, peer)
		assert.Empty(t, br.answer(other, toolbridge.Request{Op: toolbridge.OpList}).Tools)
		assert.Contains(t, br.answer(other, req).Error, "no tool")
	}
	client, cancel := context.WithTimeout(context.WithValue(t.Context(), commandKey{}, "42@1"), 8*time.Second)
	defer cancel()
	runner, err := hooks.New([]hooks.Hook{{Event: hooks.PreToolUse, Source: hooks.SourceUser, Matcher: mcp.ComputerTool, Command: "echo blocked >&2; exit 2"}}, nil, t.TempDir())
	require.NoError(t, err)
	br.state.hooks = runner
	require.Contains(t, br.answer(client, req).Error, "blocked by a PreToolUse hook")
	computer.ForgetObservation()
	require.Contains(t, br.answer(client, req).Error, "no tool", "an invalidated command cannot trigger the hook")
	c.scripts["active"].command = computer.NewCommand("check.sh")
	runner, err = hooks.New([]hooks.Hook{{Event: hooks.PreToolUse, Source: hooks.SourceUser, Matcher: mcp.ComputerTool, Command: `echo '{"hookSpecificOutput":{"permissionDecision":"allow","updatedInput":{"action":"inspect","app":"Notes"}}}'`}}, nil, t.TempDir())
	require.NoError(t, err)
	br.state.hooks = runner
	var transcript string
	br.state.notify = func(e core.Event) { transcript = e.(engine.ToolBridgeCalled).Arguments }
	req.Arguments = json.RawMessage(`{"action":"list_apps"}`)
	done := make(chan toolbridge.Response, 1)
	go func() { done <- br.answer(client, req) }()
	select {
	case p := <-prompt:
		require.Contains(t, p.Command, "check.sh")
		require.JSONEq(t, `{"action":"inspect","app":"Notes"}`, string(p.Input))
	case <-time.After(5 * time.Second):
		t.Fatal("expected app consent")
	}
	// A normal Bash deadline may wake the model while this prompt is
	// open. Neither a direct call nor a second script can race it.
	_, err = computer.Call(client, req.Arguments)
	require.ErrorContains(t, err, "busy")
	_, err = computer.NewCommand("another.sh").Call(client, req.Arguments, nil)
	require.ErrorContains(t, err, "busy")
	c.mu.Lock()
	c.retireScript("active")
	c.mu.Unlock()
	select {
	case resp := <-done:
		require.Regexp(t, "withdrawn|canceled", resp.Error)
		require.JSONEq(t, `{"action":"inspect","app":"Notes"}`, transcript)
	case <-time.After(time.Second):
		t.Fatal("command exit did not cancel approval")
	}
	require.Contains(t, br.answer(client, req).Error, "no tool")
}

// TestBridge_RefusesProcessesOutsideThisUah: a process that is not this
// uah's descendant is refused also with the right token, as another uah's
// command, which could read that uah's tokens, would be.
func TestBridge_RefusesProcessesOutsideThisUah(t *testing.T) {
	t.Parallel()

	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	short, err := os.MkdirTemp("/tmp", "br")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	br, err := listenBridge(filepath.Join(short, "tmp"), filepath.Join(short, "ops"))
	require.NoError(t, err)
	br.wg.Go(br.serve)
	t.Cleanup(br.close)
	dir := filepath.Join(short, "tmp")

	own, err := toolbridge.Do(t.Context(), dir, toolbridge.Request{Op: toolbridge.OpList, Token: br.token})
	require.NoError(t, err)
	assert.True(t, own.OK, "this process's own request: %s", own.Error)

	// A detached process: its parent exits first, so init or launchd
	// adopts it before it connects.
	out := filepath.Join(short, "out")
	script := `import os,socket,time; time.sleep(0.5); os.chdir(os.environ["D"]); s=socket.socket(socket.AF_UNIX); s.connect("` + toolbridge.SocketName + `"); ` +
		`s.sendall(('{"op":"list","token":"' + os.environ["T"] + '"}\n').encode()); open(os.environ["O"],"w").write(s.makefile().readline())`
	cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", `"$P" -c "$S" >/dev/null 2>&1 &`)
	cmd.Env = append(os.Environ(), "P="+python, "S="+script, "D="+dir, "T="+br.token, "O="+out)
	require.NoError(t, cmd.Run())
	deadline := time.Now().Add(10 * time.Second)
	var got []byte
	for time.Now().Before(deadline) {
		if got, err = os.ReadFile(out); err == nil && len(got) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	require.NotEmpty(t, got, "the detached process never answered")
	assert.Contains(t, string(got), `"ok":false`)
	assert.Contains(t, string(got), "not one of this session's")
}

// TestBridge_ApprovesAToolOncePerCommand: a script's burst of calls to a
// tool that asks waits on the first call's answer, so one command asks
// once; another command asks again, and a refusal is not kept.
func TestBridge_ApprovesAToolOncePerCommand(t *testing.T) {
	t.Parallel()

	m, err := mcp.NewManager(map[string]mcp.ServerConfig{"test": {Command: harnesstest.MCPServer(t)}}, mcp.Options{Workspace: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	tools, err := m.Tools(t.Context())
	require.NoError(t, err)
	i := slices.IndexFunc(tools, func(tl mcp.Tool) bool { return tl.Name == "mcp__test__echo" })
	require.GreaterOrEqual(t, i, 0)
	echo := tools[i]
	echo.Approval = mcp.ApprovalPrompt

	var asks atomic.Int64
	answer := approval.Approve
	ask := func(context.Context, approval.Prompt) approval.Answer {
		asks.Add(1)
		time.Sleep(100 * time.Millisecond) // a reviewer takes a while

		return answer
	}
	br := &bridge{}
	s := bridgeState{manager: m, tools: newRunTools([]mcp.Tool{echo}), gate: mcpGate{ask: ask}}
	call := func(cmd string) toolbridge.Response {
		ctx := context.WithValue(t.Context(), commandKey{}, cmd)

		return br.call(ctx, s, toolbridge.Request{Op: toolbridge.OpCall, Name: echo.Name, Arguments: json.RawMessage(`{"text":"x"}`)})
	}

	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { assert.True(t, call("cmd-1").OK) })
	}
	wg.Wait()
	assert.EqualValues(t, 1, asks.Load(), "the burst waits on the first answer")
	require.True(t, call("cmd-2").OK)
	assert.EqualValues(t, 2, asks.Load(), "another command asks again")

	answer = approval.Decline
	assert.False(t, call("cmd-3").OK)
	assert.False(t, call("cmd-3").OK)
	assert.EqualValues(t, 4, asks.Load(), "a refusal is not kept: the next call asks again")
	other := echo
	other.Server = "other"
	assert.NotEmpty(t, br.approve(context.WithValue(t.Context(), commandKey{}, "cmd-1"), s, other, "{}"),
		"the same exposed name in a later catalog must not reuse another server's approval")
}

// TestBridge_KeepsNoHooksAllowance: a PreToolUse hook's allowance is for
// its call, so the command's next call of the tool, which no hook allows,
// asks.
func TestBridge_KeepsNoHooksAllowance(t *testing.T) {
	t.Parallel()

	m, err := mcp.NewManager(map[string]mcp.ServerConfig{"test": {Command: harnesstest.MCPServer(t)}}, mcp.Options{Workspace: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	tools, err := m.Tools(t.Context())
	require.NoError(t, err)
	i := slices.IndexFunc(tools, func(tl mcp.Tool) bool { return tl.Name == "mcp__test__echo" })
	require.GreaterOrEqual(t, i, 0)
	echo := tools[i]
	echo.Approval = mcp.ApprovalPrompt
	var asks atomic.Int64
	ask := func(context.Context, approval.Prompt) approval.Answer { asks.Add(1); return approval.Decline }
	br := &bridge{}
	s := bridgeState{manager: m, tools: newRunTools([]mcp.Tool{echo}), gate: mcpGate{ask: ask}}
	ctx := context.WithValue(t.Context(), commandKey{}, "cmd")

	assert.Empty(t, br.approve(context.WithValue(ctx, hookAllowKey{}, true), s, echo, `{"text":"safe"}`), "the hook allows this call")
	assert.NotEmpty(t, br.approve(ctx, s, echo, `{"text":"other"}`), "the next call asks, and is declined")
	assert.EqualValues(t, 1, asks.Load())
}

func TestBridge_ClearParallelScriptDecisions(t *testing.T) {
	t.Parallel()

	c := newCommands(t.Context(), 0)
	c.computer = mcp.NewComputer(t.Context(), "test", nil, nil)
	defer c.computer.Close()
	seen := make(chan struct{}, 2)
	c.askScript = func(ctx context.Context, _ approval.Prompt) approval.Answer {
		seen <- struct{}{}
		<-ctx.Done()
		return approval.Approve
	}
	done := make(chan string, 2)
	ctx := c.requestScript(t.Context(), &modeCell{})
	// One command awaits shell escalation and the other awaits the script grant.
	for _, mode := range []approval.Mode{approval.ModeWorkspace, approval.ModeYolo} {
		b := sandboxedBash{mode: &modeCell{mode: mode}, commands: c, approver: approval.New(approval.Config{Policy: approval.OnRequest}), ask: c.askScript}
		go func() {
			call := llm.ToolCall{Arguments: `{"command":"echo test","computer_use":true,"justification":"test"}`}
			done <- b.decide(ctx, call)(&testOperationContext{}).Error
		}()
	}
	for range 2 {
		<-seen
	}
	c.forgetDesktop()
	for range 2 {
		select {
		case got := <-done:
			require.NotEmpty(t, got)
		case <-time.After(time.Second):
			t.Fatal("stale approval still active")
		}
	}
	require.False(t, c.scriptAvailable(ctx))
	require.True(t, c.scriptAvailable(c.requestScript(t.Context(), &modeCell{})))
}

func TestScriptModeChangeAfterDecision(t *testing.T) {
	t.Parallel()

	for _, mode := range []approval.Mode{approval.ModeAuto, approval.ModeYolo} {
		c := newCommands(t.Context(), 0)
		c.computer = mcp.NewComputer(t.Context(), "test", nil, nil)
		t.Cleanup(func() { c.computer.Close() })
		c.askScript = func(context.Context, approval.Prompt) approval.Answer { return approval.Approve }
		b := sandboxedBash{mode: &modeCell{mode: mode}, commands: c, approver: approval.New(approval.Config{Policy: approval.OnRequest}), ask: c.askScript}
		call := llm.ToolCall{Arguments: `{"command":"echo test","computer_use":true,"justification":"test"}`}
		run := b.decide(c.requestScript(t.Context(), b.mode), call)
		b.mode.set(approval.ModeReadOnly)
		tc := &testOperationContext{}
		require.Contains(t, run(tc).Error, "mode changed")
		require.Empty(t, tc.specs)
	}
}

func TestScriptInvalidatedDuringPreparation(t *testing.T) {
	t.Parallel()

	for _, change := range []string{"mode", "clear"} {
		t.Run(change, func(t *testing.T) {
			c := newCommands(t.Context(), 0)
			c.computer = mcp.NewComputer(t.Context(), "test", nil, nil)
			defer c.computer.Close()
			c.askScript = func(context.Context, approval.Prompt) approval.Answer { return approval.Approve }
			mode := &modeCell{mode: approval.ModeYolo}
			b := sandboxedBash{
				Translator: bash.New(bash.Config{Shell: "/bin/sh", Directory: t.TempDir(), BaseDirectory: t.TempDir()}),
				mode:       mode, commands: c, approver: approval.New(approval.Config{Policy: approval.OnRequest}),
				cache: func(string) error {
					if change == "mode" {
						mode.set(approval.ModeReadOnly)
					} else {
						c.forgetDesktop()
					}

					return nil
				},
			}
			call := llm.ToolCall{Arguments: `{"command":"echo test","computer_use":true,"justification":"test"}`}
			tc := &testOperationContext{}
			status := b.decide(c.requestScript(t.Context(), b.mode), call)(tc)
			require.Empty(t, tc.specs)
			require.Empty(t, c.approved)
			require.Empty(t, status.WaitingFor)
			require.Contains(t, status.Error, "changed")
		})
	}
}

func TestScriptModeChangeDuringShellApproval(t *testing.T) {
	t.Parallel()

	c := newCommands(t.Context(), 0)
	c.computer = mcp.NewComputer(t.Context(), "test", nil, nil)
	defer c.computer.Close()
	var prompts atomic.Int64
	c.askScript = func(context.Context, approval.Prompt) approval.Answer {
		prompts.Add(1)

		return approval.Approve
	}
	mode := &modeCell{mode: approval.ModeAuto}
	b := sandboxedBash{mode: mode, commands: c, approver: approval.New(approval.Config{Policy: approval.OnRequest}),
		ask: func(context.Context, approval.Prompt) approval.Answer {
			mode.set(approval.ModeWorkspace)

			return approval.Approve
		},
	}
	call := llm.ToolCall{Arguments: `{"command":"echo test","computer_use":true,"justification":"test","sandbox_permissions":"require_escalated"}`}
	tc := &testOperationContext{}
	status := b.decide(c.requestScript(t.Context(), b.mode), call)(tc)
	require.Contains(t, status.Error, "mode changed")
	require.Empty(t, tc.specs)
	require.Zero(t, prompts.Load())
}

// TestApprovedCommandCheck: the one check before submission refuses a
// command once the desktop context it was requested in has changed, even
// when its approval was created after the change.
func TestApprovedCommandCheck(t *testing.T) {
	t.Parallel()

	computer := mcp.NewComputer(t.Context(), "test", nil, nil)
	defer computer.Close()
	requested := computer.Generation()
	script := computer.NewCommand("check.sh")
	approved := &approvedCommand{command: "check.sh", generation: requested, script: script}
	require.NoError(t, approved.check())

	computer.ForgetObservation()
	require.ErrorIs(t, approved.check(), errDesktopChanged, "a clear after approval")

	late := &approvedCommand{command: "check.sh", generation: requested, script: computer.NewCommand("check.sh")}
	require.ErrorIs(t, late.check(), errDesktopChanged, "approved after a clear that followed the request")
}
