package compaction

import (
	"encoding/json/v2"
	"strings"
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

// TestHashLeavesOutOrigin: a record saved before messages had an Origin
// still matches the history: a heartbeat or a summary that is marked now
// fingerprints as the unmarked one did, byte for byte.
func TestHashLeavesOutOrigin(t *testing.T) {
	marked := []llm.Item{
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "heartbeat", Origin: llm.OriginHeartbeat}},
		SummaryMessage("the summary"),
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "the user's", Origin: "user"}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "q", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "{}"}}, Origin: "user-answer:00"}},
	}
	plain := make([]llm.Item, len(marked))
	for i, item := range marked {
		switch v := item.Data.(type) {
		case llm.Message:
			v.Origin = ""
			plain[i] = llm.Item{Type: item.Type, Data: v}
		case llm.ToolResult:
			v.Origin = ""
			plain[i] = llm.Item{Type: item.Type, Data: v}
		}
	}
	for _, fingerprint := range []func([]llm.Item) (string, error){Hash, Shape} {
		got, err := fingerprint(marked)
		if err != nil {
			t.Fatal(err)
		}
		want, err := fingerprint(plain)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("fingerprint with Origin = %s, want %s", got, want)
		}
	}
	// The unmarked encoding is the one older builds wrote.
	b, err := json.Marshal(plain[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "Origin") {
		t.Fatalf("unmarked message encodes Origin: %s", b)
	}
}

// TestShortenedMessagesAreUahs: a kept message compaction shortens is no
// longer the user's words, so it carries Origin; one kept whole does not.
func TestShortenedMessagesAreUahs(t *testing.T) {
	long := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: strings.Repeat("word ", 400)}}
	short := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "short"}}
	p := pinned{item: long, tokens: ApproxTokens(long.Data.(llm.Message).Text)}
	p.shorten(10)
	if m := p.item.Data.(llm.Message); m.Origin != Origin {
		t.Fatalf("pinned shortened = %#v, want Origin %q", m, Origin)
	}
	kept := Kept([]llm.Item{long, short}, 20)
	for _, item := range kept {
		m := item.Data.(llm.Message)
		if whole := m.Text == "short"; whole != (m.Origin == "") {
			t.Fatalf("kept %q has Origin %q", m.Text[:min(len(m.Text), 20)], m.Origin)
		}
	}
}
