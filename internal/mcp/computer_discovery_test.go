package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
)

func discoveryReply(texts ...string) *sdk.CallToolResult {
	result := &sdk.CallToolResult{}
	for _, text := range texts {
		result.Content = append(result.Content, &sdk.TextContent{Text: text})
	}

	return result
}

func TestComputerDiscoveryGuidance(t *testing.T) {
	const list = `[{"id":"a"}]`
	for _, manual := range []string{freshManual, strings.Split(freshManual, "# Computer Use Confirmations Policy")[0]} {
		c := &Computer{lifetime: t.Context()}
		out, err := c.publish(t.Context(), computerInput{Action: actionListApps}, observedApp{}, discoveryReply(manual+`{"useCount":12,"lastUsedDate":"private"}`, list))
		require.NoError(t, err)
		require.Equal(t, Result{Text: list}, out)
	}
}

func TestComputerDiscoveryRecovery(t *testing.T) {
	for _, failed := range []bool{false, true} {
		var attempts atomic.Int32
		c := idleComputer(t, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			switch attempts.Add(1) {
			case 1:
				bad := discoveryReply(freshManual+"private", "broken")
				bad.IsError = failed
				return bad, nil
			case 2:
				return discoveryReply(`[{"id":"a"}]`), nil
			case 3:
				return idleError(), nil
			default:
				if err := idleForm(t, ctx, r, "get_app_state", "accept"); err != nil {
					return nil, err
				}
				return discoveryReply(freshManual, "new tree"), nil
			}
		}, func(context.Context, approval.Prompt) approval.Answer { return approval.Approve })
		c.receivedResult = false
		list := json.RawMessage(`{"action":"list_apps"}`)
		out, err := c.Call(t.Context(), list)
		require.NoError(t, err)
		require.True(t, out.IsError)
		require.NotContains(t, out.Text, "private")
		require.True(t, c.receivedResult)
		out, err = c.Call(t.Context(), list)
		require.NoError(t, err)
		require.Equal(t, Result{Text: `[{"id":"a"}]`}, out)
		out, err = c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
		require.NoError(t, err)
		require.Contains(t, out.Text, "Confirmations Policy")
		require.Contains(t, out.Text, "new tree")
		require.NotContains(t, out.Text, "private")
		require.EqualValues(t, 4, attempts.Load())
	}
}

func TestComputerDiscoveryOrder(t *testing.T) {
	const first = `{"id":"a","displayName":"A","isRunning":false}`
	const second = `{"id":"a","displayName":"A","isRunning":true}`
	const third = `{"id":"b"}`
	const ordered = `[` + first + `,` + second + `,` + third + `]`
	for _, list := range []string{ordered, `[` + third + `,` + second + `,` + first + `]`} {
		require.Equal(t, Result{Text: ordered}, discoveredApps(discoveryReply(list)))
	}
}

func TestComputerDiscoveryLateManual(t *testing.T) {
	var attempts atomic.Int32
	c := idleComputer(t, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		switch attempts.Add(1) {
		case 1:
			return idleError(), nil
		case 2:
			out := discoveryReply("list failed")
			out.IsError = true
			return out, nil
		default:
			if err := idleForm(t, ctx, r, "get_app_state", "accept"); err != nil {
				return nil, err
			}
			return discoveryReply(freshManual), nil
		}
	}, func(context.Context, approval.Prompt) approval.Answer { return approval.Approve })
	out, err := c.Call(t.Context(), json.RawMessage(`{"action":"list_apps"}`))
	require.NoError(t, err)
	require.True(t, out.IsError)
	out, err = c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
	require.NoError(t, err)
	require.True(t, out.IsError)
	require.NotContains(t, out.Text, "JavaScript")
	require.Empty(t, c.observed)
}
