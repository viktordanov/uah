package embedded

import (
	"bytes"
	"cmp"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/tool"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/mcp"
)

const (
	toolSearchName = string(llm.ToolSearch)
	maxSearchHits  = 8
	maxQueryRunes  = 1024
)

// Discovery changes what the model sees. The script bridge, approval gate
// and actual calls always resolve against the same filtered runTools.
type toolSearch struct {
	tools     runTools
	servers   []string
	count     int
	model     string
	supported func(string) bool
}

func (w *wiring) toolSearch(req core.Request, scope *scope, tools runTools) *toolSearch {
	if scope.closed() || !scope.offers(toolSearchName) || slices.Contains(req.DisallowedTools, toolSearchName) ||
		!w.e.cfg.Tools.Allows(toolSearchName) {
		return nil
	}
	var servers []string
	count := 0
	for i := range tools.all {
		t := &tools.all[i]
		if !t.Deferred {
			continue
		}
		count++
		if len(servers) == 0 || servers[len(servers)-1] != t.Server {
			servers = append(servers, t.Server)
		}
	}
	if len(servers) == 0 || !w.e.models.ToolSearch(req.Provider, req.Model) {
		return nil
	}

	models, provider := w.e.models, req.Provider

	return &toolSearch{
		tools: tools, servers: servers, model: req.Model, count: count,
		supported: func(model string) bool { return models.ToolSearch(provider, model) },
	}
}

func offersMCP(tools []llm.Tool) bool {
	return slices.ContainsFunc(tools, func(t llm.Tool) bool { return strings.HasPrefix(t.Name, mcp.Prefix) })
}

func offersSearch(tools []llm.Tool) bool {
	return slices.ContainsFunc(tools, func(t llm.Tool) bool { return t.Type == llm.ToolSearch })
}

func (s *toolSearch) definition() llm.Tool {
	return llm.Tool{
		Type: llm.ToolSearch, Name: toolSearchName,
		Description: "Find tools by name or keywords on these MCP servers: " + strings.Join(s.servers, ", ") +
			". Search before calling a tool whose schema you need.",
		Parameters: mcpParameters(map[string]any{
			"query": map[string]any{schemaType: jsonString, "maxLength": maxQueryRunes},
			"limit": map[string]any{schemaType: "integer", "minimum": 1, "maximum": maxSearchHits},
		}, "query"),
	}
}

// A model switch or a catalog refresh can disable search mid-run, even
// for the starting model. Replace it only where it was offered.
func (s *toolSearch) forModel(tools []llm.Tool, model string) []llm.Tool {
	if s == nil {
		return tools
	}
	i := slices.IndexFunc(tools, func(t llm.Tool) bool { return t.Type == llm.ToolSearch })
	if i < 0 || s.supported(cmp.Or(model, s.model)) {
		return tools
	}
	out := make([]llm.Tool, 0, len(tools)-1+s.count)
	out = append(out, tools[:i]...)
	for _, t := range s.tools.all {
		if t.Deferred {
			out = append(out, mcpDefinition(t))
		}
	}

	return append(out, tools[i+1:]...)
}

// searchHit is all the value operation stores. A replay can use a current
// schema only if the alias and both components of the raw identity match.
type searchHit struct{ Name, Server, Tool string }

func (s *toolSearch) find(query string, limit int) []searchHit {
	query = strings.ToLower(strings.TrimSpace(query))
	terms := strings.FieldsFunc(query, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	q := searchQuery{text: query, terms: terms[:min(len(terms), 16)]}
	type match struct{ index, score int }
	// Keep only the best hits. Equal scores retain the catalog's raw
	// server and tool order, even when every description matches.
	var top [maxSearchHits + 1]match
	matches := top[:0]
	for i := range s.tools.all {
		t := &s.tools.all[i]
		if !t.Deferred {
			continue
		}
		score := q.score(t)
		if score == 0 || len(matches) == limit && score <= matches[limit-1].score {
			continue
		}
		j := len(matches)
		for j > 0 && score > matches[j-1].score {
			j--
		}
		matches = slices.Insert(matches, j, match{i, score})
		matches = matches[:min(len(matches), limit)]
	}
	hits := make([]searchHit, 0, len(matches))
	for _, m := range matches {
		t := &s.tools.all[m.index]
		hits = append(hits, searchHit{t.Name, t.Server, t.Tool})
	}

	return hits
}

// Reuse one buffer for the longest description scanned. Keeping a
// normalized catalog per session would retain a second copy even when
// the model never searches.
type searchQuery struct {
	text        string
	terms       []string
	description []byte
}

func (q *searchQuery) score(t *mcp.Tool) int {
	if strings.EqualFold(t.Name, q.text) || strings.EqualFold(t.Tool, q.text) {
		return 100 // higher than all 16 name terms
	}
	name := strings.ToLower(t.Name)
	q.description = q.description[:0]
	score := 0
	for _, term := range q.terms {
		if strings.Contains(name, term) {
			score += 4

			continue
		}
		if len(q.description) == 0 {
			for _, r := range t.Description {
				q.description = utf8.AppendRune(q.description, unicode.ToLower(r))
			}
		}
		if bytes.Contains(q.description, []byte(term)) {
			score++
		}
	}

	return score
}

type searchTranslator struct{ search *toolSearch }

func (t searchTranslator) Translate(ctx tool.Context, call llm.ToolCall) tool.CallStatus {
	if t.search == nil || !call.Search {
		return tool.ErrorStatus("tool search is unavailable", 0)
	}
	var args struct {
		Query string `json:"query"`
		Limit *int   `json:"limit"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil ||
		strings.TrimSpace(args.Query) == "" || utf8.RuneCountInString(args.Query) > maxQueryRunes {
		return tool.ErrorStatus("tool search requires a short query", 0)
	}
	limit := maxSearchHits
	if args.Limit != nil {
		limit = min(limit, *args.Limit)
		if limit < 1 {
			return tool.ErrorStatus("tool search limit must be positive", 0)
		}
	}
	data, err := json.Marshal(t.search.find(args.Query, limit))
	if err != nil {
		return tool.ErrorStatus(fmt.Sprintf("encode search hits: %v", err), 0)
	}
	spec, err := operation.NewValueSpec(jsontext.Value(data))
	if err != nil {
		return tool.ErrorStatus(fmt.Sprintf("build search result: %v", err), 0)
	}

	return tool.CallStatus{WaitingFor: []operation.ID{ctx.Submit(spec)}}
}

func (t searchTranslator) TranslateResult(id string, status tool.CallStatus, ops []operation.Operation) (llm.ToolResult, error) {
	out := llm.ToolResult{CallID: id}
	if status.Error != "" {
		out.Output = []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: status.Error}}

		return out, nil
	}
	if t.search == nil {
		return out, nil
	}
	if len(ops) != 1 {
		return out, fmt.Errorf("tool search %q has %d operations, want one", id, len(ops))
	}
	if ops[0].Status != operation.StatusCompleted {
		return out, nil
	}
	data, err := operation.DecodeValue(ops[0])
	if err != nil {
		return out, fmt.Errorf("decode search result %q: %w", id, err)
	}
	var hits []searchHit
	if err := json.Unmarshal(data, &hits); err != nil {
		return out, fmt.Errorf("decode search hits %q: %w", id, err)
	}
	for _, hit := range hits[:min(len(hits), maxSearchHits)] {
		item := t.search.tools.named(hit.Name)
		if item == nil || !item.Deferred || item.Server != hit.Server || item.Tool != hit.Tool {
			continue
		}
		def, err := json.Marshal(mcpDefinition(*item))
		if err != nil {
			return out, fmt.Errorf("encode search hit %q: %w", hit.Name, err)
		}
		out.Output = append(out.Output, llm.ToolResultOutput{Kind: llm.ToolResultTool, Value: string(def)})
	}

	return out, nil
}
