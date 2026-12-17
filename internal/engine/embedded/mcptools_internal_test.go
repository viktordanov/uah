package embedded

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/toolbridge"
)

func TestRunToolsShareNamesAndRawIdentities(t *testing.T) {
	t.Parallel()
	for _, raw := range [][]mcp.Tool{
		{{Server: "docs", Tool: "read"}, {Server: "docs", Tool: "list"}},
		// "-" precedes "0" in the raw name, but "_" follows it.
		{{Server: "a-b", Tool: "list"}, {Server: "a0b", Tool: "read"}, {Server: "a.b", Tool: "list"}},
	} {
		for i := range raw {
			raw[i].InputSchema = map[string]any{"type": "object", "title": raw[i].Server}
		}
		allowed := mcp.Qualify(raw)
		view := newRunTools(allowed)
		base := tool.NewRegistry(tool.StaticTranslators{})
		registry := withMCP(base, mcpRun{tools: view}, mcpGate{})
		s := bridgeState{tools: view}
		list := s.list()
		require.Len(t, list, len(allowed))
		defs := registry.StaticDefinitions()
		require.Len(t, defs, len(allowed))
		for i, item := range allowed {
			require.Same(t, &allowed[i], view.named(item.Name))
			require.True(t, view.contains(item.Server, item.Tool))
			require.False(t, view.contains(item.Server, "absent"))
			tr, ok := registry.Resolve(item.Name)
			require.True(t, ok)
			require.Same(t, &allowed[i], tr.(mcpTranslator).tool)
			d, ok := s.describe(item.Name)
			require.True(t, ok)
			require.Equal(t, item.Name, defs[i].Tool.Name)
			require.Equal(t, defs[i].Tool.Parameters, d.InputSchema)
			require.Equal(t, defs[i].Tool.Description, d.Description)
			require.True(t, slices.ContainsFunc(list, func(tl toolbridge.Tool) bool {
				return tl.Name == d.Name && tl.Description == d.Description && tl.InputSchema == nil
			}))
		}
		require.Nil(t, view.named("mcp__missing__read"))
		_, found := s.describe("mcp__missing__read")
		require.False(t, found)
	}
}
