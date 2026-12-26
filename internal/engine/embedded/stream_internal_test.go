package embedded

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
)

// readAttempt reads stream as the body of an attempt of c, as the runner
// does.
func readAttempt(t *testing.T, c *modelCall, stream string) string {
	t.Helper()
	c.start(0)
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(iotest.OneByteReader(strings.NewReader(stream)))}
	c.response(resp)
	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return string(out)
}

// TestAttemptBody: the runner reads the stream byte for byte, however it
// arrives, while the scanner finds the deltas in it: across reads, after
// CRLF line ends, and after a long line.
func TestAttemptBody(t *testing.T) {
	t.Parallel()

	long := `data: {"type":"response.output_item.done","item":{"text":"` + strings.Repeat("x", 1<<20) + `"}}`
	body := strings.Join([]string{
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"m1","type":"message","phase":"final_answer"}}`,
		``,
		`data: {"type":"response.output_text.delta","item_id":"m1","delta":"Hel"}` + "\r",
		"\r",
		long,
		``,
		`data: {"type":"response.output_text.delta","item_id":"m1","delta":"lo"}`,
		``,
		`data: {"type":"response.reasoning_summary_text.delta","item_id":"r1","summary_index":1,"delta":"why"}`,
		``,
		`data: {"type":"response.completed","response":{"output_text.delta":"not a delta"}}`,
		``,
	}, "\n")

	var mu sync.Mutex
	var got []core.Event
	sw := &switcher{stream: func(e core.Event) { mu.Lock(); got = append(got, e); mu.Unlock() }, text: true}
	ctx, done := sw.observe(t.Context(), kindTurn)
	read := readAttempt(t, ctx.Value(callKey{}).(*modelCall), body)
	require.NoError(t, done(nil))

	assert.Equal(t, body, read, "the runner reads the stream unchanged")
	var text, reasons []string
	for _, e := range got {
		switch v := e.(type) {
		case engine.TextDelta:
			assert.Equal(t, "m1", v.ItemID)
			assert.True(t, v.Final)
			text = append(text, v.Text)
		case engine.ReasoningDelta:
			assert.Equal(t, [2]any{"r1", 1}, [2]any{v.ItemID, v.Part})
			reasons = append(reasons, v.Text)
		case engine.ModelProgress:
		default:
			t.Errorf("unexpected %T", e)
		}
	}
	assert.Equal(t, "Hello", strings.Join(text, ""), "the deltas, in order, whether the pump merged them or not")
	assert.Equal(t, []string{"why"}, reasons)
}

func TestPendingDeltasKeepTheirBoundaries(t *testing.T) {
	t.Parallel()

	txt := func(id, text string) engine.TextDelta { return engine.TextDelta{ItemID: id, Text: text} }
	why := func(part int, text string) engine.ReasoningDelta {
		return engine.ReasoningDelta{ItemID: "r", Part: part, Text: text}
	}
	c := &modelCall{emit: func(core.Event) {}}
	for _, event := range []core.Event{
		txt("a", "one"), txt("a", " two"), txt("a", " 三"),
		txt("b", "four"), txt("b", "!"),
		why(0, "why"), why(0, "?"), why(1, "how"), why(1, " so"), why(1, "?"),
		engine.ModelProgress{Bytes: 1},
		engine.ModelProgress{Bytes: 2},
		txt("b", "a"), txt("b", "b"),
		engine.StreamReset{},
		txt("b", "c"), txt("b", "d"),
	} {
		c.pushLocked(event)
	}
	require.Equal(t, []core.Event{
		txt("a", "one two 三"), txt("b", "four!"), why(0, "why?"), why(1, "how so?"),
		engine.ModelProgress{Bytes: 2},
		txt("b", "ab"),
		engine.StreamReset{},
		txt("b", "cd"),
	}, c.pending)
}

func TestDeltaHandoff(t *testing.T) {
	t.Parallel()

	// Hand off a batch while the same answer is still growing. The next
	// batch must contain only the new text.
	sent := make(chan core.Event, 5) // four deltas and the final progress event
	sw := &switcher{stream: func(e core.Event) { sent <- e }}
	ctx, finish := sw.observe(t.Context(), kindTurn)
	defer func() { assert.NoError(t, finish(nil)) }()
	c, ok := ctx.Value(callKey{}).(*modelCall)
	require.True(t, ok)
	var batches []core.Event
	for _, pair := range [][2]string{{"first", " batch"}, {"second", " batch"}} {
		c.mu.Lock()
		for _, word := range pair {
			c.pushLocked(engine.TextDelta{ItemID: "a", Text: word})
		}
		c.mu.Unlock()

		select {
		case got := <-sent:
			batches = append(batches, got)
		case <-time.After(5 * time.Second):
			t.Fatal("event pump did not deliver a batch")
		}
	}
	require.Equal(t, []core.Event{
		engine.TextDelta{ItemID: "a", Text: "first batch"},
		engine.TextDelta{ItemID: "a", Text: "second batch"},
	}, batches)
}

// BenchmarkPendingDeltas holds the consumer still for the duration of a burst.
func BenchmarkPendingDeltas(b *testing.B) {
	const piece = "hello world "
	var delta core.Event = engine.TextDelta{ItemID: "a", Text: piece}
	want := strings.Repeat(piece, 400)
	b.SetBytes(int64(len(want)))
	b.ReportAllocs()
	for b.Loop() {
		c := &modelCall{emit: func(core.Event) {}}
		for range 400 {
			c.pushLocked(delta)
		}
		if len(c.pending) != 1 {
			b.Fatal("unmerged deltas")
		}
		if d, ok := c.pending[0].(engine.TextDelta); !ok || d.Text != want {
			b.Fatal("merged text changed")
		}
	}
}
