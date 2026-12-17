package session_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"
	uagent "github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/session"
)

// afterTool starts a run whose model is responding and sends a message
// after its tool call (enter while the agent works).
func afterTool(t *testing.T, h *harness) (*fakeRun, core.UserInput) {
	t.Helper()
	_, err := h.s.Submit("work")
	require.NoError(t, err)
	run := h.nextRun()
	run.sink(core.TurnStarted{At: time.Now(), Turn: 1})
	h.until(isType[core.TurnStarted])
	in, err := h.s.Send("look here", session.SendAfterTool)
	require.NoError(t, err)
	q := h.until(func(e core.Event) bool { q, ok := e.(session.InputQueued); return ok && q.Input.ID == in.ID })
	assert.True(t, q.(session.InputQueued).AfterTool, "the TUI labels it")

	return run, in
}

func TestSession_RepeatedDesktopRefusalDuringBash(t *testing.T) {
	for _, id := range []string{"desktop", "bash", "superseded", "during-inference"} {
		t.Run(id, func(t *testing.T) {
			h := newHarness(t, fakeCaps{LiveInput: true})
			run, in := afterTool(t, h)
			decoder := uagent.NewDecoder()
			emit := func(line string) int {
				events := decoder.Decode([]byte(line))
				for _, e := range events {
					run.sink(e)
				}
				return len(events)
			}
			emit(`{"Kind":"model_response","Data":{"Response":{"Output":[{"Type":"tool_call","Data":{"CallID":"bash","Name":"Bash"}}]}}}`)
			emit(`{"Kind":"tool_call_status","Data":{"CallID":"bash","Operations":[{"ID":"op","Type":"shell","Status":"ready"}]}}`)
			h.until(isType[core.ToolStarted])
			var sibling string
			if id == "superseded" {
				sibling = `{"Type":"tool_call","Data":{"CallID":"superseded","Name":"Bash"}},`
			}
			const done = `{"Kind":"tool_call_status","Data":{"CallID":"bash","Operations":[{"ID":"op","Type":"shell","Status":"completed"}]}}`
			for i := range 2 {
				emit(`{"Kind":"turn","Data":{}}`)
				if i == 1 && id == "during-inference" {
					emit(done)
				}
				emit(`{"Kind":"model_response","Data":{"Response":{"Output":[` + sibling + `{"Type":"tool_call","Data":{"CallID":"` + id + `","Name":"computer_use"}}]}}}`)
				n := emit(`{"Kind":"tool_call_status","Data":{"CallID":"` + id + `","Status":{"Error":"No desktop action was sent."}}}`)
				require.Equal(t, 1-i, n, "the decoder reports only the first refusal")
			}
			h.until(isType[core.ToolFinished])
			h.until(isType[core.ToolCalled])
			if id == "bash" {
				emit(`{"Kind":"turn","Data":{}}`)
				emit(`{"Kind":"model_response","Data":{"Response":{"Output":[{"Type":"tool_call","Data":{"CallID":"bash","Name":"Bash"}}]}}}`)
				n := emit(`{"Kind":"tool_call_status","Data":{"CallID":"bash","Status":{"Error":"invalid arguments"}}}`)
				require.Zero(t, n, "the earlier desktop refusal suppresses this failure too")
				emit(`{"Kind":"turn","Data":{}}`)
				emit(`{"Kind":"model_response","Data":{"Response":{}}}`)
				h.until(isType[core.ToolCalled])
				h.until(isType[core.ModelResponded])
			}
			require.Empty(t, run.sent, "wait for Bash and the steered response")
			if id == "during-inference" {
				emit(`{"Kind":"turn","Data":{"ID":"next"}}`)
			} else {
				emit(done)
			}
			h.until(isType[session.InputDelivered])
			require.Equal(t, []string{in.ID}, ids(run.sent))
			run.finish(core.StatusOK)
			h.until(isType[session.Idle])
		})
	}
}

func TestSession_SendAfterTool(t *testing.T) {
	t.Run("desktop hook before dispatch", func(t *testing.T) {
		h := newHarness(t, fakeCaps{LiveInput: true})
		_, err := h.s.Submit("work")
		require.NoError(t, err)
		run := h.nextRun()
		run.sink(core.ToolCalled{CallID: "d", Name: "computer_use"})
		h.until(isType[core.ToolCalled])
		in, err := h.s.Send("look here", session.SendAfterTool)
		require.NoError(t, err)
		require.Empty(t, run.sent)
		run.sink(core.ToolStarted{CallID: "d", OpID: "op", OpType: "remote_job", Name: "computer_use"})
		run.sink(core.ToolFinished{CallID: "d", OpID: "op", Name: "computer_use"})
		h.until(isType[session.InputDelivered])
		require.Equal(t, []string{in.ID}, ids(run.sent))
		run.finish(core.StatusOK)
		h.until(isType[session.Idle])
	})

	t.Run("desktop finishes during a steer with a repeated refusal", func(t *testing.T) {
		h := newHarness(t, fakeCaps{LiveInput: true})
		_, err := h.s.Submit("work")
		require.NoError(t, err)
		run := h.nextRun()
		run.sink(core.ToolCalled{CallID: "c", Name: "computer_use"})
		run.sink(core.ToolStarted{CallID: "c", OpID: "desktop", Name: "computer_use"})
		run.sink(core.ToolCalled{CallID: "c", Name: "Bash"})
		run.sink(core.ToolFinished{CallID: "c", Name: "Bash", Detail: "refused"})
		h.until(isType[core.ToolFinished])
		queued, err := h.s.Send("during desktop", session.SendAfterTool)
		require.NoError(t, err)
		run.sink(core.TurnStarted{Turn: 2})
		run.sink(core.ToolFinished{CallID: "c", OpID: "desktop", Name: "computer_use"})
		run.sink(core.ModelResponded{Turn: 2})
		run.sink(core.ToolCalled{CallID: "c", Name: "Bash"}) // no second finish
		run.sink(core.TurnStarted{Turn: 3})
		h.until(isType[session.InputDelivered])
		require.Equal(t, []string{queued.ID}, ids(run.sent))
		run.sink(core.ModelResponded{Turn: 3})
		run.sink(core.ToolCalled{CallID: "fresh", Name: "computer_use"})
		run.sink(core.ToolStarted{CallID: "fresh", OpID: "next", Name: "computer_use"})
		h.until(func(e core.Event) bool { v, ok := e.(core.ToolStarted); return ok && v.OpID == "next" })
		in, err := h.s.Send("look here", session.SendAfterTool)
		require.NoError(t, err)
		require.Equal(t, []string{queued.ID}, ids(run.sent))
		run.sink(core.ToolFinished{CallID: "fresh", OpID: "next", Name: "computer_use"})
		h.until(func(e core.Event) bool { d, ok := e.(session.InputDelivered); return ok && d.ID == in.ID })
		require.Equal(t, []string{queued.ID, in.ID}, ids(run.sent))
		run.finish(core.StatusOK)
		h.until(isType[session.Idle])
	})

	for _, outcome := range []string{"dispatched", "declined", "run ends"} {
		t.Run("desktop "+outcome, func(t *testing.T) {
			h := newHarness(t, fakeCaps{LiveInput: true})
			_, err := h.s.Submit("work")
			require.NoError(t, err)
			run := h.nextRun()
			run.sink(core.ToolCalled{CallID: "c", Name: "computer_use"})
			run.sink(core.ToolStarted{CallID: "c", OpID: "desktop", Name: "computer_use"})
			if outcome == "dispatched" {
				run.opts.DesktopDispatched("desktop", `{"action":"list_apps"}`)
			}
			h.until(isType[core.ToolStarted])
			in, err := h.s.Send("look here", session.SendAfterTool)
			require.NoError(t, err)
			// A refused steer can reuse the ID while the desktop action is open.
			run.sink(core.ToolCalled{CallID: "c", Name: "Bash"})
			run.sink(core.ToolFinished{CallID: "c", Name: "Bash", Detail: "refused"})
			h.until(isType[core.ToolFinished])
			// The decoder emits another ToolCalled but deduplicates
			// translation failures by ID, even across steers.
			run.sink(core.ToolCalled{CallID: "c", Name: "Bash"})
			h.until(isType[core.ToolCalled])
			require.Empty(t, run.sent, "only the desktop completion should release the queue")
			if outcome == "run ends" {
				run.finish(core.StatusOK)
				run = h.nextRun()
				assert.Equal(t, []string{in.ID}, ids(run.req.Messages))
			} else {
				run.sink(core.ToolFinished{CallID: "c", OpID: "desktop", Name: "computer_use", OK: outcome == "dispatched"})
				h.until(func(e core.Event) bool { d, ok := e.(session.InputDelivered); return ok && d.ID == in.ID })
				assert.Equal(t, []string{in.ID}, ids(run.sent))
			}
			run.finish(core.StatusOK)
			h.until(isType[session.Idle])
		})
	}

	t.Run("held through the response and its tool call, then steered", func(t *testing.T) {
		h := newHarness(t, fakeCaps{LiveInput: true})
		run, in := afterTool(t, h)
		run.sink(core.ModelResponded{At: time.Now(), Turn: 1})
		run.sink(core.ToolCalled{At: time.Now(), CallID: "c1", Name: "shell"})
		h.until(isType[core.ToolCalled])
		assert.Empty(t, run.sent, "the response and its tool call are not cut off")

		run.sink(core.ToolFinished{At: time.Now(), CallID: "c1", Name: "shell", OK: true})
		h.until(func(e core.Event) bool { d, ok := e.(session.InputDelivered); return ok && d.ID == in.ID })
		assert.Equal(t, []string{in.ID}, ids(run.sent), "it rides the next model request")
		run.finish(core.StatusOK)
		h.until(isType[session.Idle])
	})

	t.Run("the run ends first: it goes out with the next run", func(t *testing.T) {
		h := newHarness(t, fakeCaps{LiveInput: true})
		run, in := afterTool(t, h)
		run.sink(core.ModelResponded{At: time.Now(), Turn: 1})
		run.finish(core.StatusOK)
		next := h.nextRun()

		assert.Empty(t, run.sent)
		assert.Equal(t, []string{in.ID}, ids(next.req.Messages))
		next.finish(core.StatusOK)
		h.until(isType[session.Idle])
	})

	t.Run("withdrawn while held", func(t *testing.T) {
		h := newHarness(t, fakeCaps{LiveInput: true})
		run, in := afterTool(t, h)
		ok, err := h.s.Withdraw(in.ID)
		require.NoError(t, err)
		assert.True(t, ok)
		run.sink(core.ModelResponded{At: time.Now(), Turn: 1})
		run.finish(core.StatusOK)
		h.until(isType[session.Idle])
		assert.Empty(t, run.sent)
	})

	t.Run("no model response under way: sent now", func(t *testing.T) {
		h := newHarness(t, fakeCaps{LiveInput: true})
		_, err := h.s.Submit("work")
		require.NoError(t, err)
		run := h.nextRun()
		in, err := h.s.Send("look here", session.SendAfterTool)
		require.NoError(t, err)
		h.until(func(e core.Event) bool { d, ok := e.(session.InputDelivered); return ok && d.ID == in.ID })
		run.finish(core.StatusOK)
		h.until(isType[session.Idle])
	})
}
