package embedded

import (
	"encoding/json/v2"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/contextusage"
)

func input(t *testing.T, id, text string) sessionstore.Item {
	t.Helper()
	payload, err := json.Marshal(text)
	require.NoError(t, err)

	return sessionstore.Item{Kind: sessionstore.ItemInput, Data: inbox.Input{ID: inbox.ID(id), Kind: inbox.InputExternal, Payload: payload}}
}

func turn(id string) sessionstore.Item {
	return sessionstore.Item{Kind: sessionstore.ItemTurn, Data: session.Turn{ID: session.TurnID(id)}}
}

func response(turnID string, calls ...string) sessionstore.Item {
	out := []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleAssistant, Text: "ok"}}}
	for _, c := range calls {
		out = append(out, llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: c, Name: "Bash"}})
	}

	return sessionstore.Item{Kind: sessionstore.ItemModelResponse, Data: sessionstore.ModelResponse{TurnID: session.TurnID(turnID), Response: llm.Response{Output: out}}}
}

func status(turnID, call string) sessionstore.Item {
	return sessionstore.Item{Kind: sessionstore.ItemToolCallStatus, Data: sessionstore.ToolCallStatus{TurnID: session.TurnID(turnID), CallID: call}}
}

func TestRewindPoint_TakesTheInputsThatWentWithTheMessage(t *testing.T) {
	t.Parallel()

	items := []sessionstore.Item{
		input(t, "m1", "first"), turn("t1"), response("t1", "c1"), status("t1", "c1"), turn("t2"), response("t2"),
		input(t, "note", "a note"), input(t, "q1", "queued"), input(t, "m2", "second"), turn("t3"), response("t3"),
	}
	from, held, err := rewindPoint(items, "m2")
	require.NoError(t, err)
	assert.Equal(t, 6, from, "the batch starts at the note")
	assert.Equal(t, []core.UserInput{{ID: "note", Text: "a note"}, {ID: "q1", Text: "queued"}}, held)

	from, held, err = rewindPoint(items, "m1")
	require.NoError(t, err)
	assert.Zero(t, from)
	assert.Empty(t, held)
}

func TestRewindPoint_KeepsTheDeveloperMessage(t *testing.T) {
	t.Parallel()

	prepared := input(t, "ctx", "<context_preparation>\n</context_preparation>")
	in := prepared.Data.(inbox.Input)
	in.Kind = inbox.InputDeveloper
	prepared.Data = in
	items := []sessionstore.Item{prepared, input(t, "m1", "first"), turn("t1"), response("t1")}

	from, held, err := rewindPoint(items, "m1")
	require.NoError(t, err)
	assert.Equal(t, 1, from, "the prepared context stays")
	assert.Empty(t, held)
}

func TestRewindPoint_TakesOnlyTaggedTaskUpdates(t *testing.T) {
	t.Parallel()

	dev := func(id, text string) sessionstore.Item {
		it := input(t, id, text)
		in := it.Data.(inbox.Input)
		in.Kind = inbox.InputDeveloper
		it.Data = in

		return it
	}
	scope := contextprep.Update(contextprep.DirectoryPrefix+"api", "api rules")
	check := contextprep.InstructionCheck(nil)
	for _, keep := range []sessionstore.Item{
		dev(preparedID+"base", contextprep.Open+"\nbase\n"+contextprep.Close),
		dev("fork", compaction.ForkNotePrefix+" scratch"),
		dev("ordinary", scope),
		dev(preparedID+"project", contextprep.Update(contextprep.InstructionsTopic, "root")),
		dev(preparedID+"mode", contextprep.Update(contextprep.SandboxTopic, "read-only")),
	} {
		items := []sessionstore.Item{keep, dev(preparedID+"api", scope), dev(preparedID+"check", check), input(t, "held", "queued"), input(t, "task", "second")}
		from, held, err := rewindPoint(items, "task")
		require.NoError(t, err)
		assert.Equal(t, 1, from)
		assert.Equal(t, []core.UserInput{{ID: "held", Text: "queued"}}, held)
	}
}

func TestRewindPoint_TrimsCachedRules(t *testing.T) {
	t.Parallel()

	rule := contextMessage(contextprep.Update(contextprep.DirectoryPrefix+"api", "api rules"), "version")
	in, err := messageInput(rule)
	require.NoError(t, err)
	req := llm.Request{Input: []llm.Item{
		advisorMessage(llm.RoleDeveloper, "unrelated note"), advisorMessage(llm.RoleDeveloper, rule.Text), advisorMessage(llm.RoleUser, "check api/main.go"),
	}}
	var cache lastRequests
	rec := cache.recorder("s")
	rec.record(req, llm.Response{}, "high", remoteItem{})
	require.NoError(t, rec.close())
	cache.rewind("s", 1, "check api/main.go", 0, sessionstore.Item{Kind: sessionstore.ItemInput, Data: in}, input(t, "user", "check api/main.go"))
	req.Input = req.Input[:1]
	assert.Equal(t, contextusage.Measure(req), cache.sessions["s"].snapshot())
}

func TestPreparedContextResetAfterRewindAndFork(t *testing.T) {
	t.Parallel()

	items := []sessionstore.Item{response("before"), input(t, "user", "one"), response("later"), input(t, "another", "two")}
	for i := range items {
		items[i].Sequence = sessionstore.Sequence(i + 11)
	}
	records := []compaction.Record{{ResetContext: contextBoundary(items[0])}, {ResetContext: contextBoundary(items[2])}}
	assert.Equal(t, items[3:], afterContextReset(items, nil, records))
	cuts := compaction.Cuts{{From: 13, To: 14}}
	assert.Equal(t, items[1:], afterContextReset(items, cuts, records))
	// The fork drops hidden items and numbers its own history from one.
	items = items[:2]
	items[0].Sequence, items[1].Sequence = 1, 2
	assert.Equal(t, items[1:], afterContextReset(items, nil, records))
}

func TestRewindLegacyClear(t *testing.T) {
	t.Parallel()

	now := time.Now()
	items := []sessionstore.Item{input(t, "a", "task"), response("a"), input(t, "b", "second"), response("b")}
	for i := range items {
		items[i].Sequence = sessionstore.Sequence(i + 1)
		items[i].RecordedAt = now.Add(time.Duration(i) * time.Second)
	}
	clear := compaction.Record{Trigger: compaction.TriggerClear, Floor: 2, Covered: 2, At: items[2].RecordedAt}
	summary := compaction.Record{Trigger: compaction.TriggerManual, Floor: 2, Covered: 4, At: now.Add(5 * time.Second)}
	for _, from := range []uint64{1, 3} {
		cut := compaction.Cuts{{At: now.Add(time.Minute), From: from, To: 4}}
		got := survivingClears([]compaction.Record{clear, summary}, items, cut)
		if from == 1 {
			require.Empty(t, got)
		} else {
			require.Equal(t, []compaction.Record{clear, summary}, got)
		}
	}
}

func TestRewindKeepsSurvivingClearAcrossAbandonedRecords(t *testing.T) {
	t.Parallel()

	items := []sessionstore.Item{response("before"), response("discarded"), input(t, "baseline", "context")}
	in := items[2].Data.(inbox.Input)
	in.Kind = inbox.InputDeveloper
	items[2].Data = in
	for i := range items {
		items[i].Sequence = sessionstore.Sequence(i + 1)
	}
	cuts := compaction.Cuts{{From: 2, To: 3}}
	first := compaction.Record{Floor: 1, ClearID: "A", ResetContext: "response:before", Trigger: compaction.TriggerClear}
	second := compaction.Record{Floor: 2, ClearID: "B", ResetContext: "response:discarded"}
	baseline := compaction.Record{Floor: 2, ClearID: "C", ClearBaseline: "baseline"}
	summary := first
	summary.Trigger = compaction.TriggerManual
	summary.ClearBaseline = "baseline" // a later marker; the covered response survives
	records := survivingClears([]compaction.Record{first, second, baseline, summary}, items, cuts)
	require.Equal(t, []compaction.Record{first, summary}, records)
}

func TestRewindPoint_RefusesAMessageSentWhileAToolCallWaited(t *testing.T) {
	t.Parallel()

	items := []sessionstore.Item{
		input(t, "m1", "first"), turn("t1"), response("t1", "c1"),
		input(t, "steer", "also this"), status("t1", "c1"), turn("t2"), response("t2"),
	}
	_, _, err := rewindPoint(items, "steer")
	require.ErrorIs(t, err, errMidTool)

	_, _, err = rewindPoint(items, "missing")
	require.ErrorIs(t, err, errNotInContext)
}
