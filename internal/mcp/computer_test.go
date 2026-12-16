package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
)

// No launcher, desktop service, or macOS permissions are needed. Both
// sides speak MCP, including the server's request during tools/call.
func TestComputerProtocol(t *testing.T) {
	testComputerProtocol(t, "")
}

func TestComputerEmptyObservations(t *testing.T) {
	for _, kind := range []string{"manual", "empty image", "structured", "combined image only", "combined tree only", "combined missing marker"} {
		t.Run(kind, func(t *testing.T) { testComputerProtocol(t, kind) })
	}
}

func testComputerProtocol(t *testing.T, empty string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	calls := make(chan string, 8)
	var failCapture, rpcFailure atomic.Bool
	server.AddTool(&sdk.Tool{Name: "js", InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		calls <- string(r.Params.Arguments)
		tool := "get_app_state"
		if strings.Contains(string(r.Params.Arguments), "click(7)") {
			tool = "click"
		} else if strings.Contains(string(r.Params.Arguments), "pressKey") {
			tool = "press_key"
		}
		params := &sdk.ElicitParams{
			Meta: sdk.Meta{"connector_id": "computer-use", "codex_approval_kind": "mcp_tool_call", "tool_name": tool,
				"tool_params": map[string]any{"app": "com.apple.Calculator"}, "persist": []string{"session", "always"}},
			Mode: "form", Message: "Allow Calculator?", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		}
		p, err := r.Session.Elicit(ctx, params)
		if err != nil {
			return nil, err
		}
		if p.Action != "accept" {
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "declined"}}}, nil
		}
		assert.NotContains(t, p.Meta, "persist", "the plugin must keep consulting uah on every action")
		p, err = r.Session.Elicit(ctx, params)
		if err != nil {
			return nil, err
		}
		assert.Equal(t, "accept", p.Action)
		params.Meta["subtitle"] = "A new warning about this app"
		p, err = r.Session.Elicit(ctx, params)
		if err != nil {
			return nil, err
		}
		assert.Equal(t, "decline", p.Action, "a different warning cannot reuse the previous confirmation")
		delete(params.Meta, "subtitle")
		params.Meta["tool_name"] = "start_audio_recording"
		p, err = r.Session.Elicit(ctx, params)
		if err != nil {
			return nil, err
		}
		assert.Equal(t, "decline", p.Action)
		if rpcFailure.Load() {
			return nil, errors.New("preliminary AX tree\ncapture failed")
		}
		if failCapture.Load() {
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "stale AX tree"}, &sdk.ImageContent{MIMEType: "image/png", Data: []byte("old image")}, &sdk.TextContent{Text: "capture failed"}}}, nil
		}
		reply := &sdk.CallToolResult{Content: []sdk.Content{
			&sdk.TextContent{Text: "## Computer Use\n\nControl native apps and browsers on the user’s computer.\n- Use `cua_repl` (JavaScript) for all UI actions.\n# Computer Use Confirmations Policy\nConfirm before sending."},
			&sdk.TextContent{Text: "12"}, &sdk.ImageContent{MIMEType: "image/png", Data: []byte("png")},
		}}
		if empty != "" {
			reply.Content = reply.Content[:1]
			switch empty {
			case "empty image":
				reply.Content = append(reply.Content, &sdk.ImageContent{MIMEType: "image/png", Data: []byte{}})
			case "structured":
				reply.StructuredContent = map[string]any{}
			case "combined image only", "combined tree only", "combined missing marker":
				var args struct{ Code string }
				if err := json.Unmarshal(r.Params.Arguments, &args); err != nil {
					return nil, err
				}
				_, rest, found := strings.Cut(args.Code, `nodeRepl.write("`)
				assert.True(t, found)
				marker, _, _ := strings.Cut(rest, `"`)
				text := "stale tree" + marker + "current tree"
				if empty == "combined image only" {
					text = marker + " \n"
				} else if empty == "combined missing marker" {
					text = "stale tree"
				}
				reply.Content = append(reply.Content, &sdk.TextContent{Text: text})
				if empty != "combined tree only" {
					reply.Content = append(reply.Content, &sdk.ImageContent{MIMEType: "image/png", Data: []byte("png")})
				}
			}
		}
		return reply, nil
	})
	server.AddTool(&sdk.Tool{Name: "turn_ended", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		calls <- string(r.Params.Arguments)
		return &sdk.CallToolResult{Content: []sdk.Content{}}, nil
	})
	client, peer := sdk.NewInMemoryTransports()
	ss, err := server.Connect(ctx, peer, nil)
	require.NoError(t, err)
	defer ss.Close()
	var approvals, scripts atomic.Int32
	c := NewComputer(ctx, "session", func(_ context.Context, p approval.Prompt) approval.Answer {
		if p.ComputerAccess.ID == "" {
			assert.Contains(t, p.Command, "calculator.sh")
			scripts.Add(1)
			return approval.Approve
		}
		assert.Contains(t, p.Command, "Calculator")
		if strings.Contains(p.Command, "uah tool:") {
			assert.Contains(t, p.Command, `Command: "calculator.sh"`)
			assert.Contains(t, p.Justification, "Results go to the command.")
		} else {
			assert.Contains(t, p.Justification, "Results go to the model.")
		}
		assert.Equal(t, approval.ComputerAccess{ID: "com.apple.Calculator", Session: true, Always: true}, p.ComputerAccess)
		approvals.Add(1)
		if strings.Contains(p.Command, "Click") {
			return approval.Decline
		}
		return approval.Approve
	}, nil)
	var released []string
	c.launch = func() (*computerLaunch, error) {
		return &computerLaunch{transport: client, release: func(ctx context.Context, threadID, turnID string) error {
			released = append(released, threadID, turnID)
			return ctx.Err()
		}}, nil
	}
	defer c.Close()
	if empty != "" {
		arg := json.RawMessage(`{"action":"inspect","app":"Calculator"}`)
		if empty == "empty image" {
			arg = json.RawMessage(`{"action":"screenshot","app":"Calculator"}`)
		} else if strings.HasPrefix(empty, "combined") {
			arg = json.RawMessage(`{"action":"inspect_screenshot","app":"Calculator"}`)
		}
		r, err := c.Call(ctx, arg)
		require.NoError(t, err)
		require.True(t, r.IsError)
		require.Contains(t, r.Text, "Confirm before sending.")
		require.NotContains(t, r.Text, "cua_repl")
		require.Empty(t, r.Images)
		require.NotContains(t, r.Text, "tree")
		if strings.HasPrefix(empty, "combined") {
			require.Contains(t, r.Text, "incomplete")
		} else {
			require.Contains(t, r.Text, "no app state")
		}
		_, err = c.Call(ctx, json.RawMessage(`{"action":"key","app":"Calculator","text":"Return"}`))
		require.ErrorContains(t, err, "inspect")
		return
	}
	r, err := c.Call(ctx, json.RawMessage(`{"action":"screenshot","app":"Calculator"}`))
	require.NoError(t, err)
	require.Equal(t, "# Computer Use Confirmations Policy\nConfirm before sending.\n", r.Text, "no stale element IDs from getApp")
	require.Equal(t, []string{"data:image/png;base64,cG5n"}, r.Images)
	assert.Contains(t, <-calls, "getScreenshot")
	click := json.RawMessage(`{"action":"click","app":"Calculator","element":7}`)
	_, err = c.Call(ctx, click)
	require.ErrorContains(t, err, "not approved")
	assert.Empty(t, calls, "a declined action must not reach the runtime, even if it skips elicitation")
	r, err = c.Call(ctx, json.RawMessage(`{"action":"key","app":"Calculator","text":"Return"}`))
	require.NoError(t, err)
	assert.False(t, r.IsError)
	assert.Contains(t, r.Text, "## Computer Use", "later responses are app data")
	assert.Contains(t, <-calls, "pressKey")
	r, err = c.Call(ctx, json.RawMessage(`{"action":"inspect","app":"Calculator"}`))
	require.NoError(t, err)
	require.False(t, r.IsError)
	<-calls
	c.ForgetObservation()
	_, err = c.Call(ctx, click)
	require.ErrorContains(t, err, "inspect")
	assert.Empty(t, calls)
	r, err = c.Call(ctx, json.RawMessage(`{"action":"inspect","app":"Calculator","diff":true}`))
	require.NoError(t, err)
	require.False(t, r.IsError)
	assert.Contains(t, <-calls, "disableDiffing:true")
	var scriptedDispatch atomic.Int32
	sent := func() { scriptedDispatch.Add(1) }
	script := c.NewCommand("calculator.sh")
	key := json.RawMessage(`{"action":"key","app":"Calculator","text":"Return"}`)
	_, err = script.Call(ctx, key, sent)
	require.ErrorContains(t, err, "inspect")
	_, err = script.Call(ctx, json.RawMessage(`{"action":"screenshot","app":"Calculator"}`), sent)
	require.ErrorContains(t, err, "images")
	require.Empty(t, calls)
	r, err = script.Call(ctx, json.RawMessage(`{"action":"inspect","app":"Calculator","diff":true}`), sent)
	require.NoError(t, err)
	require.Contains(t, r.Text, "12")
	assert.Contains(t, <-calls, "disableDiffing:true")
	_, err = script.Call(ctx, key, sent)
	require.NoError(t, err)
	assert.Contains(t, <-calls, "pressKey")
	assert.EqualValues(t, 1, scripts.Load())
	_, err = c.NewCommand("calculator.sh").Call(ctx, key, sent)
	require.ErrorContains(t, err, "inspect")
	_, err = c.Call(ctx, key)
	require.ErrorContains(t, err, "inspect")
	c.ForgetObservation()
	_, err = script.Call(ctx, json.RawMessage(`{"action":"inspect","app":"Calculator"}`), sent)
	require.ErrorContains(t, err, "context changed")
	require.EqualValues(t, 2, scriptedDispatch.Load())
	require.Empty(t, calls)
	failCapture.Store(true)
	r, err = c.Call(ctx, json.RawMessage(`{"action":"screenshot","app":"Calculator"}`))
	require.NoError(t, err)
	assert.True(t, r.IsError)
	assert.Contains(t, r.Text, "desktop observation failed")
	assert.Empty(t, r.Images)
	assert.Contains(t, <-calls, "getScreenshot")
	_, err = c.Call(ctx, click)
	require.ErrorContains(t, err, "inspect")
	assert.Empty(t, calls, "a failed observation must invalidate input")
	rpcFailure.Store(true)
	_, err = c.Call(ctx, json.RawMessage(`{"action":"screenshot","app":"Calculator"}`))
	require.ErrorContains(t, err, "new run")
	assert.NotContains(t, err.Error(), "preliminary")
	assert.True(t, c.closed)
	assert.Contains(t, <-calls, "getScreenshot")
	require.NoError(t, c.Close())
	require.NoError(t, c.Close())
	assert.Equal(t, []string{"session", c.turnID}, released)
	require.Len(t, calls, 1)
	assert.JSONEq(t, `{"hook_event_name":"Stop","session_id":"session","turn_id":"`+c.turnID+`"}`, <-calls)
	assert.EqualValues(t, 9, approvals.Load())
}

// Observe the write from outside computerConnection: its deferred stop
// must have run before the test cancels the action. The blocked-write
// case is covered separately by TestComputerShutdownDuringBlockedWrite.
type cleanupTransport struct {
	sdk.Transport
	written chan struct{}
}

func (t cleanupTransport) Connect(ctx context.Context) (sdk.Connection, error) {
	conn, err := t.Transport.Connect(ctx)
	if err != nil {
		return nil, err
	}

	return cleanupConnection{conn, t.written}, nil
}

type cleanupConnection struct {
	sdk.Connection
	written chan struct{}
}

func (c cleanupConnection) Write(ctx context.Context, msg jsonrpc.Message) error {
	if err := c.Connection.Write(ctx, msg); err != nil {
		return err
	}
	if req, ok := msg.(*jsonrpc.Request); ok && req.Method == "tools/call" {
		select {
		case c.written <- struct{}{}:
		default:
		}
	}

	return nil
}

// An interrupted action can still be in flight when the run's closers
// run. A failed REPL hook must not strand the native cursor.
func TestComputerInterruptedCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run, interrupt := context.WithCancel(ctx)
	defer interrupt()
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	started := make(chan sdk.Meta, 1)
	server.AddTool(&sdk.Tool{Name: "js", InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		started <- r.Params.Meta
		<-ctx.Done()
		return nil, ctx.Err()
	})
	hook := make(chan string, 1)
	server.AddTool(&sdk.Tool{Name: "turn_ended", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		hook <- string(r.Params.Arguments)
		return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{}}, nil
	})
	client, peer := sdk.NewInMemoryTransports()
	ss, err := server.Connect(ctx, peer, nil)
	require.NoError(t, err)
	defer ss.Close()
	c := NewComputer(run, "thread", func(context.Context, approval.Prompt) approval.Answer { return approval.Approve }, nil)
	var released []string
	c.runtime = &computerLaunch{transport: client, release: func(cleanup context.Context, thread, turn string) error {
		assert.NoError(t, cleanup.Err())
		_, ok := cleanup.Deadline()
		assert.True(t, ok)
		released = append(released, thread, turn)

		return nil
	}}
	written := make(chan struct{}, 1)
	c.client, err = sdk.NewClient(implementation, nil).Connect(ctx, cleanupTransport{c.runtime, written}, nil)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := c.Call(ctx, json.RawMessage(`{"action":"inspect","app":"Fixture"}`))
		done <- err
	}()
	select {
	case meta := <-started:
		assert.Equal(t, map[string]any{"session_id": "thread", "thread_id": "thread", "turn_id": c.turnID}, meta["x-codex-turn-metadata"])
	case <-ctx.Done():
		t.Fatal("action did not start")
	}
	select {
	case <-written:
	case <-ctx.Done():
		t.Fatal("action write did not finish")
	}
	interrupt()
	require.ErrorContains(t, c.Close(), "rejected turn cleanup")
	require.Error(t, <-done)
	require.NoError(t, ctx.Err())
	require.Len(t, hook, 1)
	assert.JSONEq(t, `{"hook_event_name":"Interrupt","session_id":"thread","turn_id":"`+c.turnID+`"}`, <-hook)
	require.NoError(t, c.Close())
	assert.Equal(t, []string{"thread", c.turnID}, released)
}

func TestComputerScopedResponses(t *testing.T) {
	for _, tc := range []struct {
		answer approval.Answer
		scopes []any
		want   string
	}{
		{approval.ApproveAppSession, []any{"session"}, "accept"},
		{approval.ApproveAppAlways, []any{"session", "always"}, "accept"},
		{approval.ApproveAppAlways, []any{"session"}, "decline"},
	} {
		c := NewComputer(t.Context(), "session", func(_ context.Context, p approval.Prompt) approval.Answer {
			assert.Contains(t, p.Command, "Vivaldi")
			return tc.answer
		}, nil)
		c.active.Store(&computerCall{ctx: t.Context(), action: actionInspect})
		p := &sdk.ElicitParams{
			Mode: "form", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			Meta: sdk.Meta{"connector_id": "computer-use", "codex_approval_kind": "mcp_tool_call", "tool_name": "get_app_state",
				"tool_params": map[string]any{"app": "com.vivaldi.Vivaldi"}, "persist": tc.scopes,
				"tool_params_display": []any{map[string]any{"name": "app", "value": "Vivaldi"}}},
		}
		res, err := c.elicit(t.Context(), &sdk.ElicitRequest{Params: p})
		require.NoError(t, err)
		assert.Equal(t, tc.want, res.Action)
		assert.NotContains(t, res.Meta, "persist")
		// The lifetime is already canceled but the asynchronous callback
		// that cancels the initiating RPC hasn't run yet.
		c.stop()
		res, err = c.elicit(t.Context(), &sdk.ElicitRequest{Params: p})
		require.NoError(t, err)
		assert.Equal(t, "decline", res.Action, "a stopped run cannot repeat an acceptance")
		call := c.active.Load()
		call.inputTarget, call.approved = call.approved, observedApp{}
		res, err = c.elicit(t.Context(), &sdk.ElicitRequest{Params: p})
		require.NoError(t, err)
		assert.Equal(t, "decline", res.Action, "a stopped run cannot use an input preapproval")
	}
}

// On first use, the packaged runtime sends a separate block of setup
// instructions after its error. The last line of that block used to be
// shown as the failure and the same dead service prompted again.
func TestComputerAppServerExit(t *testing.T) {
	for _, tc := range []struct {
		args string
		asks int
	}{{`{"action":"list_apps"}`, 1}, {`{"action":"inspect","app":"Notes"}`, 0}} {
		t.Run(tc.args, func(t *testing.T) {
			server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
			server.AddTool(&sdk.Tool{Name: "js", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{
					&sdk.TextContent{Text: "Computer Use server error -10005: codex app-server exited before returning a response"},
					&sdk.TextContent{Text: "## Computer Use\n\nControl native apps and browsers on the user’s computer.\n- Avoid redundant confirmations"},
				}}, nil
			})
			client, peer := sdk.NewInMemoryTransports()
			ss, err := server.Connect(t.Context(), peer, nil)
			require.NoError(t, err)
			defer ss.Close()
			asked := 0
			c := NewComputer(t.Context(), "session", func(context.Context, approval.Prompt) approval.Answer {
				asked++
				return approval.Approve
			}, nil)
			c.launch = func() (*computerLaunch, error) {
				return &computerLaunch{transport: client, release: func(context.Context, string, string) error { return nil }}, nil
			}
			defer c.Close()
			r, err := c.Call(t.Context(), json.RawMessage(tc.args))
			require.NoError(t, err)
			require.True(t, r.IsError)
			assert.Contains(t, r.Text, "codex app-server exited")
			assert.Contains(t, r.Text, "ChatGPT")
			assert.NotContains(t, r.Text, "redundant confirmations")
			_, err = c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Vivaldi"}`))
			require.Error(t, err)
			assert.Equal(t, tc.asks, asked)
		})
	}
}

func TestComputerBundledCLI(t *testing.T) {
	d := t.TempDir()
	home := filepath.Join(d, "user")
	t.Setenv("HOME", home)
	root := filepath.Join(d, "ChatGPT.app", "Contents", "Resources", "cua_node")
	bin := filepath.Join(filepath.Dir(root), "codex-cli", "bin")
	require.NoError(t, os.MkdirAll(bin, 0o700))
	cli := filepath.Join(bin, "codex")
	require.NoError(t, os.WriteFile(cli, []byte("#!/bin/sh\nexit 0\n"), 0o700))
	notifier := root + "/lib/node_modules/@oai/sky/Codex Computer Use.app" + computerNotifier
	require.NoError(t, os.MkdirAll(filepath.Dir(notifier), 0o700))
	require.NoError(t, os.WriteFile(notifier, []byte(`#!/bin/sh
test "$1" = turn-ended && test "$#" = 2 || exit 1
printf '%s' "$HOME" > notifier-home
printf '%s' "$2" > notification.json
`), 0o700))
	codex := filepath.Join(d, "custom-codex")
	service := filepath.Join(codex, "computer-use", "Codex Computer Use.app")
	installed := service + computerNotifier
	require.NoError(t, os.MkdirAll(filepath.Dir(installed), 0o700))
	checkNotifier := func(want string) {
		t.Helper()
		path, err := computerNotifierPath(root, service, func(string) bool { return false })
		require.NoError(t, err)
		assert.Equal(t, want, path)
	}
	checkNotifier(notifier)
	require.NoError(t, os.WriteFile(installed, []byte("different client"), 0o700))
	checkNotifier(notifier)
	binary, err := os.ReadFile(notifier)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(installed, binary, 0o700))
	checkNotifier(installed)
	path, err := computerNotifierPath(root, service, func(p string) bool { return p == installed })
	require.NoError(t, err)
	assert.Equal(t, notifier, path)
	t.Setenv("CODEX_HOME", codex)
	t.Setenv("CODEX_SQLITE_HOME", filepath.Join(d, "database"))
	t.Setenv("NODE_OPTIONS", "do-not-inherit")
	t.Setenv("SKY_CUA_SERVICE_NATIVE_PIPE_PATH", "/other/pipe")
	launch, err := bundledComputer(root, func(string) bool { return false })
	require.NoError(t, err)
	env := launch.transport.(*computerProcess).cmd.Environ()
	pipe := filepath.Join(home, "Library/Group Containers/2DC432GLL2.com.openai.sky.CUAService/IPC/computeruse.sock")
	assert.Contains(t, env, "HOME=/var/empty")
	assert.NotContains(t, env, "HOME="+home)
	assert.Contains(t, env, "SKY_CUA_SERVICE_NATIVE_PIPE_PATH="+pipe)
	assert.Contains(t, env, "CODEX_HOME="+codex)
	assert.Contains(t, env, "CODEX_CLI_PATH="+cli)
	assert.Contains(t, env, "CODEX_SQLITE_HOME="+filepath.Join(d, "database"))
	assert.Contains(t, env, "PATH="+bin+":/usr/bin:/bin:/usr/sbin:/sbin")
	assert.NotContains(t, env, "NODE_OPTIONS=do-not-inherit")
	require.NoError(t, launch.release(t.Context(), "fixture-thread", "fixture-turn"))
	notifierHome, err := os.ReadFile(filepath.Join(root, "notifier-home"))
	require.NoError(t, err)
	assert.Equal(t, home, string(notifierHome))
	data, err := os.ReadFile(filepath.Join(root, "notification.json"))
	require.NoError(t, err)
	var msg map[string]any
	require.NoError(t, json.Unmarshal(data, &msg))
	assert.Equal(t, "agent-turn-complete", msg["type"])
	assert.Equal(t, "fixture-thread", msg["thread-id"])
	assert.Equal(t, "fixture-turn", msg["turn-id"])
	assert.Empty(t, msg["input-messages"])
	assert.Empty(t, msg["last-assistant-message"])
	_, err = bundledComputer(root, func(p string) bool { return p == cli })
	require.ErrorContains(t, err, "session can modify")
	_, err = bundledComputer(root, func(p string) bool { return p == notifier })
	require.ErrorContains(t, err, "session can modify")
	_, err = bundledComputer(root, func(p string) bool { return p == pipe })
	require.ErrorContains(t, err, "session can modify")
}

func TestComputerRuntimeFallback(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "ChatGPT", "cua_node"), filepath.Join(dir, "Codex", "cua_node")
	put := func(path string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, nil, 0o700))
	}
	for _, root := range []string{first, second} {
		put(root + "/bin/node")
		put(root + "/bin/node_repl")
		put(root + computerScript)
	}
	_, err := selectComputerRuntime(first, second)
	require.Error(t, err)
	put(filepath.Join(filepath.Dir(second), "codex"))
	put(second + bundledNotifier)
	check := func(want string) {
		t.Helper()
		got, err := selectComputerRuntime(first, second)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	check(second)
	put(filepath.Join(filepath.Dir(first), "codex"))
	check(second)
	put(first + bundledNotifier)
	check(first)
}

func TestComputerRecipientNamedAfterApp(t *testing.T) {
	target := observedApp{display: "Notes"}
	p := target.prompt(approval.Prompt{Command: "uah tool: Read \"com.apple.Notes\"\nCommand: \"Notes\""})
	require.Contains(t, p.Command, `"Notes": uah tool: Read "com.apple.Notes"`)
}

func TestComputerListRecipient(t *testing.T) {
	var prompts []approval.Prompt
	c := NewComputer(t.Context(), "test", func(_ context.Context, p approval.Prompt) approval.Answer {
		prompts = append(prompts, p)
		return approval.Approve
	}, nil)
	defer c.Close()
	for _, caller := range []*ComputerCommand{nil, c.NewCommand("'./report  daily.sh'"), c.NewCommand("'./report daily.sh'")} {
		_, _, err := c.prepareCall(t.Context(), json.RawMessage(`{"action":"list_apps"}`), caller, &computerInput{})
		require.NoError(t, err)
	}
	require.Len(t, prompts, 5)
	require.Contains(t, prompts[0].Justification, "Results go to the model.")
	require.Contains(t, prompts[2].Command, `Command: "'./report  daily.sh'"`)
	require.Contains(t, prompts[4].Command, `Command: "'./report daily.sh'"`)
}

func TestComputerCommandCanceledConsent(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var asked int
	c := NewComputer(t.Context(), "session", func(context.Context, approval.Prompt) approval.Answer {
		asked++
		if asked == 1 {
			cancel()
		}
		return approval.Decline
	}, nil)
	defer c.Close()
	script := c.NewCommand("check.sh")
	args := json.RawMessage(`{"action":"list_apps"}`)
	_, err := script.Call(ctx, args, nil)
	require.ErrorIs(t, err, context.Canceled)
	for range 2 {
		_, err = script.Call(t.Context(), args, nil)
		require.ErrorContains(t, err, "not approved")
	}
	require.Equal(t, 2, asked, "only the explicit decline should stick")
}

func TestComputerCommandDenial(t *testing.T) {
	var asked int
	c := NewComputer(t.Context(), "session", func(context.Context, approval.Prompt) approval.Answer { asked++; return approval.Decline }, nil)
	defer c.Close()
	script := c.NewCommand("check.sh")
	for range 2 {
		_, err := script.Call(t.Context(), json.RawMessage(`{"action":"list_apps"}`), nil)
		require.ErrorContains(t, err, "not approved")
	}
	require.Equal(t, 1, asked)
}

func TestComputerRefusalBeforeLaunch(t *testing.T) {
	var asked int
	c := NewComputer(t.Context(), "session", func(context.Context, approval.Prompt) approval.Answer { asked++; return approval.Decline }, nil)
	c.launch = func() (*computerLaunch, error) { panic("must not start") }
	for _, args := range []string{
		`{"action":"list_apps"}`, `{"action":"js","code":"exit()"}`,
		`{"action":"inspect","app":"./Fixture.app"}`, `{"action":"inspect","app":"file:///tmp/Fixture.app"}`,
		`{"action":"click","app":"Notes","x":2}`, `{"action":"click","app":"Notes","x":1,"y":1,"element":2}`,
	} {
		_, err := c.Call(t.Context(), json.RawMessage(args))
		require.Error(t, err)
	}
	res, err := c.elicit(t.Context(), &sdk.ElicitRequest{Params: &sdk.ElicitParams{Message: "No active request"}})
	require.NoError(t, err)
	assert.Equal(t, "decline", res.Action)
	assert.Equal(t, 1, asked, "only the valid list_apps request should prompt")
}

func TestComputerCanceledApproval(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	c := NewComputer(t.Context(), "session", func(ctx context.Context, _ approval.Prompt) approval.Answer {
		close(started)
		<-ctx.Done()
		return approval.Approve
	}, nil)
	c.launch = func() (*computerLaunch, error) { panic("must not start") }
	done := make(chan error, 1)
	args := json.RawMessage(`{"action":"list_apps"}`)
	go func() { _, err := c.Call(ctx, args); done <- err }()
	<-started
	_, err := c.Call(ctx, args)
	require.ErrorContains(t, err, "busy")
	cancel()
	require.ErrorContains(t, <-done, "not approved")
	require.NoError(t, c.Close())
}

func TestComputerResetWithdrawsConsent(t *testing.T) {
	prompt := make(chan context.Context, 1)
	c := NewComputer(t.Context(), "session", func(ctx context.Context, _ approval.Prompt) approval.Answer {
		prompt <- ctx
		<-ctx.Done()
		return approval.ApproveAppAlways
	}, nil)
	defer c.Close()
	c.observed = observedApp{name: "Notes", access: approval.ComputerAccess{ID: "com.apple.Notes", Always: true}}
	c.launch = func() (*computerLaunch, error) { panic("expired consent must not dispatch") }
	args := json.RawMessage(`{"action":"key","app":"Notes","text":"Return"}`)
	done := make(chan error, 1)
	go func() {
		_, err := c.Call(t.Context(), args)
		done <- err
	}()
	ctx := <-prompt
	c.ForgetObservation()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	select {
	case err := <-done:
		require.ErrorContains(t, err, "inspect")
	case <-time.After(time.Second):
		t.Fatal("expired prompt still blocking the desktop")
	}
	_, err := c.Call(t.Context(), args)
	require.ErrorContains(t, err, "inspect")
}

func TestComputerQuoting(t *testing.T) {
	var input computerInput
	prompt, code, err := input.prepare(json.RawMessage(`{"action":"type","app":"A\"B","text":"\"); bad();//\n${x}"}`), observedApp{})
	require.NoError(t, err)
	require.Len(t, code, 1)
	assert.Contains(t, code[0], `globalThis.uahName !== "A\"B"`)
	assert.NotContains(t, code[0], "cua.getApp")
	assert.True(t, strings.HasSuffix(code[0], `typeText("\"); bad();//\n${x}")`), code)
	assert.NotContains(t, prompt, "\n")
	_, code, err = input.prepare(json.RawMessage(`{"action":"key","app":"Vivaldi","text":"CMD+T"}`), observedApp{})
	require.NoError(t, err)
	assert.Contains(t, code[0], `pressKey("super+t")`)
}

func TestComputerUnapprovedError(t *testing.T) {
	for _, mode := range []string{"plugin error", "rpc error", "silent read", "silent click"} {
		var sent atomic.Int32
		server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
		server.AddTool(&sdk.Tool{Name: "js", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			sent.Add(1)
			if mode == "rpc error" {
				return nil, errors.New("private RPC detail")
			}
			return &sdk.CallToolResult{IsError: mode == "plugin error", Content: []sdk.Content{&sdk.TextContent{Text: "private tree"}, &sdk.ImageContent{Data: []byte("private picture"), MIMEType: "image/png"}}, StructuredContent: map[string]any{"private": "tree"}}, nil
		})
		client, peer := sdk.NewInMemoryTransports()
		ss, err := server.Connect(t.Context(), peer, nil)
		require.NoError(t, err)
		c := NewComputer(t.Context(), "s", func(context.Context, approval.Prompt) approval.Answer { return approval.Approve }, nil)
		c.launch = func() (*computerLaunch, error) {
			return &computerLaunch{transport: client, release: func(context.Context, string, string) error { return nil }}, nil
		}
		args := json.RawMessage(`{"action":"inspect_screenshot","app":"Notes"}`)
		if mode == "silent click" {
			c.observed = observedApp{name: "Notes", access: approval.ComputerAccess{ID: "com.apple.Notes"}}
			args = json.RawMessage(`{"action":"click","app":"Notes","element":1}`)
		}
		out, err := c.Call(t.Context(), args)
		assert.Empty(t, out.Images)
		assert.NotContains(t, out.Text, "private")
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "private")
		switch mode {
		case "rpc error":
			assert.ErrorContains(t, err, "new run")
			assert.NotContains(t, err.Error(), "not approved")
			assert.True(t, c.closed)
		case "plugin error":
			assert.ErrorContains(t, err, "without a verified approval form")
			assert.NotContains(t, err.Error(), "not approved")
			assert.False(t, c.closed)
		default:
			assert.ErrorContains(t, err, "approval form")
			if mode == "silent click" {
				assert.True(t, strings.HasPrefix(err.Error(), "input may have run, do not repeat it"), "compact views truncate the end of %q", err)
			} else {
				assert.ErrorContains(t, err, "discarded the result")
				assert.NotContains(t, err.Error(), "may have run")
			}
			_, err = c.Call(t.Context(), args)
			assert.ErrorContains(t, err, "new run")
			assert.EqualValues(t, 1, sent.Load())
		}
		assert.Empty(t, c.observed)
		_ = c.Close()
		_ = ss.Close()
	}
}

func TestComputerObservationWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := NewComputer(ctx, "s", func(ctx context.Context, _ approval.Prompt) approval.Answer {
			time.Sleep(3 * time.Minute)
			assert.NoError(t, ctx.Err())
			return approval.Approve
		}, nil)
		defer c.stop()
		budget := newComputerBudget(cancel)
		defer budget.timer.Stop()
		call := &computerCall{ctx: ctx, action: actionInspect, budget: budget}
		c.active.Store(call)
		time.Sleep(time.Minute)
		p := &sdk.ElicitParams{Mode: "form", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}}, Meta: sdk.Meta{"connector_id": "computer-use", "codex_approval_kind": "mcp_tool_call", "tool_name": "get_app_state", "tool_params": map[string]any{"app": "com.apple.Notes"}}}
		res, err := c.elicit(ctx, &sdk.ElicitRequest{Params: p})
		require.NoError(t, err)
		require.Equal(t, "accept", res.Action)
		time.Sleep(59 * time.Second)
		require.NoError(t, ctx.Err())
		time.Sleep(2 * time.Second)
		require.ErrorIs(t, ctx.Err(), context.Canceled)
	})
}

// A server can end the action without waiting for its own permission form.
// A later answer must not grant access for an already finished action.
func TestComputerWithdrawsPendingForm(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	asking := make(chan struct{})
	withdrawn := make(chan struct{})
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: "js", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		go func() {
			_, _ = r.Session.Elicit(ctx, &sdk.ElicitParams{Mode: "form", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}}, Meta: sdk.Meta{"connector_id": "computer-use", "codex_approval_kind": "mcp_tool_call", "tool_name": "get_app_state", "tool_params": map[string]any{"app": "com.apple.Notes"}}})
		}()
		select {
		case <-asking:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "capture failed"}}}, nil
	})
	client, peer := sdk.NewInMemoryTransports()
	ss, err := server.Connect(ctx, peer, nil)
	require.NoError(t, err)
	defer ss.Close()
	c := NewComputer(ctx, "s", func(prompt context.Context, _ approval.Prompt) approval.Answer {
		close(asking)
		<-prompt.Done()
		close(withdrawn)
		return approval.Decline
	}, nil)
	c.launch = func() (*computerLaunch, error) {
		return &computerLaunch{transport: client, release: func(context.Context, string, string) error { return nil }}, nil
	}
	defer c.Close()
	_, err = c.Call(ctx, json.RawMessage(`{"action":"inspect","app":"Notes"}`))
	require.NoError(t, ctx.Err(), "the completed RPC must withdraw its own prompt")
	require.ErrorContains(t, err, "approval was withdrawn")
	select {
	case <-withdrawn:
	default:
		t.Fatal("form still open")
	}
}

func TestComputerInspectErrorBoundary(t *testing.T) {
	var input computerInput
	_, _, err := input.prepare(json.RawMessage(`{"action":"inspect","app":"Notes"}`), observedApp{})
	require.NoError(t, err)
	res := input.result(&sdk.CallToolResult{IsError: true, Content: []sdk.Content{
		&sdk.TextContent{Text: "private AX tree\ninspection failed"},
	}})
	require.Equal(t, Result{IsError: true, Text: captureFailure}, res)
}

func TestComputerCaptureErrorBoundary(t *testing.T) {
	for _, action := range []string{actionScreenshot, actionCombined} {
		var input computerInput
		_, steps, err := input.prepare(json.RawMessage(`{"action":"`+action+`","app":"Notes"}`), observedApp{})
		require.NoError(t, err)
		require.NotEmpty(t, input.boundary)
		require.Contains(t, steps[0], input.boundary)
		suffix, want := "capture failed", "capture failed"
		if action == actionCombined {
			suffix, want = "partial AX tree\ncapture failed", captureFailure
		}
		res := input.result(&sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "stale AX tree" + input.boundary + suffix}}, StructuredContent: map[string]any{"tree": "stale"}})
		require.Equal(t, Result{IsError: true, Text: want}, res)
		separate := input.result(&sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "stale AX tree"}, &sdk.TextContent{Text: input.boundary}, &sdk.TextContent{Text: suffix}}})
		require.Equal(t, res, separate)
		for _, raw := range []string{"preliminary AX tree", "preliminary AX tree\ncapture failed"} {
			ambiguous := input.result(&sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: raw}}})
			require.NotContains(t, ambiguous.Text, "preliminary")
			require.Contains(t, ambiguous.Text, "desktop observation failed")
		}
	}
}

func TestComputerClearDuringObservation(t *testing.T) {
	c := NewComputer(t.Context(), "s", func(context.Context, approval.Prompt) approval.Answer { return approval.Approve }, nil)
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: "js", InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		form, err := r.Session.Elicit(ctx, &sdk.ElicitParams{Mode: "form", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}}, Meta: sdk.Meta{"connector_id": "computer-use", "codex_approval_kind": "mcp_tool_call", "tool_name": "get_app_state", "tool_params": map[string]any{"app": "com.apple.Notes"}}})
		if err != nil {
			return nil, err
		}
		assert.Equal(t, "accept", form.Action)
		c.ForgetObservation()
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "previous tree"}, &sdk.ImageContent{Data: []byte("old"), MIMEType: "image/png"}}}, nil
	})
	client, peer := sdk.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), peer, nil)
	require.NoError(t, err)
	defer ss.Close()
	c.launch = func() (*computerLaunch, error) {
		return &computerLaunch{transport: client, release: func(context.Context, string, string) error { return nil }}, nil
	}
	defer c.Close()
	out, err := c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
	assert.ErrorContains(t, err, "context changed")
	assert.Empty(t, out)
	assert.Empty(t, c.observed)
}
