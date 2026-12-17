package embedded

import (
	"fmt"
	"testing"

	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/toolbridge"
	"github.com/viktordanov/uah/internal/toolpolicy"
)

func benchmarkMCPTools(n int) []mcp.Tool {
	tools := make([]mcp.Tool, n)
	for i := range tools {
		tools[i] = mcp.Tool{
			Server: "docs", Tool: fmt.Sprintf("read_%04d", i),
			Description: "Read a document by name.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}},
		}
	}

	return mcp.Qualify(tools)
}

// BenchmarkMCPRun includes the cost of building the shared view once per
// run. Resolve and describe are repeated on the same filtered snapshot.
func BenchmarkMCPRun(b *testing.B) {
	for _, n := range []int{0, 8, 128, 512} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			allowed := benchmarkMCPTools(n)
			base := tool.NewRegistry(tool.StaticTranslators{})
			p := toolpolicy.Policy{Allow: []string{"mcp__docs__*"}}
			run := mcpRun{tools: newRunTools(allowed)}
			r := withMCP(base, run, mcpGate{})
			b.Run("offer", func(b *testing.B) {
				for b.Loop() {
					snapshot := mcpRun{tools: newRunTools(allowed)}
					defs := withMCP(base, snapshot, mcpGate{}).StaticDefinitions()
					if len(defs) != n {
						b.Fatal(len(defs))
					}
				}
			})
			if n == 0 {
				return
			}
			name := allowed[n-1].Name
			restricted := withPolicy(r, p, run.tools)
			b.Run("policy", func(b *testing.B) {
				for b.Loop() {
					if _, ok := restricted.Resolve(name); !ok {
						b.Fatal(name)
					}
				}
			})
			br := &bridge{state: bridgeState{tools: run.tools}}
			req := toolbridge.Request{Op: toolbridge.OpDescribe, Name: name}
			b.Run("describe", func(b *testing.B) {
				for b.Loop() {
					if !br.answer(b.Context(), req).OK {
						b.Fatal(name)
					}
				}
			})
		})
	}
}

func BenchmarkMCPSearch(b *testing.B) {
	for _, n := range []int{8, 128, 512, 4096} {
		catalog := benchmarkMCPTools(n)
		for i := range catalog {
			catalog[i].Deferred = true
		}
		s := toolSearch{tools: newRunTools(catalog)}
		for _, query := range []string{"read_0001", "document", "missing"} {
			b.Run(fmt.Sprintf("%d/%s", n, query), func(b *testing.B) {
				for b.Loop() {
					s.find(query, maxSearchHits)
				}
			})
		}
	}
}
