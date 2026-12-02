package compaction

import (
	"fmt"
	"slices"

	"github.com/viktordanov/uah-core/harness/llm"
)

// Elision replaces old tool outputs with short stubs before a summary is
// needed. Tool outputs are most of a long context (72% in the owner's
// sessions), and old ones are rarely read again. A stubbed output stays a
// stub on every later request, so the prompt cache holds after the pass.
type Elision struct {
	// AfterCalls elides an output once this many tool calls came after
	// its call; 0 turns elision off.
	AfterCalls int
	// BigTokens elides an output over this many tokens once BigAfterCalls
	// calls came after it (0: no rule for big outputs).
	BigTokens     int64
	BigAfterCalls int
	// Shape is how an elided output is hidden: a stub in its place
	// (ShapeStub, the zero value), or its call and output deleted whole
	// (ShapeDelete). ShapeAuto is ShapeStub on every model today.
	Shape ElideShape
}

// ElideShape is how elision hides an old tool output.
type ElideShape string

const (
	// ShapeStub replaces the output with a stub (Stub) and keeps its
	// call. It is uah's default. On gpt-6.2-astra the server then removes
	// every reasoning item after the first stub.
	ShapeStub ElideShape = "stub"
	// ShapeDelete deletes whole model responses (Deletable, Delete): a
	// response's calls, their outputs, its reasoning and its messages
	// go together, or the response stays as it was. On gpt-6.2-astra a
	// deletion makes the server remove every later reasoning item, as a
	// stub does, whether it takes part of a response or whole responses
	// (B1's live test, docs/ledger/164-compaction-quality/b1-live.md).
	ShapeDelete ElideShape = "delete"
	// ShapeAuto picks the shape for the model. It is ShapeStub on every
	// model: where EditsInPlaceSafe holds, a stub keeps the reasoning, and
	// where it does not, a deletion loses the reasoning as a stub does
	// (B1), so deleting would only hide more.
	ShapeAuto ElideShape = "auto"
)

// ShapeFor is the shape elision uses on model: the configured one, with
// ShapeAuto resolved (ShapeStub, see ShapeAuto), and the zero value as
// ShapeStub. Only a configured ShapeDelete deletes.
func (e Elision) ShapeFor(_ string) ElideShape {
	if e.Shape == ShapeDelete {
		return ShapeDelete
	}

	return ShapeStub
}

// DefaultElision is uah's default: outputs older than ten calls, and
// outputs over 2,000 tokens older than three.
var DefaultElision = Elision{AfterCalls: 10, BigTokens: 2_000, BigAfterCalls: 3}

// elideMinTokens is the smallest output worth a stub: a stub takes about
// 40 tokens.
const elideMinTokens = 100

// Elidable are the call IDs of the outputs in view that the rules elide
// now, in order, without those already elided. SkillUse outputs are never
// elided: a skill's body is instructions the model follows, not data; nor
// are the advisor's, whose advice the agent goes on following.
func (e Elision) Elidable(view []llm.Item, elided []string) []string {
	if e.AfterCalls <= 0 {
		return nil
	}
	calls := map[string]llm.ToolCall{}
	after := map[string]int{} // tool calls after each call
	n := 0
	for _, item := range view {
		if c, ok := item.Data.(llm.ToolCall); ok {
			calls[c.CallID] = c
			after[c.CallID] = n
			n++
		}
	}
	done := set(elided)
	var out []string
	for _, item := range view {
		r, ok := item.Data.(llm.ToolResult)
		call, known := calls[r.CallID]
		if !ok || !known || call.Name == toolSkillUse || call.Name == toolAdvisor || done[r.CallID] {
			continue
		}
		age, tokens := n-1-after[r.CallID], EstimateTokens([]llm.Item{item})
		old := age >= e.AfterCalls || (e.BigTokens > 0 && tokens > e.BigTokens && age >= e.BigAfterCalls)
		if old && tokens >= elideMinTokens {
			out = append(out, r.CallID)
		}
	}

	return out
}

// ToHide are the call IDs whose outputs elision hides now in shape:
// Deletable for ShapeDelete, else Elidable. Resolve ShapeAuto with
// ShapeFor first.
func (e Elision) ToHide(view []llm.Item, hidden []string, shape ElideShape) []string {
	if shape == ShapeDelete {
		return e.Deletable(view, hidden)
	}

	return e.Elidable(view, hidden)
}

// Deletable are the call IDs of the whole model responses in view that
// elision deletes now, in order. A response goes only with every call it
// made, so no response is ever changed in part: the rules apply to the
// response, by the age of its newest call and the size of all its outputs.
// A response is kept when any of its calls is SkillUse or the advisor's,
// has no output in view yet, or is already hidden (a record from before
// this rule may have hidden part of it).
func (e Elision) Deletable(view []llm.Item, hidden []string) []string {
	if e.AfterCalls <= 0 {
		return nil
	}
	after := map[string]int{} // tool calls before each call
	tokens := map[string]int64{}
	n := 0
	for _, item := range view {
		switch d := item.Data.(type) {
		case llm.ToolCall:
			after[d.CallID] = n
			n++
		case llm.ToolResult:
			tokens[d.CallID] = EstimateTokens([]llm.Item{item})
		}
	}
	done := set(hidden)
	keep := func(c llm.ToolCall) bool {
		_, answered := tokens[c.CallID]

		return c.Name == toolSkillUse || c.Name == toolAdvisor || done[c.CallID] || !answered
	}
	var out []string
	for _, calls := range responseCalls(view) {
		if slices.ContainsFunc(calls, keep) {
			continue
		}
		var size int64
		for _, c := range calls {
			size += tokens[c.CallID]
		}
		age := n - 1 - after[calls[len(calls)-1].CallID]
		old := age >= e.AfterCalls || (e.BigTokens > 0 && size > e.BigTokens && age >= e.BigAfterCalls)
		if old && size >= elideMinTokens {
			for _, c := range calls {
				out = append(out, c.CallID)
			}
		}
	}

	return out
}

// responseCalls are the calls of each model response in items that made
// any, in order; a response is a run of items the model produced.
func responseCalls(items []llm.Item) [][]llm.ToolCall {
	var out [][]llm.ToolCall
	var cur []llm.ToolCall
	for i, item := range items {
		if c, ok := item.Data.(llm.ToolCall); ok {
			cur = append(cur, c)
		}
		if !modelGenerated(item) || i == len(items)-1 || !modelGenerated(items[i+1]) {
			if len(cur) > 0 {
				out = append(out, cur)
			}
			cur = nil
		}
	}

	return out
}

// Elide replaces the output of each call in ids with a stub. items is not
// changed.
func Elide(items []llm.Item, ids []string) []llm.Item {
	if len(ids) == 0 {
		return items
	}
	calls := map[string]llm.ToolCall{}
	for _, item := range items {
		if c, ok := item.Data.(llm.ToolCall); ok {
			calls[c.CallID] = c
		}
	}
	elide := set(ids)
	out := slices.Clone(items)
	for i, item := range out {
		if r, ok := item.Data.(llm.ToolResult); ok && elide[r.CallID] {
			if c, ok := calls[r.CallID]; ok {
				out[i] = llm.Item{ProviderID: item.ProviderID, Type: item.Type, Data: Stub(c, r)}
			}
		}
	}

	return out
}

// Delete leaves out the call and the output of each call in ids. When
// every call of a response is deleted, the whole response goes: its
// reasoning and its messages too, so what stays is exactly the responses
// the provider made (Deletable picks only such responses). A response
// with only some calls in ids, which a record from before that rule may
// hold, loses those calls, and its reasoning only when nothing else of it
// stays: the provider takes a reasoning item only before the item it led
// to. The rule looks only at each response's own items (a run of items
// the model produced), so the items before an unchanged point stay the
// same, which the prompt cache needs. items is not changed.
//
// On gpt-6.2-astra, E1 found that deleting whole pairs keeps the
// reasoning after them; in live sessions, deleting part of a response
// removed every later reasoning item (B1's live A/B).
func Delete(items []llm.Item, ids []string) []llm.Item {
	if len(ids) == 0 {
		return items
	}
	deleted := set(ids)
	gone := func(item llm.Item) bool {
		switch d := item.Data.(type) {
		case llm.ToolCall:
			return deleted[d.CallID]
		case llm.ToolResult:
			return deleted[d.CallID]
		}

		return false
	}
	out := make([]llm.Item, 0, len(items))
	for i := 0; i < len(items); {
		if !modelGenerated(items[i]) {
			if !gone(items[i]) {
				out = append(out, items[i])
			}
			i++

			continue
		}
		end := i
		for end < len(items) && modelGenerated(items[end]) {
			end++
		}
		response := items[i:end]
		i = end
		if wholeResponseGone(response, gone) {
			continue
		}
		dropReasoning := slices.ContainsFunc(response, gone) && !slices.ContainsFunc(response, func(item llm.Item) bool {
			_, reasoning := item.Data.(llm.Reasoning)

			return !reasoning && !gone(item)
		})
		for _, item := range response {
			_, reasoning := item.Data.(llm.Reasoning)
			if !gone(item) && (!reasoning || !dropReasoning) {
				out = append(out, item)
			}
		}
	}

	return out
}

// wholeResponseGone reports whether response made calls and every one is
// deleted.
func wholeResponseGone(response []llm.Item, gone func(llm.Item) bool) bool {
	calls := 0
	for _, item := range response {
		if _, ok := item.Data.(llm.ToolCall); ok {
			if !gone(item) {
				return false
			}
			calls++
		}
	}

	return calls > 0
}

// ElideToFit stubs tool outputs from the newest back until the estimate of
// items is at most budget tokens, as Codex trims a history over the window
// before a remote compaction. Each output keeps its item and call ID. ids
// are the stubbed calls, newest first; ok is false when items is still over
// budget with every output a stub. items is not changed.
func ElideToFit(items []llm.Item, budget int64) (out []llm.Item, ids []string, ok bool) {
	return Estimator{}.ElideToFit(items, budget)
}

// ElideToFit is the package's ElideToFit with this estimator.
func (e Estimator) ElideToFit(items []llm.Item, budget int64) (out []llm.Item, ids []string, ok bool) {
	total := e.Tokens(items)
	if total <= budget {
		return items, nil, true
	}
	calls := map[string]llm.ToolCall{}
	for _, item := range items {
		if c, ok := item.Data.(llm.ToolCall); ok {
			calls[c.CallID] = c
		}
	}
	out = slices.Clone(items)
	for i := len(out) - 1; i >= 0 && total > budget; i-- {
		r, isResult := out[i].Data.(llm.ToolResult)
		c, known := calls[r.CallID]
		if !isResult || !known {
			continue
		}
		stub := llm.Item{ProviderID: out[i].ProviderID, Type: out[i].Type, Data: Stub(c, r)}
		saved := e.Tokens(out[i:i+1]) - e.Tokens([]llm.Item{stub})
		if saved <= 0 {
			continue // already a stub, or too small for one
		}
		out[i], total = stub, total-saved
		ids = append(ids, r.CallID)
	}
	if len(ids) == 0 {
		return items, nil, false
	}

	return out, ids, total <= budget
}

// Stub is what the model sees in place of an elided output: the tool, its
// command, the exit code, and the size.
func Stub(call llm.ToolCall, r llm.ToolResult) llm.ToolResult {
	what := call.Name
	if cmd := Argument(call.Arguments, "command"); cmd != "" {
		what += fmt.Sprintf(" %#q", clip(oneLine(cmd), 200))
	} else if p := Argument(call.Arguments, "path"); p != "" {
		what += " " + p
	}
	if m := exitLine.FindAllStringSubmatch(ResultText(r), -1); len(m) > 0 {
		what += ", exit " + m[len(m)-1][1]
	}
	size := EstimateTokens([]llm.Item{{Type: llm.ItemToolResult, Data: r}})
	text := fmt.Sprintf("[uah elided this output to save context: %s, %s tokens. Run it again if you need it.]", what, Commas(size))

	return llm.ToolResult{CallID: r.CallID, Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}}}
}

func set(values []string) map[string]bool {
	m := make(map[string]bool, len(values))
	for _, v := range values {
		m[v] = true
	}

	return m
}

// union is a followed by the values of b it lacks.
func union(a, b []string) []string {
	out := slices.Clone(a)
	have := set(a)
	for _, v := range b {
		if !have[v] {
			have[v] = true
			out = append(out, v)
		}
	}

	return out
}

// WithElided is rec with ids elided too: an elision pass keeps the
// summary the record has and adds stubs.
func (r Record) WithElided(ids []string) Record {
	r.Elided = union(r.Elided, ids)

	return r
}

// WithHidden is rec with the outputs of ids hidden in shape: as stubs
// (Elided), or deleted with their calls (Deleted).
func (r Record) WithHidden(ids []string, shape ElideShape) Record {
	if shape == ShapeDelete {
		r.Deleted = union(r.Deleted, ids)

		return r
	}

	return r.WithElided(ids)
}

// Hidden are the calls whose outputs the record stubs or deletes.
func (r Record) Hidden() []string { return union(r.Elided, r.Deleted) }

// StillElided are the ids whose outputs are among items: what a new
// summary keeps of the elisions before it, since it covers the rest.
func StillElided(items []llm.Item, ids []string) []string {
	have := set(ids)
	var out []string
	for _, item := range items {
		if r, ok := item.Data.(llm.ToolResult); ok && have[r.CallID] {
			out = append(out, r.CallID)
		}
	}

	return out
}
