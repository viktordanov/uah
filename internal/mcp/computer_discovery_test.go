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
		require.NotContains(t, out.Text, "Confirmations Policy")
		require.Equal(t, "new tree", out.Text)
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

// A manual that first arrives on an inspect after a failed listing is
// dropped whole, on success and on failure: none of its text, usage data
// after the policy heading included, reaches the model.
func TestComputerDiscoveryLateManual(t *testing.T) {
	const manual = freshManual + `{"useCount":12,"lastUsedDate":"private"}`
	for _, tree := range []string{"", "new tree"} {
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
				if tree == "" {
					return discoveryReply(manual), nil
				}
				return discoveryReply(manual, tree), nil
			}
		}, func(context.Context, approval.Prompt) approval.Answer { return approval.Approve })
		out, err := c.Call(t.Context(), json.RawMessage(`{"action":"list_apps"}`))
		require.NoError(t, err)
		require.True(t, out.IsError)
		out, err = c.Call(t.Context(), json.RawMessage(`{"action":"inspect","app":"Notes"}`))
		require.NoError(t, err)
		for _, private := range []string{"JavaScript", "Confirmations Policy", "useCount", "private"} {
			require.NotContains(t, out.Text, private)
		}
		if tree == "" {
			require.True(t, out.IsError)
			require.Empty(t, c.observed)
		} else {
			require.False(t, out.IsError)
			require.Equal(t, tree, out.Text)
		}
	}
}
