package embedded

import (
	"context"
	"fmt"
	"testing"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah/internal/review"
)

// benchHistory is a session's history: a task, then n tool rounds, each a
// call with a few hundred bytes of arguments and its result.
func benchHistory(n int) []llm.Item {
	items := []llm.Item{typed("fix the failing tests in the parser package and keep the public API")}
	for i := range n {
		id := fmt.Sprintf("call-%d", i)
		items = append(items, callItem(id, "Bash", fmt.Sprintf(`{"command":"go test ./internal/parser/... -run TestCase%d -count=1 2>&1 | tail -n 40"}`, i)))
		r := resultItem(id)
		r.Data = llm.ToolResult{CallID: id, Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: fmt.Sprintf("--- FAIL: TestCase%d (0.00s)\n    parser_test.go:%d: unexpected token\nFAIL\n", i, i)}}}
		items = append(items, r)
	}

	return items
}

// BenchmarkTranscript_Request is what each model request of a run costs
// the auto-reviewer's view with auto-review off: the request is sent, its
// response stored, and no review reads the view. One run of 20 requests
// on a 200-round history per op.
func BenchmarkTranscript_Request(b *testing.B) {
	history := benchHistory(200)
	b.ReportAllocs()
	for b.Loop() {
		tr := newTranscript(review.Limits{})
		sending, seen, end := tr.openRun()
		for i := range 20 {
			input := history[:len(history)-2*(20-i)]
			ctx := context.WithValue(context.Background(), requestCursor{}, localfile.Cursor{TurnID: "t", Sequence: sessionstore.Sequence(i + 1)})
			req := llm.Request{Input: input}
			sending(ctx, req)
			resp := llm.Response{ID: fmt.Sprint(i), Output: []llm.Item{callItem(fmt.Sprintf("next-%d", i), "Bash", `{"command":"ls"}`)}}
			seen(ctx, req, resp)
			tr.stored("t", resp)
		}
		end()
	}
}

// BenchmarkTranscript_Review is the same run with a review after every
// request, auto-review's worst case: the view is built each time.
func BenchmarkTranscript_Review(b *testing.B) {
	history := benchHistory(200)
	b.ReportAllocs()
	for b.Loop() {
		tr := newTranscript(review.Limits{})
		sending, seen, end := tr.openRun()
		for i := range 20 {
			input := history[:len(history)-2*(20-i)]
			ctx := context.WithValue(context.Background(), requestCursor{}, localfile.Cursor{TurnID: "t", Sequence: sessionstore.Sequence(i + 1)})
			req := llm.Request{Input: input}
			sending(ctx, req)
			resp := llm.Response{ID: fmt.Sprint(i), Output: []llm.Item{callItem(fmt.Sprintf("next-%d", i), "Bash", `{"command":"ls"}`)}}
			seen(ctx, req, resp)
			tr.stored("t", resp)
			_ = tr.snapshot()
		}
		end()
	}
}
