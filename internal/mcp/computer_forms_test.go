package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
)

// Delay handling after the SDK has read the form but before the client
// validates it. The first call may end without waiting for its form.
func TestComputerLateForm(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	answer := make(chan string, 1)
	var sent, asked atomic.Int32
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: "js", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		if sent.Add(1) != 1 {
			return idleError(), nil
		}
		go func() {
			res, err := r.Session.Elicit(ctx, idlePermission("get_app_state"))
			if assert.NoError(t, err) {
				answer <- res.Action
			}
		}()
		select {
		case <-entered:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &sdk.CallToolResult{IsError: true}, nil
	})
	client, peer := sdk.NewInMemoryTransports()
	ss, err := server.Connect(ctx, peer, nil)
	require.NoError(t, err)
	defer ss.Close()
	c := NewComputer(ctx, "s", func(context.Context, approval.Prompt) approval.Answer { asked.Add(1); return approval.Approve }, nil)
	c.runtime = &computerLaunch{transport: client, release: func(context.Context, string, string) error { return nil }}
	cl := sdk.NewClient(implementation, &sdk.ClientOptions{ElicitationHandler: c.elicit, MultiRoundTrip: &sdk.MultiRoundTripOptions{Disabled: true}})
	cl.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method == "elicitation/create" {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return next(ctx, method, req)
		}
	})
	c.client, err = cl.Connect(ctx, c.runtime, &sdk.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	require.NoError(t, err)
	defer c.Close()
	_, err = c.Call(ctx, json.RawMessage(`{"action":"inspect","app":"Notes"}`))
	assert.Error(t, err)
	c.observed = observedApp{name: "Notes", access: approval.ComputerAccess{ID: "com.apple.Notes"}}
	_, err = c.Call(ctx, json.RawMessage(`{"action":"type","app":"Notes","text":"hello"}`))
	require.ErrorIs(t, err, errPendingForm)
	assert.NotContains(t, err.Error(), "partially")
	out, err := c.Call(ctx, json.RawMessage(`{"action":"inspect","app":"Mail"}`))
	close(release)
	assert.Error(t, err)
	assert.Empty(t, out)
	select {
	case got := <-answer:
		require.Equal(t, "decline", got)
	case <-ctx.Done():
		t.Fatal("no form response")
	}
	assert.EqualValues(t, 1, sent.Load(), "no new attempt while the old form is outstanding")
	assert.EqualValues(t, 1, asked.Load(), "only pre-dispatch input consent")
	assert.Empty(t, c.observed)
}

func TestComputerInvalidAppForm(t *testing.T) {
	c := idleComputer(t, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		p := idlePermission("get_app_state")
		p.Meta["tool_params"] = map[string]any{"app": "../Notes"}
		reply, err := r.Session.Elicit(ctx, p)
		if err != nil {
			return nil, err
		}
		assert.Equal(t, "decline", reply.Action)
		return idleError(), nil
	}, func(context.Context, approval.Prompt) approval.Answer {
		t.Error("an invalid ID reached the prompt")
		return approval.Decline
	})
	out, err := c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
	require.ErrorContains(t, err, "without a verified approval form")
	require.Empty(t, out)
}

func TestComputerInlineContent(t *testing.T) {
	for _, data := range []string{`"content":[{"type":"text","text":"private"}]`, `"structuredContent":{"tree":"private"}`, `"isError":true,"content":[{"type":"text","text":"private"}]`} {
		t.Run(data, func(t *testing.T) {
			c := inlineComputer(t, `{"resultType":"input_required",`+data+`}`, false)
			out, err := c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
			require.ErrorContains(t, err, "stopped")
			require.NotContains(t, err.Error(), "private")
			require.Empty(t, out)
			require.True(t, c.closed)
		})
	}
}

func TestComputerInlineContentStopsAfterWithdrawal(t *testing.T) {
	c := inlineComputer(t, `{"requestState":"more","isError":true,"content":[{"type":"text","text":"private"}]}`, true)
	c.confirm = func(context.Context, approval.Prompt) approval.Answer {
		c.ForgetObservation()
		return approval.Decline
	}
	out, err := c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
	require.ErrorContains(t, err, "approval was withdrawn")
	require.Empty(t, out)
	require.True(t, c.closed)
}

func TestComputerInlineListingStops(t *testing.T) {
	c := inlineComputer(t, `{"requestState":"more","content":[{"type":"image","mimeType":"image/png","data":"cG5n"}]}`, false)
	c.confirm = func(context.Context, approval.Prompt) approval.Answer { return approval.Approve }
	out, err := c.Call(t.Context(), json.RawMessage(`{"action":"list_apps"}`))
	require.ErrorContains(t, err, "stopped")
	require.Empty(t, out)
	require.True(t, c.closed)
}

func TestComputerInlineDecline(t *testing.T) {
	for _, response := range []string{
		`{"resultType":"input_required"}`,
		`{"isError":true,"requestState":"more"}`,
		`{"resultType":"input_required","content":[{"type":"text","text":"private"}]}`,
	} {
		t.Run(response, func(t *testing.T) {
			c := inlineComputer(t, response, true)
			out, err := c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
			require.ErrorContains(t, err, "not approved")
			require.NotContains(t, err.Error(), "private")
			require.Empty(t, out)
			require.Equal(t, strings.Contains(response, "private"), c.closed)
		})
	}
}

func inlineComputer(t *testing.T, response string, decline bool) *Computer {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	server.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			params, ok := req.GetParams().(*sdk.CallToolParamsRaw)
			if method != "tools/call" || !ok || params.Name != "js" {
				return next(ctx, method, req)
			}
			if decline {
				res, err := req.GetSession().(*sdk.ServerSession).Elicit(ctx, idlePermission("get_app_state"))
				if err != nil {
					return nil, err
				}
				assert.Equal(t, "decline", res.Action)
			}
			var result sdk.CallToolResult
			err := json.Unmarshal([]byte(response), &result)
			return &result, err
		}
	})
	return idleClient(t, server, func(context.Context, approval.Prompt) approval.Answer { return approval.Decline })
}
