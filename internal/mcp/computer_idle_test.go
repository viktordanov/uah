package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
)

const idleNotice = "Kernel state was reset after inactivity. This code was not executed. Reinitialize your imports, variables, and browser handles, then retry."
const freshManual = "## Computer Use\n\nControl native apps and browsers on the user’s computer.\nUse `cua_repl` (JavaScript) for actions.\n# Computer Use Confirmations Policy\n- Avoid redundant confirmations if you already confirmed something and there is no material new risk."

func idleComputer(t *testing.T, handler func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error), confirm approval.Ask) *Computer {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: "js", InputSchema: map[string]any{"type": "object"}}, handler)
	return idleClient(t, server, confirm)
}

func idleClient(t *testing.T, server *sdk.Server, confirm approval.Ask) *Computer {
	t.Helper()
	client, peer := sdk.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), peer, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	c := NewComputer(t.Context(), "s", confirm, nil)
	c.launch = func() (*computerLaunch, error) {
		return &computerLaunch{transport: client, release: func(context.Context, string, string) error { return nil }}, nil
	}
	t.Cleanup(func() { _ = c.Close() })
	c.observed = observedApp{name: "Notes", hasTree: true, access: approval.ComputerAccess{ID: "com.apple.Notes"}}
	c.receivedResult = true
	return c
}

func idlePermission(tool string) *sdk.ElicitParams {
	return &sdk.ElicitParams{Mode: "form", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}}, Meta: sdk.Meta{"connector_id": "computer-use", "codex_approval_kind": "mcp_tool_call", "tool_name": tool, "tool_params": map[string]any{"app": "com.apple.Notes"}}}
}

func idleForm(t *testing.T, ctx context.Context, r *sdk.CallToolRequest, tool, want string) error {
	t.Helper()
	res, err := r.Session.Elicit(ctx, idlePermission(tool))
	if assert.NoError(t, err) {
		assert.Equal(t, want, res.Action)
	}
	return err
}

func idleError() *sdk.CallToolResult {
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: idleNotice}}}
}

func TestComputerRejectsInlineRetry(t *testing.T) {
	for _, args := range []string{`{"action":"inspect","app":"Notes"}`, `{"action":"key","app":"Notes","text":"Return"}`} {
		t.Run(args, func(t *testing.T) {
			server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
			var sent atomic.Int32
			// Return the inline request on the wire, bypassing the
			// server SDK's conversion to a legacy elicitation.
			server.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
				return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
					params, ok := req.GetParams().(*sdk.CallToolParamsRaw)
					if method != "tools/call" || !ok || params.Name != "js" {
						return next(ctx, method, req)
					}
					if sent.Add(1) > 1 {
						return idleError(), nil
					}
					var result sdk.CallToolResult
					err := json.Unmarshal([]byte(`{"resultType":"input_required"}`), &result)
					result.InputRequests = sdk.InputRequestMap{"confirm": idlePermission("get_app_state")}
					return &result, err
				}
			})
			c := idleClient(t, server, func(_ context.Context, p approval.Prompt) approval.Answer {
				if strings.Contains(p.Command, "press") {
					return approval.Approve
				}
				return approval.Decline
			})
			out, err := c.Call(t.Context(), json.RawMessage(args))
			require.EqualValues(t, 1, sent.Load())
			require.ErrorContains(t, err, "additional input")
			require.Empty(t, out)
			require.Empty(t, c.observed)
		})
	}
}

func TestComputerIdleRead(t *testing.T) {
	for _, tc := range []struct{ name, args string }{
		{"list", `{"action":"list_apps"}`},
		{"inspect", `{"action":"inspect","app":"Notes","diff":true}`},
		{"combined", `{"action":"inspect_screenshot","app":"Notes","diff":true}`},
		{"screenshot", `{"action":"screenshot","app":"Notes"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts, asked, dispatch atomic.Int32
			c := idleComputer(t, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				var args struct{ Code string }
				if err := json.Unmarshal(r.Params.Arguments, &args); err != nil {
					return nil, err
				}
				n := attempts.Add(1)
				if tc.name == "inspect" || tc.name == "combined" {
					assert.Equal(t, n == 1, strings.Contains(args.Code, "disableDiffing:false"))
					assert.Equal(t, n == 2, strings.Contains(args.Code, "disableDiffing:true"))
				}
				if n == 1 {
					return idleError(), nil
				}
				if tc.name != "list" {
					if err := idleForm(t, ctx, r, "get_app_state", "accept"); err != nil {
						return nil, err
					}
				}
				reply := &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: freshManual}}}
				text := "fresh observation"
				if tc.name == "list" {
					text = `[{"id":"org.fixture","displayName":"fresh observation","isRunning":false,"lastUsedDate":"private","useCount":12}]`
				}
				if tc.name == "combined" || tc.name == "screenshot" {
					_, rest, found := strings.Cut(args.Code, `nodeRepl.write("`)
					assert.True(t, found)
					marker, _, _ := strings.Cut(rest, `"`)
					text = "stale tree" + marker + text
					reply.Content = append(reply.Content, &sdk.ImageContent{MIMEType: "image/png", Data: []byte("png")})
				}
				reply.Content = append(reply.Content, &sdk.TextContent{Text: text})
				return reply, nil
			}, func(context.Context, approval.Prompt) approval.Answer { asked.Add(1); return approval.Approve })
			out, err := c.CallWithDispatch(t.Context(), json.RawMessage(tc.args), func() { dispatch.Add(1) })
			require.NoError(t, err)
			require.False(t, out.IsError, out.Text)
			assert.EqualValues(t, 2, attempts.Load())
			if tc.name == "list" {
				assert.Zero(t, asked.Load())
				assert.Contains(t, out.Text, `"isRunning":false`)
				assert.NotContains(t, out.Text, "private")
				assert.NotContains(t, out.Text, "useCount")
			} else {
				assert.EqualValues(t, 1, asked.Load())
			}
			assert.EqualValues(t, 1, dispatch.Load())
			assert.Equal(t, tc.name != "screenshot", strings.Contains(out.Text, "fresh observation"))
			assert.Equal(t, tc.name == "combined" || tc.name == "screenshot", len(out.Images) == 1)
			assert.NotContains(t, out.Text, "stale")
			assert.Equal(t, tc.name != "list", strings.Contains(out.Text, "Confirmations Policy"))
			assert.NotContains(t, out.Text, "JavaScript")
			assert.Equal(t, tc.name == "inspect" || tc.name == "combined", c.observed.hasTree)
			assert.Equal(t, tc.name != "list", c.observed.access.ID == "com.apple.Notes")
		})
	}
}

func TestComputerIdleNotification(t *testing.T) {
	var sent atomic.Int32
	c := idleComputer(t, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		if sent.Add(1) == 1 {
			err := r.Session.NotifyProgress(ctx, &sdk.ProgressNotificationParams{ProgressToken: "unrelated", Progress: 1})
			return idleError(), err
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: `[{"id":"com.apple.Notes"}]`}}}, nil
	}, func(context.Context, approval.Prompt) approval.Answer { return approval.Approve })
	out, err := c.Call(t.Context(), json.RawMessage(`{"action":"list_apps"}`))
	require.NoError(t, err)
	require.EqualValues(t, 2, sent.Load())
	require.Contains(t, out.Text, "Notes")
	require.Empty(t, c.observed)
}

func TestComputerIdleStops(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		count      int32
		message    string
	}{
		{"repeated", `{"action":"list_apps"}`, 2, "inactivity"},
		{"click", `{"action":"click","app":"Notes","element":7}`, 1, "inspect"},
		{"type", `{"action":"type","app":"Notes","text":"hello"}`, 1, "inspect"},
		{"partial", `{"action":"type","app":"Notes","text":"` + strings.Repeat("a", 10000) + `"}`, 2, "partially entered"},
		{"clear", `{"action":"list_apps"}`, 1, "context changed"},
		{"extra", `{"action":"list_apps"}`, 1, "could not list applications"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent atomic.Int32
			var c *Computer
			c = idleComputer(t, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				n := sent.Add(1)
				if tc.name == "partial" && n == 1 {
					return &sdk.CallToolResult{}, idleForm(t, ctx, r, "type_text", "accept")
				}
				if tc.name == "clear" {
					c.ForgetObservation()
				}
				text := idleNotice
				if tc.name == "extra" {
					text += " other error"
				}
				return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: text}}}, nil
			}, func(context.Context, approval.Prompt) approval.Answer { return approval.Approve })
			out, err := c.Call(t.Context(), json.RawMessage(tc.args))
			if err != nil {
				out.Text = err.Error()
			} else {
				require.True(t, out.IsError)
			}
			assert.Contains(t, out.Text, tc.message)
			if tc.name == "type" {
				assert.NotContains(t, out.Text, "partially entered")
			}
			if tc.name != "extra" {
				assert.Empty(t, c.observed)
				assert.False(t, c.receivedResult)
			}
			assert.Equal(t, tc.count, sent.Load())
		})
	}
}

func TestComputerPipeStartup(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		attempts   int32
	}{
		{"list", `{"action":"list_apps"}`, 1},
		{"inspect", `{"action":"inspect","app":"Notes"}`, 1},
		{"after idle", `{"action":"list_apps"}`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent atomic.Int32
			c := idleComputer(t, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				if sent.Add(1) < tc.attempts {
					return idleError(), nil
				}
				return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "Sky Computer Use native pipe startup failed\nprivate diagnostic"}, &sdk.TextContent{Text: freshManual}}}, nil
			}, func(context.Context, approval.Prompt) approval.Answer { return approval.Approve })
			out, err := c.Call(t.Context(), json.RawMessage(tc.args))
			require.NoError(t, err)
			require.True(t, out.IsError)
			assert.Contains(t, out.Text, "native pipe startup failed")
			assert.Contains(t, out.Text, "new message")
			assert.NotContains(t, out.Text, "private")
			assert.NotContains(t, out.Text, "redundant")
			assert.True(t, c.closed)
			assert.Empty(t, c.observed)
			_, err = c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
			require.ErrorContains(t, err, "new run")
			assert.Equal(t, tc.attempts, sent.Load())
		})
	}
}

func TestComputerUnapprovedStateStopsRun(t *testing.T) {
	var sent atomic.Int32
	c := idleComputer(t, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		sent.Add(1)
		return &sdk.CallToolResult{RequestState: "more", Content: []sdk.Content{&sdk.TextContent{Text: "private"}}}, nil
	}, func(context.Context, approval.Prompt) approval.Answer { return approval.Approve })
	for range 2 {
		out, err := c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
		require.ErrorContains(t, err, "stopped")
		require.Empty(t, out)
	}
	require.EqualValues(t, 1, sent.Load())
}

func TestComputerStartupWithStructuredContent(t *testing.T) {
	c := idleComputer(t, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{
			IsError:           true,
			Content:           []sdk.Content{&sdk.TextContent{Text: "Sky Computer Use native pipe startup failed"}},
			StructuredContent: map[string]any{"tree": "private text"},
		}, nil
	}, func(context.Context, approval.Prompt) approval.Answer { return approval.Approve })
	out, err := c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
	require.ErrorContains(t, err, "without a verified approval form")
	require.NotContains(t, err.Error(), "private")
	require.Empty(t, out)
	require.False(t, c.closed)
	out, err = c.Call(t.Context(), json.RawMessage(`{"action":"list_apps"}`))
	require.NoError(t, err)
	require.True(t, out.IsError)
	require.Contains(t, out.Text, "could not list applications")
	require.NotContains(t, out.Text, "private")
	require.False(t, c.closed)
}

func TestComputerStartupTextInTree(t *testing.T) {
	for _, text := range []string{
		"Sky Computer Use native pipe startup failed",
		"Computer Use server error -10005: codex app-server exited before returning a response",
	} {
		t.Run(text, func(t *testing.T) {
			c := idleComputer(t, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				err := idleForm(t, ctx, r, "get_app_state", "accept")
				return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{
					&sdk.TextContent{Text: "Notes: " + text},
					&sdk.TextContent{Text: "capture failed"},
					&sdk.TextContent{Text: freshManual},
				}}, err
			}, func(context.Context, approval.Prompt) approval.Answer { return approval.Approve })
			out, err := c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
			require.NoError(t, err)
			require.Equal(t, Result{IsError: true, Text: captureFailure}, out)
			require.False(t, c.closed)
		})
	}
}

func TestComputerIdleCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var sent atomic.Int32
	c := idleComputer(t, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		sent.Add(1)
		cancel()
		return idleError(), nil
	}, func(context.Context, approval.Prompt) approval.Answer { return approval.Approve })
	out, err := c.Call(ctx, json.RawMessage(`{"action":"inspect","app":"Notes"}`))
	require.Error(t, err)
	assert.Empty(t, out)
	assert.Empty(t, c.observed)
	assert.EqualValues(t, 1, sent.Load())
}

func TestComputerIdleAmbiguous(t *testing.T) {
	for _, mode := range []string{"success", "extra text", "manual", "image", "structured", "unexpected form", "accepted form", "declined form", "invalid schema", "roots"} {
		t.Run(mode, func(t *testing.T) {
			var sent atomic.Int32
			c := idleComputer(t, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				sent.Add(1)
				response := idleError()
				switch mode {
				case "success":
					response.IsError = false
				case "extra text":
					response.Content = append(response.Content, &sdk.TextContent{Text: "private tree"})
				case "manual":
					response.Content = append(response.Content, &sdk.TextContent{Text: freshManual})
				case "image":
					response.Content = append(response.Content, &sdk.ImageContent{MIMEType: "image/png", Data: []byte("private")})
				case "structured":
					response.StructuredContent = map[string]any{"private": true}
				case "unexpected form":
					return response, idleForm(t, ctx, r, "click", "decline")
				case "invalid schema":
					_, err := r.Session.Elicit(ctx, &sdk.ElicitParams{Mode: "form", RequestedSchema: map[string]any{"type": "string"}})
					assert.Error(t, err)
				case "roots":
					_, err := r.Session.ListRoots(ctx, nil)
					assert.NoError(t, err)
				case "accepted form", "declined form":
					want := "accept"
					if mode == "declined form" {
						want = "decline"
					}
					return response, idleForm(t, ctx, r, "get_app_state", want)
				}
				return response, nil
			}, func(context.Context, approval.Prompt) approval.Answer {
				if mode == "declined form" {
					return approval.Decline
				}
				return approval.Approve
			})
			out, err := c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
			assert.EqualValues(t, 1, sent.Load())
			if mode == "accepted form" {
				require.NoError(t, err)
				assert.Equal(t, Result{IsError: true, Text: captureFailure}, out)
				return
			}
			require.Error(t, err)
			assert.Empty(t, out)
			assert.NotContains(t, err.Error(), "private")
			assert.NotContains(t, err.Error(), "JavaScript")
			assert.Equal(t, mode == "declined form", strings.Contains(err.Error(), "not approved"))
		})
	}
}

func TestComputerIdleFreshConsent(t *testing.T) {
	for _, mode := range []string{"missing", "declined", "reason", "cleared", "withdrawn"} {
		t.Run(mode, func(t *testing.T) {
			var sent atomic.Int32
			var c *Computer
			c = idleComputer(t, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				if sent.Add(1) == 1 {
					return idleError(), nil
				}
				if mode != "missing" {
					want := "accept"
					if mode == "declined" || mode == "withdrawn" || mode == "reason" {
						want = "decline"
					}
					if err := idleForm(t, ctx, r, "get_app_state", want); err != nil {
						return nil, err
					}
				}
				if mode == "cleared" {
					c.ForgetObservation()
				}
				return &sdk.CallToolResult{IsError: mode == "declined" || mode == "reason", Content: []sdk.Content{&sdk.TextContent{Text: "private tree"}, &sdk.TextContent{Text: freshManual}}}, nil
			}, func(ctx context.Context, _ approval.Prompt) approval.Answer {
				if mode == "withdrawn" {
					c.ForgetObservation()
					assert.ErrorIs(t, ctx.Err(), context.Canceled)
					return approval.Decline
				}
				if mode == "reason" {
					return approval.DeclineBecause("declined by reviewer")
				}
				if mode == "declined" {
					return approval.Decline
				}
				return approval.Approve
			})
			out, err := c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
			want := map[string]string{"missing": "approval form", "declined": "not approved", "reason": "not approved", "cleared": "context changed", "withdrawn": "approval was withdrawn"}
			require.ErrorContains(t, err, want[mode])
			assert.NotContains(t, err.Error(), "private")
			assert.NotContains(t, err.Error(), "Confirmations Policy")
			assert.Empty(t, out)
			assert.Empty(t, c.observed)
			assert.EqualValues(t, 2, sent.Load())
		})
	}
}

func TestComputerIdleBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sent atomic.Int32
		c := idleComputer(t, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			if sent.Add(1) == 1 {
				time.Sleep(90 * time.Second)
				return idleError(), nil
			}
			time.Sleep(45 * time.Second)
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "late result"}}}, nil
		}, func(context.Context, approval.Prompt) approval.Answer { return approval.Approve })
		start := time.Now()
		out, err := c.Call(t.Context(), json.RawMessage(`{"action":"list_apps"}`))
		require.Error(t, err)
		assert.Empty(t, out)
		assert.Equal(t, 2*time.Minute, time.Since(start))
		assert.EqualValues(t, 2, sent.Load())
	})
}

func TestComputerDiscoveryRejectsMalformedList(t *testing.T) {
	for _, text := range []string{freshManual + `[{"id":"a","useCount":12}]`, `[null]`, `[{}]`, `[{"useCount":12}]`, `null`} {
		c := new(Computer)
		c.lifetime = t.Context()
		out, err := c.publish(t.Context(), computerInput{Action: actionListApps}, observedApp{}, &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}})
		require.NoError(t, err)
		require.True(t, out.IsError)
		require.Equal(t, "Computer Use could not read the application list", out.Text)
	}
	require.Equal(t, "[]", discoveredApps(&sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "[]"}}}).Text)
}
