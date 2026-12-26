package embedded

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
	"github.com/viktordanov/uah-core/harness/tool"
	"github.com/viktordanov/uah-core/harness/tool/bash"

	"github.com/viktordanov/uah/internal/compaction"
)

func forkStatus(turnID session.TurnID, id string, op operation.ID) sessionstore.ToolCallStatus {
	return sessionstore.ToolCallStatus{
		TurnID: turnID, CallID: id, Status: tool.CallStatus{WaitingFor: []operation.ID{op}},
		Operations: []operation.Operation{{
			ID: op, Type: operation.TypeShell, Version: operation.VersionShell,
			Status: operation.StatusReady, State: []byte(`{}`), MaxOutputLength: 1024,
		}},
	}
}

func TestCheckpointForkClearLookalike(t *testing.T) {
	t.Parallel()
	for _, text := range []string{contextbuilder.ToolCallRunningPayload, progressPayload + "\nprivate"} {
		t.Run(text[:5], func(t *testing.T) { testForkLookalike(t, text) })
	}
}

func testForkLookalike(t *testing.T, private string) {
	t.Helper()
	src := replaySource{tools: tool.NewRegistry(tool.StaticTranslators{Bash: bash.New(bash.Config{})}, tool.BashName)}
	done := forkStatus("one", "cli", "op")
	done.Operations[0].Status = operation.StatusCompleted
	data, err := json.Marshal(operation.ShellState{Result: &operation.ShellResult{Out: private, OutSize: int64(len(private))}})
	require.NoError(t, err)
	done.Operations[0].State = data
	items := []sessionstore.Item{
		input(t, "a", "secret"), turn("one"), response("one", "cli"),
		{Kind: sessionstore.ItemToolCallStatus, Data: done},
	}
	parent, err := src.reconstruct(t.Context(), append(slices.Clone(items), turn("two")))
	require.NoError(t, err)
	require.Contains(t, parent.Input, factResult("cli", private))
	rec, err := compaction.NewClear(append([]llm.Item{{}}, parent.Input...), time.Now())
	require.NoError(t, err)
	items = append(items, input(t, "b", "later"), turn("two"), response("two", "other"),
		sessionstore.Item{Kind: sessionstore.ItemToolCallStatus, Data: forkStatus("two", "other", "other")})
	view := forkClearView(t, src, items, rec)
	require.NotContains(t, fmt.Sprint(view), private)

	// The older call finishes while a newer placeholder with the same
	// ID is staged. It removes that placeholder from the parent, but a
	// fork inserts a cancellation ahead of the old terminal output.
	items = []sessionstore.Item{
		input(t, "a", "secret"), turn("one"), response("one", "cli"),
		{Kind: sessionstore.ItemToolCallStatus, Data: forkStatus("one", "cli", "op")},
		turn("two"), response("two", "cli"),
		{Kind: sessionstore.ItemToolCallStatus, Data: forkStatus("two", "cli", "other")},
		{Kind: sessionstore.ItemToolCallStatus, Data: done},
	}
	items = append(items, turn("three"), response("three"))
	parent, err = src.reconstruct(t.Context(), append(slices.Clone(items), turn("four")))
	require.NoError(t, err)
	rec, err = compaction.NewClear(append([]llm.Item{{}}, parent.Input...), time.Now())
	require.NoError(t, err)
	rec.ClearedResults = newToolHistory().clearedDesktopCalls(parent.Input, true)
	require.Equal(t, []string{"cli"}, rec.ClearedResults)
	view = forkClearView(t, src, items, rec)
	require.NotContains(t, fmt.Sprint(view), private)
	require.Contains(t, view, factResult("cli", "new result"))
}

func TestCheckpointForkClearAdvisorLookalike(t *testing.T) {
	t.Parallel()
	src := replaySource{tools: withAdvisor(tool.NewRegistry(tool.StaticTranslators{Bash: bash.New(bash.Config{})}, tool.BashName), advisorTranslator{offered: true}, 3)}
	const private = "Still running after 5 seconds. The call continues in the background, and its result arrives in a later turn.\nprivate advisor"
	spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{Type: advisorPlanType, Version: advisorPlanVersion, Data: []byte(`{"call_id":"adv"}`)})
	require.NoError(t, err)
	op := operation.Operation{ID: "advisor", State: spec.State, Type: spec.Type, Version: spec.Version, Status: operation.StatusCompleted, MaxOutputLength: spec.MaxOutputLength}
	state, err := operation.DecodeRemoteJobState(op)
	require.NoError(t, err)
	state.TerminalResult = private
	op.State, err = json.Marshal(state)
	require.NoError(t, err)
	done := sessionstore.ToolCallStatus{CallID: "adv", TurnID: "one", Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}}, Operations: []operation.Operation{op}}
	items := []sessionstore.Item{input(t, "a", "secret"), turn("one"), {Kind: sessionstore.ItemModelResponse, Data: sessionstore.ModelResponse{
		TurnID: "one", Response: llm.Response{Output: []llm.Item{advisorCall("adv", toolAdvisor)}},
	}}, {Kind: sessionstore.ItemToolCallStatus, Data: done}}
	parent, err := src.reconstruct(t.Context(), append(slices.Clone(items), turn("two")))
	require.NoError(t, err)
	require.Contains(t, parent.Input, factResult("adv", private))
	rec, err := compaction.NewClear(append([]llm.Item{{}}, parent.Input...), time.Now())
	require.NoError(t, err)
	// Before structural marks, a deadline-like advisor reply was
	// excluded from StableShape even though the full hash covered it.
	legacy := rec
	legacy.MarkedProgress = false
	legacy.StableCovered = len(parent.Input) - 1
	legacy.StableShape, err = compaction.Shape(parent.Input[:legacy.StableCovered])
	require.NoError(t, err)
	c := compactor{record: &legacy}
	restored := c.apply(append([]llm.Item{{}}, parent.Input...))
	require.NoError(t, c.clearErr)
	require.Equal(t, []llm.Item{{}}, restored)

	items = append(items, input(t, "b", "later"), turn("two"), response("two", "other"),
		sessionstore.Item{Kind: sessionstore.ItemToolCallStatus, Data: forkStatus("two", "other", "other")})
	view := forkClearView(t, src, items, rec)
	require.NotContains(t, fmt.Sprint(view), "private advisor")
	require.Equal(t, view, forkClearView(t, src, items, legacy))
}

func TestCheckpointForkClearSupersedesLegacy(t *testing.T) {
	t.Parallel()
	src := replaySource{tools: tool.NewRegistry(tool.StaticTranslators{Bash: bash.New(bash.Config{})}, tool.BashName)}
	items := []sessionstore.Item{
		input(t, "a", "secret"), turn("one"), response("one", "before", "cli"),
		{Kind: sessionstore.ItemToolCallStatus, Data: shellStatus(t, "one", "before", "private")},
		{Kind: sessionstore.ItemToolCallStatus, Data: forkStatus("one", "cli", "other")},
		turn("two"),
	}
	old, err := src.reconstruct(t.Context(), items)
	require.NoError(t, err)
	legacy, err := compaction.NewClear(append([]llm.Item{{}}, old.Input...), time.Now())
	require.NoError(t, err)
	legacy.MarkedProgress = false
	legacy.ClearedResults = newToolHistory().clearedDesktopCalls(old.Input, true)
	require.Equal(t, []string{"cli"}, legacy.ClearedResults)
	done := forkStatus("one", "cli", "other")
	done.Operations[0].Status = operation.StatusCompleted
	done.Operations[0].State = shellStatus(t, "one", "cli", "old").Operations[0].State
	items = append(items, response("two"), sessionstore.Item{Kind: sessionstore.ItemToolCallStatus, Data: done}, turn("three"))
	current, err := src.reconstruct(t.Context(), items)
	require.NoError(t, err)
	clear, err := compaction.NewClear(append([]llm.Item{{}}, current.Input...), time.Now())
	require.NoError(t, err)
	items = append(items, response("three", "live"), sessionstore.Item{Kind: sessionstore.ItemToolCallStatus, Data: forkStatus("three", "live", "live")})
	dir := t.TempDir()
	require.NoError(t, createFork(t.Context(), forkHistory{items: items, records: []compaction.Record{legacy, clear}}, dir, "parent", "child"))
	store, err := localfile.New(dir)
	require.NoError(t, err)
	child, err := allItems(t.Context(), store, "child")
	require.NoError(t, err)
	restored, err := src.reconstruct(t.Context(), append(child, turn("next")))
	require.NoError(t, err)
	last, _, err := compaction.OpenLog(dir, "child").Last()
	require.NoError(t, err)
	require.NotNil(t, last)
	view, err := compaction.Apply(append([]llm.Item{{}}, restored.Input...), *last)
	require.NoError(t, err)
	require.NotContains(t, fmt.Sprint(view), "private")
	require.Contains(t, fmt.Sprint(view), "live")
}

func TestCheckpointForkClearOverlap(t *testing.T) {
	t.Parallel()
	src := replaySource{tools: tool.NewRegistry(tool.StaticTranslators{Bash: bash.New(bash.Config{})}, tool.BashName)}
	for _, late := range []bool{false, true} {
		items := []sessionstore.Item{
			input(t, "a", "old"), turn("one"), response("one", "cli"),
			{Kind: sessionstore.ItemToolCallStatus, Data: forkStatus("one", "cli", "op")},
			turn("two"), response("two", "cli"),
		}
		done := sessionstore.Item{Kind: sessionstore.ItemToolCallStatus, Data: sessionstore.ToolCallStatus{
			TurnID: "two", CallID: "cli", Status: tool.CallStatus{Error: "done"},
		}}
		if late {
			items = append(items, sessionstore.Item{Kind: sessionstore.ItemToolCallStatus, Data: forkStatus("two", "cli", "other")})
		} else {
			items = append(items, done)
		}
		parent, err := src.reconstruct(t.Context(), append(slices.Clone(items), turn("three")))
		require.NoError(t, err)
		rec, err := compaction.NewClear(append([]llm.Item{{}}, parent.Input...), time.Now())
		require.NoError(t, err)
		rec.ClearedResults = []string{"cli"}
		if late {
			rec.ClearedResults = append(rec.ClearedResults, "cli")
			finished := forkStatus("two", "cli", "other")
			finished.Operations[0].Status = operation.StatusCanceled
			items = append(items, turn("three"), sessionstore.Item{Kind: sessionstore.ItemToolCallStatus, Data: finished})
		}
		view := forkClearView(t, src, items, rec)
		require.Contains(t, view, factResult("cli", "new result"))
	}
}

func TestCheckpointForkCancelsClearedScript(t *testing.T) {
	t.Parallel()
	src := replaySource{tools: tool.NewRegistry(tool.StaticTranslators{Bash: bash.New(bash.Config{})}, tool.BashName)}
	held := forkStatus("one", "cli", "op")
	done := sessionstore.ToolCallStatus{TurnID: "earlier", CallID: "cli", Status: tool.CallStatus{Error: "done"}}
	items := []sessionstore.Item{
		input(t, "a", "old"), turn("earlier"), response("earlier", "cli"),
		{Kind: sessionstore.ItemToolCallStatus, Data: done},
		turn("one"), response("one", "cli"),
		{Kind: sessionstore.ItemToolCallStatus, Data: held},
		input(t, "b", "steer"), turn("two"), response("two"),
	}
	parent, err := src.reconstruct(t.Context(), append(slices.Clone(items), turn("three")))
	require.NoError(t, err)
	live := append([]llm.Item{{}}, parent.Input...)
	require.Contains(t, live, compaction.MarkProgress(factResult("cli", contextbuilder.ToolCallRunningPayload)))
	for _, deadline := range []bool{false, true} {
		if deadline {
			live = append(live, compaction.MarkProgress(factResult("cli", "Still running after 5 seconds. The call continues in the background, and its result arrives in a later turn.")))
		}
		rec, err := compaction.NewClear(live, time.Now())
		require.NoError(t, err)
		rec.ClearedResults = []string{"cli"}
		view := forkClearView(t, src, items, rec)
		assert.Len(t, view, 4)
		assert.Contains(t, view, factResult("cli", "new result"))
	}
}

func forkClearView(t *testing.T, src replaySource, items []sessionstore.Item, rec compaction.Record) []llm.Item {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, createFork(t.Context(), forkHistory{items: items, records: []compaction.Record{rec}}, dir, "parent", "child"))
	store, err := localfile.New(dir)
	require.NoError(t, err)
	child, err := allItems(t.Context(), store, "child")
	require.NoError(t, err)
	replayed, err := src.reconstruct(t.Context(), append(child, input(t, "c", "fresh"), turn("next")))
	require.NoError(t, err)
	records, _, err := compaction.OpenLog(dir, "child").Records()
	require.NoError(t, err)
	require.Len(t, records, 1)
	fresh := factResult("cli", "new result")
	req := append([]llm.Item{{}}, replayed.Input...)
	c := compactor{record: &records[0]}
	view := c.apply(append(req, llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "cli", Name: "Bash"}}, fresh))
	require.NoError(t, c.clearErr)
	require.NoError(t, createFork(t.Context(), forkHistory{items: child, records: records}, dir, "child", "grandchild"))
	grandchild, err := allItems(t.Context(), store, "grandchild")
	require.NoError(t, err)
	again, err := src.reconstruct(t.Context(), append(grandchild, input(t, "c", "fresh"), turn("next")))
	require.NoError(t, err)
	inherited, _, err := compaction.OpenLog(dir, "grandchild").Records()
	require.NoError(t, err)
	require.Len(t, inherited, 1)
	g := compactor{record: &inherited[0]}
	require.Equal(t, view, g.apply(append(append([]llm.Item{{}}, again.Input...), llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "cli", Name: "Bash"}}, fresh)))

	return view
}

// replayEach is the fork's replay before it wrote in one go: one Append
// through the store per item, and a SaveOperation with the last status of
// each operation its first status started.
func replayEach(t *testing.T, store sessionstore.Store, id session.ID, items []sessionstore.Item) {
	t.Helper()
	last, saved := lastOperations(items), map[operation.ID]bool{}
	var prev session.TurnID
	for _, item := range items {
		var err error
		switch d := item.Data.(type) {
		case inbox.Input:
			err = store.AppendInput(t.Context(), id, d)
		case session.Turn:
			d.PreviousTurnID, prev = prev, d.ID
			err = store.AppendTurn(t.Context(), id, d)
		case sessionstore.ModelResponse:
			err = store.AppendModelResponse(t.Context(), id, d)
		case sessionstore.ToolCallStatus:
			d.Operations = slices.Clone(d.Operations)
			for i, op := range d.Operations {
				if !finalOperation(last[op.ID].Status) {
					d.Operations[i].Status = operation.StatusCanceled
				}
			}
			err = store.AppendToolCallStatus(t.Context(), id, d)
			for _, op := range d.Operations {
				if l := last[op.ID]; err == nil && !saved[op.ID] && finalOperation(l.Status) && l.Status != op.Status {
					op.Status, op.State = l.Status, nil
					err = store.SaveOperation(t.Context(), id, op)
				}
				saved[op.ID] = true
			}
		default:
			continue
		}
		require.NoError(t, err)
	}
}

// TestReplay_AsAppendedOneByOne: a fork written in one go reads back as the
// one-append-per-item replay did, on a recorded session cut at its end, at
// a turn, and in the middle of a tool call (whose operation is canceled):
// the same items apart from when they were recorded, and the same resume
// state, with no operation to resume: the child's run starts none of the
// parent's work again.
func TestReplay_AsAppendedOneByOne(t *testing.T) {
	t.Parallel()
	const parent = "a5ad5bba-0726-41cd-bf5d-1d5d4f7b12c6"
	dir := t.TempDir()
	b, err := os.ReadFile(filepath.Join("..", "..", "compaction", "evalrun", "testdata", "sessions", parent+".session.jsonl"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, parent+".session.jsonl"), b, 0o600))
	store, err := localfile.New(dir)
	require.NoError(t, err)
	items, err := allItems(t.Context(), store, parent)
	require.NoError(t, err)

	midTool := slices.IndexFunc(items, func(it sessionstore.Item) bool {
		s, ok := it.Data.(sessionstore.ToolCallStatus)

		return ok && len(s.Operations) > 0 && !finalOperation(s.Operations[0].Status)
	}) + 1
	atTurn := slices.IndexFunc(items[len(items)/2:], func(it sessionstore.Item) bool { return it.Kind == sessionstore.ItemTurn }) + len(items)/2
	require.Positive(t, midTool)
	require.Less(t, atTurn, len(items))
	for n, cut := range []int{len(items), atTurn, midTool} {
		before, after := session.ID(fmt.Sprint("before-", n)), session.ID(fmt.Sprint("after-", n))
		for _, id := range []session.ID{before, after} {
			_, err := store.Create(t.Context(), id)
			require.NoError(t, err)
		}
		replayEach(t, store, before, items[:cut])
		require.NoError(t, replay(t.Context(), filepath.Join(dir, string(after)+".session.jsonl"), items[:cut]))

		fresh, err := localfile.New(dir) // no cached write state
		require.NoError(t, err)
		want, got := readBack(t, fresh, before), readBack(t, fresh, after)
		assert.Equal(t, want, got)
		assert.Len(t, got.items, cut)
		assert.Empty(t, got.resume.Operations, "no operation runs again")
		if cut == midTool {
			s, _ := got.items[cut-1].Data.(sessionstore.ToolCallStatus)
			require.NotEmpty(t, s.Operations)
			assert.Equal(t, operation.StatusCanceled, s.Operations[0].Status, "the open operation")
		}
	}
}

type readState struct {
	items  []sessionstore.Item
	resume sessionstore.ResumeState
}

// readBack is the session's items without their recording times and its
// resume state without its ID and creation time.
func readBack(t *testing.T, store sessionstore.Store, id session.ID) readState {
	t.Helper()
	items, err := allItems(t.Context(), store, id)
	require.NoError(t, err)
	for i := range items {
		items[i].RecordedAt = time.Time{}
	}
	resume, err := store.Resume(t.Context(), id)
	require.NoError(t, err)
	resume.Snapshot = sessionstore.Snapshot{}

	return readState{items: items, resume: resume}
}
