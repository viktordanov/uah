package embedded

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/models/modelstest"
)

func TestToolSearchRankingAndLimit(t *testing.T) {
	t.Parallel()

	items := benchmarkMCPTools(16)
	for i := 1; i < len(items); i++ {
		items[i].Deferred = true
	}
	items[15].Description = "Résumé finder"
	s := &toolSearch{tools: newRunTools(items)}
	hits := s.find("read_0015", maxSearchHits)
	require.Len(t, hits, maxSearchHits)
	require.Equal(t, items[15].Name, hits[0].Name, "an exact match outranks earlier partial matches")
	for i := 1; i < maxSearchHits; i++ {
		require.Equal(t, items[i].Name, hits[i].Name, "stable ties, direct tool excluded")
	}
	require.Equal(t, hits[:1], s.find("MCP__DOCS__READ_0015", 1))
	require.Equal(t, hits[:1], s.find("RÉSUMÉ", 2))
	require.Empty(t, s.find("absent", 1))
}

func TestToolSearchStoresOnlyIdentities(t *testing.T) {
	t.Parallel()

	snapshot := func(server, raw string) *toolSearch {
		return &toolSearch{tools: newRunTools(mcp.Qualify([]mcp.Tool{{
			Server: server, Tool: raw, Deferred: true, Description: "current description",
			InputSchema: map[string]any{"type": "object", "title": "current schema"},
		}}))}
	}
	initial := snapshot("doc-s", "read.all")
	ctx := &testOperationContext{}
	call := llm.ToolCall{Search: true, Name: toolSearchName, Arguments: `{"query":"read","limit":500}`}
	status := searchTranslator{initial}.Translate(ctx, call)
	require.Empty(t, status.Error)
	require.Len(t, ctx.specs, 1)
	spec := ctx.specs[0]
	require.Equal(t, operation.TypeValue, spec.Type)
	require.NotContains(t, string(spec.State), "current")
	ops := []operation.Operation{{Type: spec.Type, Version: spec.Version, State: spec.State, Status: operation.StatusCompleted}}

	current := snapshot("doc-s", "read.all")
	current.tools.all[0].Description = "refreshed"
	out, err := (searchTranslator{current}).TranslateResult("id", status, ops)
	require.NoError(t, err)
	require.Len(t, out.Output, 1)
	require.Equal(t, llm.ToolResultTool, out.Output[0].Kind)
	var def llm.Tool
	require.NoError(t, json.Unmarshal([]byte(out.Output[0].Value), &def))
	require.Equal(t, mcpDefinition(current.tools.all[0]), def)

	direct := snapshot("doc-s", "read.all")
	direct.tools.all[0].Deferred = false
	for _, other := range []*toolSearch{snapshot("doc_s", "read.all"), snapshot("doc-s", "read_all"), direct, nil} {
		if other != nil {
			require.Equal(t, initial.tools.all[0].Name, other.tools.all[0].Name)
		}
		result, err := (searchTranslator{other}).TranslateResult("id", status, ops)
		require.NoError(t, err)
		require.Empty(t, result.Output, "same alias alone must not bring a tool back")
	}
}

func TestToolSearchInvalidCalls(t *testing.T) {
	t.Parallel()

	ctx := &testOperationContext{}
	active := searchTranslator{&toolSearch{}}
	for _, args := range []string{"{", `{"query":"  "}`, `{"query":"x","limit":0}`, `{"query":"` + strings.Repeat("x", 1025) + `"}`} {
		require.NotEmpty(t, active.Translate(ctx, llm.ToolCall{Search: true, Name: toolSearchName, Arguments: args}).Error)
	}
	call := llm.ToolCall{Name: toolSearchName, Arguments: `{"query":"find"}`}
	require.NotEmpty(t, active.Translate(ctx, call).Error)
	call.Search = true
	require.NotEmpty(t, searchTranslator{}.Translate(ctx, call).Error)
	require.Empty(t, ctx.specs)
}

func TestToolSearchSwitchAndEstimate(t *testing.T) {
	t.Parallel()

	items := benchmarkMCPTools(12)
	for i := 1; i < len(items); i++ {
		items[i].Deferred = true
	}
	search := &toolSearch{
		tools: newRunTools(items), count: len(items) - 1, servers: []string{"docs"},
		model: "first", supported: func(model string) bool { return model == "first" || model == "second" },
	}
	base := tool.NewRegistry(tool.StaticTranslators{})
	r := withMCP(base, mcpRun{tools: search.tools, search: search}, mcpGate{})
	defs := r.StaticDefinitions()
	require.Len(t, defs, 2)
	tools := []llm.Tool{defs[0].Tool, defs[1].Tool, {Name: "end", Type: llm.ToolFunction}}
	require.Equal(t, tools, search.forModel(tools, "first"))
	require.Equal(t, tools, search.forModel(tools, "second"))
	require.Nil(t, search.forModel(nil, "other"))
	direct := search.forModel(tools, "other")
	require.Len(t, direct, len(items)+1)
	for i, item := range items {
		require.Equal(t, mcpDefinition(item), direct[i])
	}
	require.Equal(t, tools[2], direct[len(items)])
	require.Equal(t, llm.ToolSearch, tools[1].Type, "original tools preserved")

	sw := &switcher{model: "other", discovery: search}
	c := &compactor{next: sw, toolTokens: 7, toolsKnown: true, toolKey: toolsKey(tools)}
	require.Equal(t, compaction.ToolTokens(direct), c.estimatorLocked(tools).Tools)
	sw.setModel("first")
	require.Equal(t, int64(7), c.estimatorLocked(tools).Tools)
}

func TestToolSearchRechecksTheStartingModel(t *testing.T) {
	t.Parallel()

	const model = "gpt-6.2-sol"
	m := modelstest.Manager(t, models.ProviderCodex, modelstest.Source{
		Models: []models.Model{{ID: model, SearchTool: new(false)}},
	})
	items := benchmarkMCPTools(1)
	items[0].Deferred = true
	s := &toolSearch{
		tools: newRunTools(items), count: 1, model: model,
		supported: func(id string) bool { return m.ToolSearch(models.ProviderCodex, id) },
	}
	tools := []llm.Tool{s.definition()}
	require.Equal(t, tools, s.forModel(tools, model))
	m.Catalog(t.Context(), models.ProviderCodex, models.Online)
	require.False(t, s.supported(model))
	require.Equal(t, []llm.Tool{mcpDefinition(items[0])}, s.forModel(tools, model))
}

func TestToolSearchSwitchRecountsTheRequest(t *testing.T) {
	t.Parallel()

	items := benchmarkMCPTools(512)
	for i := range items {
		items[i].Deferred = true
	}
	sw, err := newSwitcher("first", variant{}, 1, func(variant) (Client, error) { return reasoningClient{}, nil })
	require.NoError(t, err)
	sw.discovery = &toolSearch{
		tools: newRunTools(items), count: len(items), model: "first",
		supported: func(id string) bool { return id == "first" },
	}
	c := &compactor{ctx: t.Context(), next: sw, window: 32_000, settings: compaction.Settings{Percent: 90}}
	req := llm.Request{Tools: []llm.Tool{sw.discovery.definition()}, Input: []llm.Item{
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "system"}},
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "start"}},
	}}
	resp, err := c.Respond(t.Context(), req, llm.RequestOptions{})
	require.NoError(t, err)
	view := append(req.Input, resp.Output...)
	view = append(view, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: strings.Repeat("x", 48_000)}})
	_, _, due := c.dueLocked(view, req.Tools)
	require.False(t, due)

	sw.setModel("direct")
	est := c.estimatorLocked(req.Tools)
	require.Less(t, est.Tools, c.autoLimit())
	require.Greater(t, est.Request(view), c.window)
	trigger, used, due := c.dueLocked(view, req.Tools)
	require.True(t, due)
	require.Equal(t, compaction.TriggerAuto, trigger)
	require.Equal(t, est.Request(view), used)
}

func TestToolSearchResumeRecountsDirectDefinitions(t *testing.T) {
	t.Parallel()

	// Search was offered before the restart, but never called. Starting on
	// an unsupported model offers every definition and creates no discovery.
	c := &compactor{
		next: &switcher{model: "direct"}, window: 32_000, settings: compaction.Settings{Percent: 90},
		used: 13_000, toolsKnown: true, toolTokens: 110,
	}
	view := []llm.Item{
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: strings.Repeat("x", 48_000)}},
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleAssistant, Text: "ready"}},
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "continue"}},
	}
	base := []llm.Tool{{Name: "Bash", Type: llm.ToolFunction}}
	require.Equal(t, c.toolTokens, c.estimatorLocked(base).Tools)
	require.Equal(t, compaction.InUse(view, c.used), c.inUseLocked(view, base, c.used))

	tools := base
	for _, item := range benchmarkMCPTools(512) {
		tools = append(tools, mcpDefinition(item))
	}
	want := compaction.Estimator{Model: "direct", Tools: compaction.ToolTokens(tools)}
	require.Greater(t, want.Request(view), c.window)
	require.Equal(t, want.Tools, c.estimatorLocked(tools).Tools)
	trigger, used, due := c.dueLocked(view, tools)
	require.True(t, due)
	require.Equal(t, compaction.TriggerAuto, trigger)
	require.Equal(t, want.Request(view), used)

	// A genuine direct-session total can still be higher than the estimate.
	require.Equal(t, want.InUse(view, 36_000), c.inUseLocked(view, tools, 36_000))

	// A prior search output is absent from the actual direct request.
	search := []llm.Item{
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "s", Name: toolSearchName, Search: true, Arguments: "{}"}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "s", CallType: llm.ToolSearch}},
	}
	require.Equal(t, want.Request(view), c.inUseLocked(append(search, view...), tools, 36_000))
}
