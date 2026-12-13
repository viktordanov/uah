package compaction

import (
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah/internal/contextprep"
)

// LiveClearTail keeps unanswered tasks and skills on both sides of
// the new baseline. A pending steer may have carried a rule refreshed
// or removed by the clear, so do not restore obsolete context updates.
// A request built before the baseline applies this after adding it.
func LiveClearTail(items []llm.Item) []llm.Item {
	baseline := -1
	for i, item := range items {
		m, ok := item.Data.(llm.Message)
		if ok && m.Role == llm.RoleDeveloper && contextprep.IsPrepared(m.Text) {
			baseline = i
		}
	}
	if baseline <= 0 {
		return items
	}
	var out []llm.Item
	for i, item := range items[:baseline] {
		m, ok := item.Data.(llm.Message)
		if ok && m.Role == llm.RoleDeveloper && (contextprep.Topic(m.Text) != "" || contextprep.IsPrepared(m.Text)) {
			if out == nil {
				out = make([]llm.Item, 0, len(items))
				out = append(out, items[:i]...)
			}
			continue
		}
		if out != nil {
			out = append(out, item)
		}
	}
	if out == nil {
		return items
	}

	return append(out, items[baseline:]...)
}
