package embedded

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/mcp"
)

// runTools is the immutable, policy-filtered part of one run's catalog.
// The model, script bridge and restored operations all use this view.
// mcp.Qualify sorts by raw identity before assigning possibly hashed
// names. Every filter preserves that order.
type runTools struct {
	all    []mcp.Tool
	byName map[string]int
}

func newRunTools(allowed []mcp.Tool) runTools {
	view := runTools{all: allowed}
	// Most catalogs are also sorted by exposed name. Only allocate a
	// second index when escaping or hashing changes that order.
	if !slices.IsSortedFunc(allowed, func(a, b mcp.Tool) int { return cmp.Compare(a.Name, b.Name) }) {
		view.byName = make(map[string]int, len(allowed))
		for i := range allowed {
			view.byName[allowed[i].Name] = i
		}
	}

	return view
}

func (v runTools) named(name string) *mcp.Tool {
	if v.byName != nil {
		if i, ok := v.byName[name]; ok {
			return &v.all[i]
		}

		return nil
	}
	i, ok := slices.BinarySearchFunc(v.all, name, func(t mcp.Tool, name string) int {
		return cmp.Compare(t.Name, name)
	})
	if ok {
		return &v.all[i]
	}

	return nil
}

func (v runTools) contains(server, name string) bool {
	_, ok := slices.BinarySearchFunc(v.all, [2]string{server, name}, func(t mcp.Tool, id [2]string) int {
		return cmp.Or(cmp.Compare(t.Server, id[0]), cmp.Compare(t.Tool, id[1]))
	})

	return ok
}

func mcpDefinition(t mcp.Tool) llm.Tool {
	description := t.Description
	if description == "" {
		description = fmt.Sprintf("The %s tool of the %s MCP server.", t.Tool, t.Server)
	}

	return llm.Tool{Type: llm.ToolFunction, Name: t.Name, Description: description, Parameters: t.InputSchema}
}
