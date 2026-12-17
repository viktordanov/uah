package embedded

import (
	"context"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/mcp"
)

// Keep all engine tests, including their CLI subprocesses, off the real desktop.
func init() { newComputer = fixtureComputer }

func fixtureComputer(ctx context.Context, id string, confirm approval.Ask, _ func(string) bool) *mcp.Computer {
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	schema := map[string]any{"type": "object"}
	server.AddTool(&sdk.Tool{Name: "turn_ended", InputSchema: schema}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{}, nil
	})
	server.AddTool(&sdk.Tool{Name: "js", InputSchema: schema}, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		if strings.Contains(string(r.Params.Arguments), "cua.listApps(") {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: `[{"id":"org.discovery","displayName":"Notes","useCount":12}]`}}}, nil
		}
		reply, err := r.Session.Elicit(ctx, &sdk.ElicitParams{Mode: "form", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}}, Meta: sdk.Meta{"connector_id": "computer-use", "codex_approval_kind": "mcp_tool_call", "tool_name": "get_app_state", "tool_params": map[string]any{"app": "com.apple.Notes"}}})
		if err != nil {
			return nil, err
		}
		return &sdk.CallToolResult{IsError: reply.Action != "accept", Content: []sdk.Content{&sdk.TextContent{Text: "fake tree"}}}, nil
	})
	client, peer := sdk.NewInMemoryTransports()
	if _, err := server.Connect(ctx, peer, nil); err != nil {
		panic(err)
	}
	return mcp.NewComputerWithTransport(ctx, id, confirm, client)
}
