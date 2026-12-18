package compaction

import (
	"testing"

	"github.com/viktordanov/uah-core/harness/llm"
)

// TestOriginMarksWhatCompactionWrites: every user-role message compaction
// writes carries Origin, so a consumer never has to tell it by its words.
func TestOriginMarksWhatCompactionWrites(t *testing.T) {
	items := []llm.Item{
		SummaryMessage("the summary"),
		orphanNote(llm.ToolResult{CallID: "c1", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "ok"}}}),
	}
	items = append(items, Record{Remote: []byte(`{"type":"compaction"}`), Ledger: "## ledger"}.summaryItems()...)
	if len(items) != 4 {
		t.Fatalf("items = %d, want summary, note, placeholder and ledger", len(items))
	}
	for i, item := range items {
		if m := item.Data.(llm.Message); m.Role != llm.RoleUser || m.Origin != Origin {
			t.Errorf("item %d = %#v, want a user message with Origin %q", i, m, Origin)
		}
	}
}
