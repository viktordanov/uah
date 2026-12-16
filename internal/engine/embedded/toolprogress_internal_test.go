package embedded

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/compaction"
)

const progressPayload = "Still running after 1 second. The call continues in the background, and its result arrives in a later turn."

func shellStatus(t *testing.T, turn session.TurnID, id, out string) sessionstore.ToolCallStatus {
	t.Helper()
	state, err := json.Marshal(operation.ShellState{
		Input:  operation.ShellInput{Command: "build", Shell: "/bin/sh", Directory: "/work"},
		Result: &operation.ShellResult{Out: out, ExitCode: 2},
	})
	require.NoError(t, err)
	op := operation.Operation{
		ID: "job", Type: operation.TypeShell, Version: operation.VersionShell,
		Status: operation.StatusCompleted, State: state, MaxOutputLength: 4096,
	}

	return sessionstore.ToolCallStatus{
		TurnID: turn, CallID: id, Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}},
		Operations: []operation.Operation{op},
	}
}

func startDeadlineShell(t *testing.T, h *toolHistory, turn session.TurnID, job operation.ID, builders ...contextbuilder.Builder) []operation.Operation {
	t.Helper()
	response := llm.Response{Output: []llm.Item{{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "cli", Name: "Bash"}}}}
	status := shellStatus(t, turn, "cli", "")
	status.Operations[0].ID, status.Operations[0].Status = job, operation.StatusAwaiting
	status.Status.WaitingFor = []operation.ID{job}
	seq := sessionstore.Sequence(2*len(h.calls) + 1)
	h.record("s", sessionstore.Item{Sequence: seq, Data: sessionstore.ModelResponse{TurnID: turn, Response: response}})
	h.record("s", sessionstore.Item{Sequence: seq + 1, Data: status})
	for _, b := range builders {
		b.AddModelResponse(response)
		b.AddToolResult("cli", nil, true)
	}
	return status.Operations
}

func deadlineView(t *testing.T, b *progressBuilder, input []llm.Item) []llm.Item {
	t.Helper()
	ctx := b.bind(func(ctx context.Context, _ session.TurnID) context.Context { return ctx })(t.Context(), "next")
	_, view := (&compactor{history: b.history}).applyPinned(ctx, input)
	return view
}

func TestDesktopDeadlineReusedID(t *testing.T) {
	h := newToolHistory()
	wake := wakePolicy(time.Second, 0, 0, nil)
	b := withReplayableProgress(contextbuilder.NewBuilder(), &wake, h)
	first := startDeadlineShell(t, h, "first", "job1", b)
	_, err := b.Build()
	require.NoError(t, err)
	b.Commit()
	second := startDeadlineShell(t, h, "second", "job2", b)
	_, err = b.Build()
	require.NoError(t, err)
	b.Commit()
	for i, ops := range [][]operation.Operation{first, second} {
		wake.Progress(ops)
		b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: string(ops[0].ID)}}, false)
		request, err := b.Build()
		require.NoError(t, err)
		view := deadlineView(t, b, request.Request.Input)
		require.Len(t, view, 6+i)
		for j := 0; j <= i; j++ {
			require.Equal(t, contextbuilder.ToolCallRunningPayload, view[2+j*2].Data.(llm.ToolResult).Output[0].Value)
			require.Contains(t, view[5+j].Data.(llm.Message).Text, []string{"job1", "job2"}[j])
		}
	}
	// The first command can print the literal placeholder as its final
	// output while the second one's request is waiting for consent.
	b.Commit()
	status := shellStatus(t, "first", "cli", contextbuilder.ToolCallRunningPayload)
	status.Operations[0].ID = "job1"
	status.Status.WaitingFor = []operation.ID{"job1"}
	h.record("s", sessionstore.Item{Sequence: 5, Data: status})
	b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: contextbuilder.ToolCallRunningPayload}}, false)
	rebuilt, err := b.Build()
	require.NoError(t, err)
	view := deadlineView(t, b, rebuilt.Request.Input)
	require.Len(t, view, 7)
	require.Contains(t, view[6].Data.(llm.Message).Text, "job2")
	require.Equal(t, contextbuilder.ToolCallRunningPayload, rebuilt.Request.Input[5].Data.(llm.ToolResult).Output[0].Value)
}

func TestDesktopHeldRequestRebuild(t *testing.T) {
	for _, event := range []string{"deadline", "completion"} {
		t.Run(event, func(t *testing.T) {
			h := newToolHistory()
			wake := wakePolicy(time.Second, 0, 0, nil)
			b := withReplayableProgress(contextbuilder.NewBuilder(), &wake, h)
			p, _, _ := newTestPrefetcher(t.Context())
			p.running["job"], p.running["job2"] = false, false
			first := startDeadlineShell(t, h, "first", "job", b)
			second := startDeadlineShell(t, h, "second", "job2", b)
			deadline := func(ops []operation.Operation) {
				wake.Progress(ops)
				b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: progressPayload}}, false)
			}
			if event == "completion" {
				deadline(second)
			}
			finish := p.beginScriptAction()
			p.observe("s", sessionstore.Item{Kind: sessionstore.ItemTurn})
			before, err := b.Build()
			require.NoError(t, err)
			b.Commit()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			ctx = b.bind(func(ctx context.Context, _ session.TurnID) context.Context { return ctx })(ctx, "held")
			if event == "deadline" {
				deadline(first)
			} else {
				h.record("s", sessionstore.Item{Sequence: 5, Data: shellStatus(t, "first", "cli", "done")})
				b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "done"}}, false)
			}
			// A queued input must interrupt the wait even before the
			// script releases consent, without consuming earlier progress.
			resp, err := p.holdDesktop(&compactor{}).Respond(ctx, before.Request, llm.RequestOptions{})
			finish()
			require.NoError(t, err)
			require.Equal(t, llm.StopComplete, resp.Stop)
			b.AddModelResponse(resp)
			_, err = b.Build()
			require.NoError(t, err)
			require.Len(t, b.built, 1)
		})
	}
}

func TestDesktopDeadlineDisplacedBeforeCommit(t *testing.T) {
	h := newToolHistory()
	wake := wakePolicy(time.Second, 0, 0, nil)
	b := withReplayableProgress(contextbuilder.NewBuilder(), &wake, h)
	startDeadlineShell(t, h, "first", "job", b)
	_, err := b.Build()
	require.NoError(t, err)
	b.Commit()
	second := startDeadlineShell(t, h, "second", "job2", b)
	// The builder removes the newer call's staged placeholder when
	// the older command returns a terminal result with the same ID.
	h.record("s", sessionstore.Item{Sequence: 5, Data: shellStatus(t, "first", "cli", "older result")})
	b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "older result"}}, false)
	wake.Progress(second)
	b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: progressPayload + "\nsecond tail"}}, false)
	req, err := b.Build()
	require.NoError(t, err)
	b.Commit()
	ctx := b.bind(func(ctx context.Context, _ session.TurnID) context.Context { return ctx })(t.Context(), "next")
	c := &compactor{history: h}
	_, view := c.applyPinned(ctx, req.Request.Input)
	require.Equal(t, "older result", view[4].Data.(llm.ToolResult).Output[0].Value)
	require.Len(t, view, 6)
	progress := view[5].Data.(llm.Message).Text
	require.Contains(t, progress, "second tail")
	require.Contains(t, progress, `"cli" (occurrence 2)`)
	require.NotContains(t, progress, "summary")
	rec, err := compaction.NewRecordCovering(req.Request.Input, 2, "first finished", compaction.TriggerAuto, "test", time.Now())
	require.NoError(t, err)
	c.record = &rec
	_, view = c.applyPinned(ctx, req.Request.Input)
	require.Contains(t, view[len(view)-1].Data.(llm.Message).Text, `"cli" (occurrence 1)`)
	clear, err := compaction.NewClear(req.Request.Input, time.Now())
	require.NoError(t, err)
	c.record = &clear
	_, view = c.applyPinned(ctx, req.Request.Input)
	require.Len(t, view, 1)
	b.AddModelResponse(llm.Response{Stop: llm.StopComplete})
	replay, err := b.Build()
	require.NoError(t, err)
	require.Len(t, replay.Request.Input, 5)
}

func TestDesktopDeadlineSummary(t *testing.T) {
	h := newToolHistory()
	wake := wakePolicy(time.Second, 0, 0, nil)
	b := withReplayableProgress(contextbuilder.NewBuilder(), &wake, h)
	ops := startDeadlineShell(t, h, "first", "job", b)
	before, err := b.Build()
	require.NoError(t, err)
	b.Commit()
	rec, err := compaction.NewRecord(before.Request.Input, "summary", compaction.TriggerAuto, "test", time.Now())
	require.NoError(t, err)
	wake.Progress(ops)
	b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: progressPayload + "\nprivate tail"}}, false)
	request, err := b.Build()
	require.NoError(t, err)
	ctx := b.bind(func(ctx context.Context, _ session.TurnID) context.Context { return ctx })(t.Context(), "next")
	c := &compactor{record: &rec, history: h}
	_, view := c.applyPinned(ctx, request.Request.Input)
	require.Len(t, view, 3)
	require.Contains(t, view[2].Data.(llm.Message).Text, "private tail")
	require.Len(t, c.apply(before.Request.Input), 2, "replay has no transient notice")
	clear, err := compaction.NewClear(before.Request.Input, time.Now())
	require.NoError(t, err)
	c.record = &clear
	_, view = c.applyPinned(ctx, request.Request.Input)
	require.Len(t, view, 1, "clear must discard the update")
}

func TestDesktopDeadlineDiscardedWake(t *testing.T) {
	for _, event := range []string{"alone", "empty reply", "steer", "result", "deadline"} {
		t.Run(event, func(t *testing.T) {
			h := newToolHistory()
			wake := wakePolicy(time.Second, 0, 0, nil)
			b := withReplayableProgress(contextbuilder.NewBuilder(), &wake, h)
			bind := b.bind(func(ctx context.Context, _ session.TurnID) context.Context { return ctx })
			ops := startDeadlineShell(t, h, "old", "old-job", b)
			old, err := b.Build()
			require.NoError(t, err)
			b.Commit()
			clear, err := compaction.NewClear(old.Request.Input, time.Now())
			require.NoError(t, err)
			clear.ClearedResults = []string{"cli"}
			client := &recordingClient{}
			sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return client, nil })
			require.NoError(t, err)
			c := &compactor{ctx: t.Context(), next: sw, history: h, record: &clear, settled: true}
			steer := func() {
				require.NoError(t, b.AddExternalInput(inbox.Input{Kind: inbox.InputExternal, Payload: []byte(`"fresh"`)}))
			}
			steer()
			fresh, err := b.Build()
			require.NoError(t, err)
			b.Commit()
			_, _ = c.applyPinned(bind(t.Context(), "fresh"), fresh.Request.Input)
			reply := llm.Response{}
			if event != "empty reply" {
				reply.Output = []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleAssistant, Text: "answered"}}}
			}
			b.AddModelResponse(reply)
			switch event {
			case "steer":
				steer()
			case "result":
				b.AddToolResult("sibling", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "done"}}, false)
			case "deadline":
				newOps := startDeadlineShell(t, h, "new", "new-job", b)
				wake.Progress(newOps)
				b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "visible"}}, false)
			}
			wake.Progress(ops)
			b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "discarded"}}, false)
			request, err := b.Build()
			require.NoError(t, err)
			b.Commit()
			resp, err := c.Respond(bind(t.Context(), "deadline"), request.Request, llm.RequestOptions{})
			require.NoError(t, err)
			if event == "alone" || event == "empty reply" {
				require.Empty(t, client.reqs)
				require.Equal(t, llm.StopComplete, resp.Stop)
			} else {
				require.Len(t, client.reqs, 1)
				require.NotContains(t, fmt.Sprint(client.reqs[0].Input), "discarded")
			}
			b.AddModelResponse(resp)
			require.Empty(t, b.pending)
		})
	}
}

func TestDesktopDeadlineEffortUpdate(t *testing.T) {
	wake := wakePolicy(time.Second, 0, 0, nil)
	h := newToolHistory()
	b := withReplayableProgress(contextbuilder.NewBuilder(), &wake, h)
	wake.Progress(startDeadlineShell(t, h, "first", "job", b))
	payload := []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: progressPayload + "\nOutput so far:\nprogress"}}
	b.AddToolResult("cli", payload, false)
	_, err := b.Build()
	require.NoError(t, err)
	b.AddConfigurationUpdate("high")
	b.Commit()
	request, err := b.Build()
	require.NoError(t, err)
	view := deadlineView(t, b, request.Request.Input)
	require.Contains(t, view[len(view)-1].Data.(llm.Message).Text, payload[0].Value)
	b.AddModelResponse(llm.Response{Stop: llm.StopComplete})
	later, err := b.Build()
	require.NoError(t, err)
	require.Equal(t, contextbuilder.ToolCallRunningPayload, later.Request.Input[2].Data.(llm.ToolResult).Output[0].Value)
}

func TestDesktopDeadlinePrefix(t *testing.T) {
	h := newToolHistory()
	wake := wakePolicy(time.Second, 0, 0, nil)
	b := withReplayableProgress(contextbuilder.NewBuilder(), &wake, h)
	ops := startDeadlineShell(t, h, "first", "job", b)
	send := func() []llm.Item {
		req, err := b.Build()
		require.NoError(t, err)
		b.Commit()
		return deadlineView(t, b, req.Request.Input)
	}
	reply := llm.Response{Output: []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleAssistant, Text: "waiting"}}}}
	first := send()
	b.AddModelResponse(reply)
	wake.Progress(ops)
	b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: progressPayload}}, false)
	second := send()
	require.Equal(t, first, second[:len(first)])
	require.Len(t, second, len(first)+2)
	require.Contains(t, second[len(second)-1].Data.(llm.Message).Text, progressPayload)
	b.AddModelResponse(reply)
	b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "done"}}, false)
	third := send()
	require.Len(t, third, len(second)+2)
	require.Equal(t, second, third[:len(second)])
	require.Equal(t, "done", third[len(third)-1].Data.(llm.ToolResult).Output[0].Value)
	raw, err := b.Build()
	require.NoError(t, err)
	require.Len(t, raw.Request.Input, len(third)-1)
	clear, err := compaction.NewClear(raw.Request.Input, time.Now())
	require.NoError(t, err)
	ctx := b.bind(func(ctx context.Context, _ session.TurnID) context.Context { return ctx })(t.Context(), "clear")
	_, view := (&compactor{record: &clear, history: h}).applyPinned(ctx, raw.Request.Input)
	require.Len(t, view, 1, "a clear also drops previously delivered notes")
}

func TestDesktopDeadlineReplay(t *testing.T) {
	for _, steer := range []bool{false, true} {
		wake := wakePolicy(time.Second, 0, 0, nil)
		h := newToolHistory()
		live := withReplayableProgress(contextbuilder.NewBuilder(), &wake, h)
		replay := contextbuilder.NewBuilder()
		ops := startDeadlineShell(t, h, "first", "job", live, replay)
		if steer {
			_, err := live.Build()
			require.NoError(t, err)
			live.Commit()
			replay.Commit()
		}
		wake.Progress(ops)
		payload := []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: progressPayload + "\nOutput so far:\nprogress\nuah: it runs as process group 42; to stop it, run kill -- -42"}}
		live.AddToolResult("cli", payload, false)
		before, err := live.Build()
		require.NoError(t, err)
		require.Len(t, before.Request.Input, 3)
		view := deadlineView(t, live, before.Request.Input)
		require.Len(t, view, 4)
		require.Contains(t, view[3].Data.(llm.Message).Text, payload[0].Value, "steer=%v", steer)
		rec, err := compaction.NewClear(before.Request.Input, time.Now())
		require.NoError(t, err)
		rec.ClearedResults = []string{"cli"}
		for _, b := range []contextbuilder.Builder{live, replay} {
			b.Commit()
			b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "private desktop output"}}, false)
			built, err := b.Build()
			require.NoError(t, err)
			view, err := compaction.Apply(built.Request.Input, rec)
			require.NoError(t, err)
			require.Len(t, view, 1)
		}
	}
}

func TestToolProgressPreservesLateResult(t *testing.T) {
	t.Parallel()
	builder := contextbuilder.NewBuilder()
	h := newToolHistory()
	response := func(id string) llm.Response {
		return llm.Response{Output: []llm.Item{{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: id, Name: "Bash"}}}}
	}
	result := func(id, text string) {
		builder.AddToolResult(id, []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}}, false)
		builder.Commit()
	}

	h.record("s", sessionstore.Item{Sequence: 1, Data: sessionstore.ModelResponse{TurnID: "start", Response: response("slow")}})
	h.record("s", sessionstore.Item{Sequence: 2, Data: sessionstore.ToolCallStatus{
		TurnID: "start", CallID: "slow", Status: tool.CallStatus{WaitingFor: []operation.ID{"job"}},
		Operations: []operation.Operation{{ID: "job", Status: operation.StatusAwaiting}},
	}})
	builder.AddModelResponse(response("slow"))
	builder.AddToolResult("slow", nil, true)
	result("slow", progressPayload+"\nOutput so far:\n"+strings.Repeat("x", 4096))
	for _, id := range []string{"ordinary", "newest"} {
		builder.AddModelResponse(response(id))
		result(id, strings.Repeat("y", 4096))
	}
	progress, err := builder.Build()
	require.NoError(t, err)
	h.record("s", sessionstore.Item{Sequence: 3, Data: session.Turn{ID: "progress"}})
	pending := h.boundary()
	require.Equal(t, []string{"slow"}, pending.outstanding())

	// A pre-compaction hook can delay the job until another request has
	// already seen the terminal result. The original request still has
	// only progress, so even an exact copy of progress in stdout is safe.
	result("slow", progressPayload)
	h.record("s", sessionstore.Item{Sequence: 4, Data: shellStatus(t, "start", "slow", progressPayload)})
	completed, err := builder.Build()
	require.NoError(t, err)
	h.record("s", sessionstore.Item{Sequence: 5, Data: session.Turn{ID: "done"}})
	assert.Empty(t, h.receipts(progress.Request.Input, pending))
	assert.Empty(t, h.boundary().outstanding())
	got := h.receipts(completed.Request.Input, h.boundary())
	require.Len(t, got, 1)
	assert.Equal(t, len(completed.Request.Input)-1, got[0].Result)
	assert.Equal(t, new(2), got[0].Exit)

	for _, shape := range []compaction.ElideShape{compaction.ShapeStub, compaction.ShapeDelete} {
		c := compactor{
			history: h, next: &switcher{model: "gpt-6.2-astra"}, window: 100_000,
			settings: compaction.Settings{Percent: 90, Elision: compaction.Elision{AfterCalls: 1, Shape: shape}},
			log:      compaction.OpenLog(t.TempDir(), "s"),
		}
		rec, err := c.compact(t.Context(), progress.Request, llm.RequestOptions{}, compactionAsk{
			trigger: compaction.TriggerAuto, boundary: pending,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"ordinary"}, rec.Hidden(), shape)
		after, err := compaction.Apply(completed.Request.Input, rec)
		require.NoError(t, err)
		assert.Contains(t, after, factResult("slow", progressPayload), shape)
	}
}

func TestOverlappingCallIDsNeverAnchorToProgress(t *testing.T) {
	t.Parallel()
	h := newToolHistory()
	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "same", Name: "Bash"}}
	var seq sessionstore.Sequence
	record := func(data any) {
		seq++
		h.record("s", sessionstore.Item{Sequence: seq, Data: data})
	}
	start := func(id session.TurnID) {
		record(sessionstore.ModelResponse{TurnID: id, Response: llm.Response{Output: []llm.Item{call}}})
	}
	finish := func(id session.TurnID) {
		status := shellStatus(t, id, "same", "failed")
		status.Operations[0].ID = operation.ID(id)
		status.Status.WaitingFor[0] = operation.ID(id)
		record(status)
	}
	start("slow")
	start("other")
	finish("other")
	input := []llm.Item{{}, call, factResult("same", progressPayload), call, factResult("same", "other")}
	finish("slow")
	input = append(input, factResult("same", "late"))
	assert.Empty(t, h.receipts(input, h.atTurn()), "neither overlapping result has a turn ID on the wire")
	start("again")
	finish("again")
	input = append(input, call, factResult("same", "again"))
	got := h.receipts(input, h.atTurn())
	require.Len(t, got, 1)
	assert.Equal(t, "again", got[0].JobID)
	assert.Equal(t, 7, got[0].Result)
}

func TestToolHistoryRequiresExplicitShellExit(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"", `"ExitCode":null,`, `"ExitCode":0,"ExitCode":1,`, `"ExitCode":"0",`, `"exitcode":0,`, `"ExitCode":0,`} {
		op := shellStatus(t, "turn", "call", "ok").Operations[0]
		op.State = []byte(`{"Input":{"Command":"build","Directory":"/work"},"Result":{` + field + `"Out":"ok"}}`)
		h := newToolHistory()
		h.completed(toolStart{}, op)
		if field == `"ExitCode":0,` {
			require.Len(t, h.events, 1)
			require.Equal(t, 0, *h.events[0].Exit)
		} else {
			assert.Empty(t, h.events, "invalid exit field %q", field)
		}
	}
}
