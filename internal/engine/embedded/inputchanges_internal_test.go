package embedded

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
)

// completedWith is a response.completed event as gpt-6.2-astra sent it in
// experiment E1 (tools/compactprobe), with fake IDs and no model text: the
// reasoning items after an output stubbed in place were removed.
func completedWith(removed int, extra string) string {
	var ts []string
	for i := range removed {
		ts = append(ts, fmt.Sprintf(`{"type":"reasoning","id":"rs_fake%d","action":"removed","reason":"prefix_mismatch"}`, i))
	}
	if extra != "" {
		ts = append(ts, extra)
	}

	return strings.Join([]string{
		`event: response.completed`,
		`data: {"type":"response.completed","sequence_number":9,"response":{"id":"resp_fake","object":"response","model":"gpt-6.2-astra","status":"completed",` +
			`"input_transformations":[` + strings.Join(ts, ",") + `],"output":[{"id":"msg_fake","type":"message","role":"assistant","content":[]}],` +
			`"truncation":"disabled","usage":{"input_tokens":755,"input_tokens_details":{"cached_tokens":0},"output_tokens":5,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":760}}}`,
		``,
	}, "\n")
}

// TestInputTransformations: each response's input changes are logged with
// their counts. A turn request warns (InputTransformed) once per run for
// each reason that points to a uah bug, prefix_mismatch or one uah does not
// know; turn_boundary, the model's design, is only logged, and so is a
// direct call.
func TestInputTransformations(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var got []engine.InputTransformed
	var logs bytes.Buffer
	sw := &switcher{
		stream: func(e core.Event) {
			if v, ok := e.(engine.InputTransformed); ok {
				mu.Lock()
				got = append(got, v)
				mu.Unlock()
			}
		},
		logger: slog.New(slog.NewTextHandler(&logs, nil)),
	}
	send := func(kind, stream string) {
		ctx, done := sw.observe(t.Context(), kind)
		readAttempt(t, ctx.Value(callKey{}).(*modelCall), stream)
		require.NoError(t, done(nil))
	}
	boundary := `{"type":"reasoning","id":"rs_old","action":"removed","reason":"turn_boundary"}`

	send(kindTurn, completedWith(0, boundary))                                                                   // routine: logged only
	send(kindDirect, completedWith(5, ""))                                                                       // a direct call: logged only
	send(kindTurn, completedWith(2, boundary))                                                                   // warns for prefix_mismatch
	send(kindTurn, completedWith(3, ""))                                                                         // the same reason again: no warning
	send(kindTurn, completedWith(0, `{"type":"message","id":"msg_x","action":"truncated","reason":"too_long"}`)) // a new reason warns
	send(kindTurn, completedWith(0, ""))

	want := []engine.InputTransformed{
		{Model: "gpt-6.2-astra", Removed: 2, Changes: []engine.InputChange{{Type: "reasoning", Action: "removed", Reason: "prefix_mismatch", Count: 2}}},
		{Model: "gpt-6.2-astra", Changes: []engine.InputChange{{Type: "message", Action: "truncated", Reason: "too_long", Count: 1}}},
	}
	for i := range got {
		got[i].At = want[0].At
	}
	assert.Equal(t, want, got)
	assert.Equal(t, "the provider changed the request before the model read it: 2 reasoning removed (prefix_mismatch); "+
		"the model did not see those items", got[0].Text())

	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	require.Len(t, lines, 5, "every response with changes is logged, the last has none")
	assert.Contains(t, lines[0], `level=INFO msg="the provider changed the request's input" kind=turn model=gpt-6.2-astra removed=1 changes="reasoning removed turn_boundary: 1"`)
	assert.Contains(t, lines[1], "kind=direct")
	assert.Contains(t, lines[2], `level=WARN`)
	assert.Contains(t, lines[2], `changes="reasoning removed prefix_mismatch: 2; reasoning removed turn_boundary: 1"`)
	assert.Contains(t, lines[3], `level=WARN`)
}
