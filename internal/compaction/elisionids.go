package compaction

import (
	"slices"

	"github.com/viktordanov/uah-core/harness/llm"
)

// A saved elision has no turn ID. It cannot safely target just the
// earlier call if the provider uses that ID again in a later turn.
func repeatedCalls(input []llm.Item) map[string]bool {
	seen := map[string]bool{}
	var repeated map[string]bool
	for _, item := range input {
		call, ok := item.Data.(llm.ToolCall)
		if !ok {
			continue
		}
		if seen[call.CallID] {
			if repeated == nil {
				repeated = map[string]bool{}
			}
			repeated[call.CallID] = true
		}
		seen[call.CallID] = true
	}

	return repeated
}

func (r Record) uniqueElisions(input []llm.Item) Record {
	if len(r.Elided) == 0 && len(r.Deleted) == 0 {
		return r
	}
	if repeated := repeatedCalls(input); len(repeated) != 0 {
		ambiguous := func(id string) bool { return repeated[id] }
		r.Elided = slices.DeleteFunc(slices.Clone(r.Elided), ambiguous)
		if slices.ContainsFunc(r.Deleted, ambiguous) {
			// A stub hides one result. A deletion hides a whole response
			// and its reasoning. Restore every sibling of a reused ID
			// in each affected response, leaving the saved record intact.
			restore := map[string]bool{}
			deleted := set(r.Deleted)
			for _, calls := range responseCalls(input) {
				if slices.ContainsFunc(calls, func(c llm.ToolCall) bool { return deleted[c.CallID] && ambiguous(c.CallID) }) {
					for _, call := range calls {
						restore[call.CallID] = true
					}
				}
			}
			r.Deleted = slices.DeleteFunc(slices.Clone(r.Deleted), func(id string) bool { return restore[id] })
		}
	}

	return r
}

// ApplyCurrent returns the same model view as Apply, plus the active
// record. Only a restored output changes the pointer. The engine can
// then discard a usage measurement that predates the restoration while
// leaving the saved record intact for a rewind.
func ApplyCurrent(input []llm.Item, saved *Record) ([]llm.Item, *Record, error) {
	if saved == nil {
		return input, nil, nil
	}
	saved = saved.Current(input)
	view, err := saved.apply(input)

	return view, saved, err
}

// Current resolves elisions against raw calls, without changing the saved
// record. A checkpoint may supply the raw tail alone only when no covered
// call carries an elided or deleted ID.
func (saved *Record) Current(input []llm.Item) *Record {
	current := saved.uniqueElisions(input)
	if len(current.Elided) != len(saved.Elided) || len(current.Deleted) != len(saved.Deleted) {
		return &current
	}

	return saved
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
