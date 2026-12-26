package embedded

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/patch"
)

// TestAfterAuto_StopsWhenCompactingFreedNothing: the first response after
// an automatic compaction that reports the context still near the limit
// (a report's numbers: 243.8k of a 272k window, limit 244.8k) stops
// automatic compaction for the run, once; one that left room does not.
func TestAfterAuto_StopsWhenCompactingFreedNothing(t *testing.T) {
	t.Parallel()

	sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return &recordingClient{}, nil })
	require.NoError(t, err)
	newCompactor := func() *compactor {
		return &compactor{ctx: t.Context(), next: sw, window: 272_000, settings: compaction.Settings{Percent: 90}, emit: func(core.Event) {}}
	}

	c := newCompactor()
	c.measureAuto = true
	stopped := c.afterAutoLocked(243_800)
	require.NotNil(t, stopped)
	assert.Equal(t, engine.AutoCompactionStopped{At: stopped.At, Tokens: 243_800, Limit: 244_800}, *stopped)
	assert.Equal(t, maxAutoFailures, c.autoFailures, "automatic compaction stops for the run")
	assert.Contains(t, stopped.Text(), "/new")
	assert.NotContains(t, stopped.Text(), "/compact", "another compaction would not help either")
	assert.Nil(t, c.afterAutoLocked(250_000), "only the first response after the compaction counts")

	c = newCompactor()
	c.measureAuto = true
	assert.Nil(t, c.afterAutoLocked(120_000), "a compaction that left room")
	assert.Zero(t, c.autoFailures)
	assert.False(t, c.measureAuto)

	c = newCompactor()
	c.measureAuto, c.autoTail = true, 40_000
	assert.Nil(t, c.afterAutoLocked(243_800), "near the limit only with a large uncovered tail, which the next compaction covers")
	assert.Zero(t, c.autoFailures)

	c = newCompactor()
	c.measureAuto = true
	assert.Nil(t, c.afterAutoLocked(0), "a response with no usage")
	assert.False(t, c.measureAuto, "ends the check: a later one measures more than the compaction left")
	assert.Nil(t, c.afterAutoLocked(243_800))
}

func TestClearForgetsDesktopBeforeCompletion(t *testing.T) {
	t.Parallel()

	sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return &recordingClient{}, nil })
	require.NoError(t, err)
	forgotten, completed := false, false
	c := compactor{
		ctx: t.Context(), next: sw, log: compaction.OpenLog(t.TempDir(), "test"),
		forgetDesktop: func() { forgotten = true },
		emit: func(e core.Event) {
			if _, ok := e.(engine.CompactionStarted); ok {
				assert.True(t, forgotten, "the previous observation must be invalid before saving the clear")
				forgotten = false // a queued job enters the plugin while the record is saved
			}
			if done, ok := e.(engine.Compacted); ok {
				assert.Empty(t, done.Err)
				assert.True(t, forgotten)
				completed = true
			}
		},
	}
	job := &compactionJob{done: make(chan struct{}), cancel: func() {}}
	req := llm.Request{Input: []llm.Item{
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "read the app"}},
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleAssistant, Text: "read"}},
	}}
	c.run(t.Context(), job, req, llm.RequestOptions{}, compactionAsk{trigger: compaction.TriggerClear, history: newToolHistory()})
	require.True(t, completed)
}

func TestClearScriptedDesktop(t *testing.T) {
	t.Parallel()

	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "cli", Name: "Bash"}}
	status := shellStatus(t, "script", "cli", "private app data")
	status.Operations[0].Status = operation.StatusAwaiting
	items := []sessionstore.Item{
		{Sequence: 1, Data: sessionstore.ModelResponse{TurnID: "script", Response: llm.Response{Output: []llm.Item{call}}}},
		{Sequence: 2, Data: status},
		{Sequence: 3, Data: session.Turn{ID: "cut"}},
	}
	h := newToolHistory()
	for _, item := range items {
		h.record("s", item)
	}
	require.Empty(t, h.clearedDesktopCalls([]llm.Item{call}, false), "ordinary commands keep their result")
	require.Equal(t, []string{"cli"}, h.clearedDesktopCalls([]llm.Item{call}, true), "recovered clear cannot rely on in-memory marks")
	require.Empty(t, h.clearedDesktopCalls([]llm.Item{call, factResult("cli", "finished")}, true))
	// A fresh live clear at startup can precede the terminal status of
	// a previous shell. There is no surviving script mark or operation.
	past := append(slices.Clone(items), sessionstore.Item{Sequence: 4, Data: shellStatus(t, "script", "cli", "private app data")}, sessionstore.Item{Sequence: 5, Data: session.Turn{ID: "restart"}})
	restored := newToolHistory()
	for _, item := range past {
		restored.recordHistorical("s", item)
	}
	rebuilt := compactionAsk{cursor: localfile.Cursor{Sequence: 5, TurnID: "restart"}}
	require.NoError(t, (&resumeAnchor{startup: 4}).restoreFacts(past, &rebuilt))
	for _, before := range []*toolHistory{restored, rebuilt.history} {
		require.Equal(t, []string{"cli"}, before.clearedDesktopCalls([]llm.Item{call}, false))
		require.Empty(t, before.clearedDesktopCalls([]llm.Item{call, factResult("cli", "private app data")}, false))
	}
	h.markScript("job")
	h.record("s", sessionstore.Item{Sequence: 4, Data: shellStatus(t, "script", "cli", "private app data")})
	ask := compactionAsk{history: h, cursor: localfile.Cursor{Sequence: 3, TurnID: "cut"}}
	require.NoError(t, (&resumeAnchor{}).restoreFacts(items, &ask))
	progress := compaction.MarkProgress(factResult("cli", progressPayload+"\nOutput so far:\nprivate app data"))
	for _, history := range []*toolHistory{h, ask.history} {
		for _, covered := range [][]llm.Item{{call}, {call, progress}} {
			rec := compaction.Record{ClearedResults: history.clearedDesktopCalls(covered, false)}
			require.Equal(t, []string{"cli"}, rec.ClearedResults)
			fresh := []llm.Item{call, factResult("cli", "fresh")}
			tail := append([]llm.Item{progress, factResult("cli", "private app data")}, fresh...)
			require.Equal(t, fresh, compaction.ProjectTail(tail, rec))
		}
	}
}

func TestClearDesktopProgressBeforeRebuiltTurn(t *testing.T) {
	t.Parallel()

	covered := []llm.Item{
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "desktop", Name: "computer_use"}},
		compaction.MarkProgress(factResult("desktop", contextbuilder.ToolCallRunningPayload)),
	}
	h := newToolHistory()
	assert.Equal(t, []string{"desktop"}, h.clearedDesktopCalls(covered, false), "the job finished after the cut but before the rebuilt turn")
	assert.Empty(t, h.clearedDesktopCalls(append(covered, factResult("desktop", "final")), false))
}

func TestClearOverlappingCallsBeforeCut(t *testing.T) {
	t.Parallel()

	desktop := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: "computer_use"}}
	other := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: "Bash"}}
	for _, calls := range [][]llm.Item{{desktop, desktop}, {desktop, other}, {other, desktop}} {
		h := newToolHistory()
		h.record("s", sessionstore.Item{Sequence: 1, Data: sessionstore.ModelResponse{TurnID: "one", Response: llm.Response{Output: calls[:1]}}})
		h.record("s", sessionstore.Item{Sequence: 2, Data: sessionstore.ModelResponse{TurnID: "two", Response: llm.Response{Output: calls[1:]}}})
		rec := compaction.Record{ClearedResults: h.clearedDesktopCalls(calls, false)}
		tail := []llm.Item{factResult("id", "refused"), factResult("id", "private"), other, factResult("id", "fresh")}
		assert.Equal(t, tail[2:], compaction.ProjectTail(tail, rec))
	}
}

func TestClearDuplicateInOneResponse(t *testing.T) {
	t.Parallel()

	sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return &recordingClient{}, nil })
	require.NoError(t, err)
	c := compactor{ctx: t.Context(), next: sw, log: compaction.OpenLog(t.TempDir(), "test"), emit: func(core.Event) {}}
	h := newToolHistory()
	calls := []llm.Item{
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: "Bash"}},
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: "computer_use"}},
	}
	h.record("s", sessionstore.Item{Sequence: 1, Data: sessionstore.ModelResponse{TurnID: "turn", Response: llm.Response{Output: calls}}})
	input := []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "system"}}}
	input = append(input, calls...)
	input = append(input, factResult("id", "refused"))
	job := &compactionJob{done: make(chan struct{}), cancel: func() {}}
	c.run(t.Context(), job, llm.Request{Input: input}, llm.RequestOptions{}, compactionAsk{trigger: compaction.TriggerClear, history: h})
	rec, _, err := c.log.Last()
	require.NoError(t, err)
	require.NotNil(t, rec)
	tail := []llm.Item{calls[0], factResult("id", "fresh")}
	assert.Equal(t, tail, compaction.ProjectTail(tail, *rec))
}

func TestClearConcurrentRemoteProjection(t *testing.T) {
	t.Parallel()

	input := []llm.Item{
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "sys"}},
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: "computer_use"}},
	}
	rec, err := compaction.NewClear(input, time.Now())
	require.NoError(t, err)
	rec.ClearedResults = []string{"id"}
	rec.Remote = []byte(`{"type":"compaction"}`)
	c := compactor{record: &rec, history: newToolHistory()}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 50 {
			_ = c.withItem(t.Context())
		}
	})
	for range 50 {
		c.apply(input)
	}
	wg.Wait()
}

func TestClearDuplicateAfterCut(t *testing.T) {
	t.Parallel()

	h := newToolHistory()
	desktop := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: "computer_use"}}
	other := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: "Bash"}}
	h.record("s", sessionstore.Item{Sequence: 1, Data: sessionstore.ModelResponse{TurnID: "old", Response: llm.Response{Output: []llm.Item{desktop}}}})
	input := []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "sys"}}, desktop}
	rec, err := compaction.NewClear(input, time.Now())
	require.NoError(t, err)
	rec.ClearedResults = h.clearedDesktopCalls(input[1:], false)
	c := compactor{record: &rec, history: h}
	h.record("s", sessionstore.Item{Sequence: 2, Data: sessionstore.ModelResponse{TurnID: "dup", Response: llm.Response{Output: []llm.Item{other, other}}}})
	input = append(input, other, other, factResult("id", "refused"), factResult("id", "old desktop"))
	h.record("s", sessionstore.Item{Sequence: 3, Data: sessionstore.ModelResponse{TurnID: "fresh", Response: llm.Response{Output: []llm.Item{other}}}})
	fresh := []llm.Item{other, factResult("id", "fresh")}
	view := c.apply(append(slices.Clone(input), fresh...))
	assert.Equal(t, fresh, view[len(view)-2:])
	summary, err := (compaction.Automatic{}).Compact(t.Context(), compaction.Request{
		Input: input, Latest: c.latest(input, h), Trigger: compaction.TriggerManual,
	}, compaction.Env{Window: 100_000, Summarize: func(context.Context, []llm.Item) (compaction.Summary, error) {
		return compaction.Summary{Text: "summary"}, nil
	}})
	require.NoError(t, err)
	assert.Empty(t, summary.ClearedResults)
	assert.Equal(t, fresh, compaction.ProjectTail(fresh, summary))
}

func TestClearAdvancingSummaryDeadline(t *testing.T) {
	t.Parallel()

	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "cli", Name: "Bash"}}
	input := []llm.Item{{}, call, compaction.MarkProgress(factResult("cli", contextbuilder.ToolCallRunningPayload))}
	clear, err := compaction.NewClear(input, time.Now())
	require.NoError(t, err)
	clear.ClearedResults = []string{"cli"}
	input = append(input, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "progress"}},
		llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleAssistant, Text: "waiting"}})
	notice := compaction.MarkProgress(factResult("cli", "Still running after 5 seconds. The call continues in the background, and its result arrives in a later turn."))
	summary, err := (compaction.Automatic{}).Compact(t.Context(), compaction.Request{
		Input: append(slices.Clone(input), notice), Latest: &clear, Trigger: compaction.TriggerManual,
	}, compaction.Env{Window: 100_000, Summarize: func(context.Context, []llm.Item) (compaction.Summary, error) {
		return compaction.Summary{Text: "summary"}, nil
	}})
	require.NoError(t, err)
	require.Equal(t, len(input), summary.Covered)
	fresh := factResult("cli", "fresh")
	c := compactor{record: &summary, older: []compaction.Record{clear}}
	view := c.apply(append(input, factResult("cli", "private"), call, fresh))
	require.Contains(t, view, fresh)
	require.NotContains(t, view, factResult("cli", "private"))
}

func TestClearMismatchNeverSendsDiscardedHistory(t *testing.T) {
	t.Parallel()

	msg := func(role llm.Role, text string) llm.Item {
		return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
	}
	input := []llm.Item{
		msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "old"),
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "cli", Name: "Bash"}},
		factResult("cli", "private"), msg(llm.RoleUser, "fresh"), msg(llm.RoleAssistant, "new answer"),
		msg(llm.RoleUser, "next"),
	}
	clear, err := compaction.NewClear(input[:3], time.Now())
	require.NoError(t, err)
	clear.ClearedResults = []string{"cli"}
	bad := clear
	bad.Shape = "mismatch"
	for _, pending := range []compaction.Trigger{"", compaction.TriggerManual} {
		client := &recordingClient{}
		sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return client, nil })
		require.NoError(t, err)
		c := compactor{
			ctx: t.Context(), next: sw, pending: pending, record: &bad, emit: func(core.Event) {}, log: compaction.OpenLog(t.TempDir(), "test"),
			cuts: compaction.Cuts{{At: bad.At.Add(time.Minute), From: 50, To: 60}},
		}
		_, err = c.Respond(t.Context(), llm.Request{Input: input}, llm.RequestOptions{})
		require.ErrorContains(t, err, "/clear")
		require.Empty(t, client.reqs, "neither the summary nor the response may see the history")
		require.Empty(t, c.apply(input))
		c.requestCompaction(compaction.TriggerClear, "", "replacement")
		_, err = c.Respond(t.Context(), llm.Request{Input: input}, llm.RequestOptions{})
		require.NoError(t, err)
		require.Len(t, client.reqs, 1)
		records, _, err := c.log.Records()
		require.NoError(t, err)
		require.Len(t, records, 1)
		resumed := compactor{record: &records[0]}
		require.Equal(t, []llm.Item{input[0], input[6]}, resumed.apply(input))
	}
	// A later summary has consumed the pending result. When that summary
	// is stale, recover the original clear instead of the full history.
	summary := compaction.Record{Covered: 5, Floor: clear.Floor, Shape: "mismatch", Trigger: compaction.TriggerManual}
	c := compactor{record: &summary, older: []compaction.Record{clear}}
	require.Equal(t, []llm.Item{input[0], input[4], input[5], input[6]}, c.apply(input))
}

func TestClearDropsQueuedDesktopResult(t *testing.T) {
	t.Parallel()

	sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return &recordingClient{}, nil })
	require.NoError(t, err)
	c := compactor{ctx: t.Context(), next: sw, log: compaction.OpenLog(t.TempDir(), "test"), emit: func(core.Event) {}}
	input := []llm.Item{
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "system"}},
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "desktop", Name: "computer_use"}},
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "fresh"}},
	}
	job := &compactionJob{done: make(chan struct{}), cancel: func() {}}
	ask := compactionAsk{trigger: compaction.TriggerClear, history: newToolHistory(), boundary: toolBoundary{open: []marker{{id: "desktop", n: 1}}}}
	c.run(t.Context(), job, llm.Request{Input: input}, llm.RequestOptions{}, ask)
	rec, _, err := c.log.Last()
	require.NoError(t, err)
	require.NotNil(t, rec)
	result := func(text string) llm.Item {
		return llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "desktop", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}}}}
	}
	// A result already on the way to the coordinator missed the snapshot.
	tail := []llm.Item{input[2], result("private app list")}
	assert.Equal(t, input[2:], compaction.ProjectTail(tail, *rec))
	view, err := compaction.Apply(append(input, tail[1]), *rec)
	require.NoError(t, err)
	assert.Equal(t, []llm.Item{input[0], input[2]}, view)
	// A newer call may legitimately reuse the same ID.
	tail = append(tail, input[1], result("fresh list"))
	assert.Equal(t, []llm.Item{input[2], input[1], result("fresh list")}, compaction.ProjectTail(tail, *rec))
}

// The retained prefix can be much shorter than the covered history.
func TestPendingTokensOnCompactedView(t *testing.T) {
	t.Parallel()

	msg := func(role llm.Role, text string) llm.Item {
		return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
	}
	history := []llm.Item{msg(llm.RoleSystem, "sys")}
	for range 100 {
		history = append(history, msg(llm.RoleUser, "old"), msg(llm.RoleAssistant, "answer"))
	}
	skill := msg(llm.RoleDeveloper, "<skill>\n<name>big</name>\n"+strings.Repeat("x", 40_000)+"\n</skill>")
	history = append(history, skill, msg(llm.RoleUser, "$big now"))
	rec, err := compaction.NewRecord(history, "the summary", compaction.TriggerAuto, "m", time.Now())
	require.NoError(t, err)
	view, err := compaction.Apply(history, rec)
	require.NoError(t, err)
	require.Less(t, len(view), len(history))

	prefix, err := compaction.Apply(history[:1+rec.Covered], rec)
	require.NoError(t, err)
	tail := pendingTokens(view, len(prefix))
	assert.Equal(t, compaction.EstimateTokens(history[len(history)-2:]), tail, "the skill and its message")
}

// TestPendingCount: only the pending turn's messages are left out of what a
// compaction kept; calls kept verbatim count, and a record that covers
// more than is coverable (a /clear before an unanswered message) bounds it.
func TestPendingCount(t *testing.T) {
	t.Parallel()

	msg := func(role llm.Role, text string) llm.Item {
		return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
	}
	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "a", Name: "Bash"}}
	result := llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "a", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "out"}}}}
	input := []llm.Item{
		msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "first"), call, result, msg(llm.RoleAssistant, "done"),
		msg(llm.RoleDeveloper, "<skill>\n<name>s</name>\n</skill>"), msg(llm.RoleUser, "$s now"),
	}
	assert.Equal(t, 2, pendingCount(input, 1), "keeping the last call: the call is kept, not pending")
	assert.Equal(t, 0, pendingCount(input, 6), "a clear that covers it all")
}

// The summary promotes the receipt's policy, replacing the same pending
// developer input. The original tail length would subtract the summary.
func TestAutoCompactionPromotedNotice(t *testing.T) {
	t.Parallel()

	msg := func(role llm.Role, text string) llm.Item {
		return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
	}
	rule := contextprep.Update(contextprep.DirectoryPrefix+"api", "new policy")
	text := "paused\n\n" + rule
	n := compaction.PatchNotice{Call: 1, Result: 2, Source: "receipt", Sizes: []int{len(rule)}}
	n.Hash = n.Digest(text)
	input := []llm.Item{
		msg(llm.RoleSystem, "system"),
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "p", Name: patch.ToolName}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "p", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}}}},
		msg(llm.RoleAssistant, "done"), msg(llm.RoleDeveloper, rule), msg(llm.RoleUser, "next"),
	}
	automatic := compaction.TriggerAuto
	rec, err := compaction.NewRecord(input, strings.Repeat("x", 40_000), automatic, "m", time.Now())
	require.NoError(t, err)
	rec.Notices = []compaction.PatchNotice{n}
	makeCompactor := func() *compactor {
		t.Helper()
		client := &scriptedClient{replies: []func() (llm.Response, error){func() (llm.Response, error) {
			return llm.Response{Usage: llm.Usage{InputTokens: 9_900}}, nil
		}}}
		sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return client, nil })
		require.NoError(t, err)

		return &compactor{ctx: t.Context(), next: sw, window: 20_000, settings: compaction.Settings{Percent: 50}, emit: func(core.Event) {}}
	}
	c := makeCompactor()
	warning, _ := c.stillFull(input, nil, rec, automatic)
	assert.Contains(t, warning, "automatic compaction stops")
	rec.Summary = strings.Repeat("x", 7_000)
	for _, kind := range []string{"pending", "joins summary", "large late result", "changed policy"} {
		t.Run(kind, func(t *testing.T) {
			first, history := input, append([]llm.Item(nil), input...)
			if kind == "joins summary" {
				first = input[:1+rec.Covered]
			}
			if kind == "large late result" {
				history = append(history, llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "late", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: strings.Repeat("x", 4_000)}}}})
			}
			if kind == "changed policy" {
				history[4] = msg(llm.RoleDeveloper, contextprep.Update(contextprep.DirectoryPrefix+"api", "changed policy"))
			}
			c := makeCompactor()
			warning, prefix := c.stillFull(first, nil, rec, automatic)
			require.Empty(t, warning)
			require.Equal(t, 3, prefix)
			c.autoPrefix = prefix
			c.record, c.measureAuto, c.settled = &rec, true, true
			view, err := compaction.Apply(history, rec)
			require.NoError(t, err)
			require.GreaterOrEqual(t, len(view), 4)
			require.Equal(t, compaction.SummaryMessage(rec.SummaryText()), view[2])
			_, err = c.Respond(t.Context(), llm.Request{Input: history}, llm.RequestOptions{})
			require.NoError(t, err)
			assert.Equal(t, compaction.EstimateTokens(view[3:]), c.autoTail)
			if kind == "large late result" {
				assert.Zero(t, c.autoFailures)
			} else {
				assert.Equal(t, maxAutoFailures, c.autoFailures)
			}
		})
	}
}

// A remote summary and ledger, followed by a verbatim call, all count
// as retained. A fresh permission note before the call must not move
// the result into the measured pending turn.
func TestPendingTokensWithRemoteAndKeptCall(t *testing.T) {
	t.Parallel()

	msg := func(role llm.Role, text string) llm.Item {
		return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
	}
	input := []llm.Item{
		msg(llm.RoleSystem, "sys"), msg(llm.RoleAssistant, "done"),
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "a", Name: "Bash"}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "a", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: strings.Repeat("x", 4_000)}}}},
		msg(llm.RoleDeveloper, "<skill>\n<name>big</name>\n</skill>"), msg(llm.RoleUser, "$big now"),
	}
	rec, err := compaction.NewRecordCovering(input, 1, "", compaction.TriggerAuto, "m", time.Now())
	require.NoError(t, err)
	rec.Remote = []byte(`{"type":"compaction","encrypted_content":"opaque"}`)
	rec.Ledger = "kept ledger"
	client := &recordingClient{}
	sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return client, nil })
	require.NoError(t, err)
	note := msg(llm.RoleDeveloper, "permission update")
	sw.permissions = func(_ context.Context, req llm.Request) llm.Request {
		req.Input = slices.Insert(slices.Clip(req.Input), 3, note)

		return req
	}
	c := &compactor{ctx: t.Context(), next: sw, window: 20_000, settings: compaction.Settings{Percent: 50}, emit: func(core.Event) {}}
	warning, prefix := c.stillFull(input, nil, rec, compaction.TriggerAuto)
	require.Empty(t, warning)
	require.Equal(t, 5, prefix)
	c.record, c.measureAuto, c.settled, c.autoPrefix = &rec, true, true, prefix
	_, err = c.Respond(t.Context(), llm.Request{Input: input}, llm.RequestOptions{})
	require.NoError(t, err)
	require.Len(t, client.reqs, 1)
	require.Len(t, client.reqs[0].Input, 8)
	require.Equal(t, note, client.reqs[0].Input[3])
	assert.Equal(t, compaction.EstimateTokens(input[4:]), c.autoTail)
}
