package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
)

func TestComputerIndicBoundary(t *testing.T) {
	a := computerInput{App: "TextEdit", Text: strings.Repeat("x", 8186) + "क्ष"}
	steps := a.typeSteps()
	require.Len(t, steps, 2)
	assert.Contains(t, steps[1], `typeText("क्ष")`)
}

func TestComputerLongText(t *testing.T) {
	const prefix = "👩🏽‍💻\r\nCafé, “hello” 你好! \"` ${x}"
	for _, test := range []struct {
		name   string
		text   string
		failAt int
	}{
		{"paragraph", strings.Repeat(prefix, 16), 0},
		{"single failure", "some text", 1},
		{"document", strings.Repeat("x", 8191) + prefix + strings.Repeat("y", 8192), 0},
		{"partial", strings.Repeat("x", 8191) + prefix + strings.Repeat("y", 8192), 2},
		{"clear during approval", strings.Repeat("x", 9000), 0},
		{"clear after first write", strings.Repeat("x", 9000), 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			asks := 0
			var c *Computer
			c = NewComputer(t.Context(), "session", func(_ context.Context, p approval.Prompt) approval.Answer {
				asks++
				var input computerInput
				require.NoError(t, json.Unmarshal(p.Input, &input))
				assert.Equal(t, test.text, input.Text)
				if test.name == "clear during approval" {
					c.ForgetObservation()
				}
				return approval.Approve
			}, nil)
			server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
			sent := make(chan string, 8)
			server.AddTool(&sdk.Tool{Name: "js", InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				var req struct{ Code string }
				if err := json.Unmarshal(r.Params.Arguments, &req); err != nil {
					return nil, err
				}
				_, quoted, ok := strings.Cut(req.Code, "await uahApp.typeText(")
				assert.True(t, ok)
				var part string
				if err := json.Unmarshal([]byte(strings.TrimSuffix(quoted, ")")), &part); err != nil {
					return nil, err
				}
				p, err := r.Session.Elicit(ctx, &sdk.ElicitParams{
					Meta: sdk.Meta{"connector_id": "computer-use", "codex_approval_kind": "mcp_tool_call", "tool_name": "type_text", "tool_params": map[string]any{"app": "com.apple.TextEdit"}},
					Mode: "form", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				})
				if err != nil {
					return nil, err
				}
				assert.Equal(t, "accept", p.Action)
				sent <- part
				if test.name == "clear after first write" {
					c.ForgetObservation()
				}
				if len(sent) == test.failAt {
					return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "timeoutReached\n    at plugin.js:12"}}}, nil
				}
				return &sdk.CallToolResult{Content: []sdk.Content{}}, nil
			})
			client, peer := sdk.NewInMemoryTransports()
			ss, err := server.Connect(t.Context(), peer, nil)
			require.NoError(t, err)
			defer ss.Close()
			c.observed = observedApp{name: "TextEdit", access: approval.ComputerAccess{ID: "com.apple.TextEdit"}}
			c.launch = func() (*computerLaunch, error) {
				return &computerLaunch{transport: client, release: func(context.Context, string, string) error { return nil }}, nil
			}
			defer c.Close()
			args, err := json.Marshal(map[string]string{"action": "type", "app": "TextEdit", "text": test.text})
			require.NoError(t, err)
			dispatches := 0
			out, err := c.CallWithDispatch(t.Context(), args, func() { dispatches++ })
			if test.name == "clear during approval" {
				assert.Zero(t, dispatches)
			} else {
				assert.Equal(t, 1, dispatches, "one dispatch for the whole passage")
			}
			assert.Equal(t, 1, asks)
			if strings.HasPrefix(test.name, "clear ") {
				require.ErrorContains(t, err, "inspect")
				if test.name == "clear during approval" {
					assert.Empty(t, sent)
				} else {
					assert.Len(t, sent, 1)
					assert.Contains(t, err.Error(), "do not repeat")
				}
				return
			}
			require.NoError(t, err)
			if test.failAt != 0 {
				require.True(t, out.IsError)
				assert.Contains(t, out.Text, "timeoutReached")
				assert.Contains(t, out.Text, "do not repeat")
				// The TUI summarizes the last meaningful line.
				lines := strings.Split(strings.TrimSpace(out.Text), "\n")
				assert.Contains(t, lines[len(lines)-1], "partially entered")
				assert.Len(t, sent, test.failAt)
				_, err = c.Call(t.Context(), args)
				require.ErrorContains(t, err, "inspect")
				return
			}
			require.False(t, out.IsError)
			if test.name == "paragraph" {
				assert.Len(t, sent, 1)
			} else {
				require.Len(t, sent, 3)
			}
			var full string
			if test.name == "document" {
				first := <-sent
				assert.Equal(t, 8191, len(first))
				full = first
			}
			for len(sent) > 0 {
				part := <-sent
				if len(full) == 8191 {
					assert.True(t, strings.HasPrefix(part, prefix))
				}
				full += part
			}
			assert.Equal(t, test.text, full)
		})
	}
}
