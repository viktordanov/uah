package embedded_test

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Engine.Start callers can reserve and send a batch without a Session
// to acknowledge TurnStarted. A refusal must not strand either wait.
func TestDirectAfterToolReservation(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"prepared", "unprepared"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Escalated: []string{"echo example"}}, fakellm.Reply{Text: "done"})
			cfg := preparedConfig(e)
			if _, err := cfg.Sandbox.Wrap([]string{"/bin/sh"}); err != nil {
				t.Skipf("no sandbox here: %v", err)
			}
			cfg.ContextPreparation = mode == "prepared"
			eng := embedded.New(cfg)
			defer eng.Close()
			ctx, cancel := context.WithTimeout(t.Context(), waitTimeout)
			defer cancel()
			asking, decline := make(chan struct{}), make(chan struct{})
			opts := engine.Options{Mode: approval.ModeWorkspace, Ask: func(ctx context.Context, _ approval.Prompt) approval.Answer {
				close(asking)
				select {
				case <-decline:
				case <-ctx.Done():
				}
				return approval.Decline
			}}
			run, err := eng.Start(ctx, core.Request{
				Provider: "openai", Model: "gpt-test", Workspace: e.Workspace, BaseURL: e.llm.URL, Prompt: "initial",
			}, opts, func(core.Event) {})
			require.NoError(t, err)
			select {
			case <-asking:
			case <-ctx.Done():
				t.Fatal("no approval request")
			}
			in := core.UserInput{ID: "queued", Text: "follow up"}
			note := core.UserInput{ID: "context", Role: core.RoleDeveloper, Text: "context for follow up"}
			after, ok := run.(engine.AfterToolRun)
			require.True(t, ok)
			require.False(t, after.ReserveAfterTool([]core.UserInput{in, note}))
			require.False(t, after.ReserveAfterTool([]core.UserInput{in, in}))
			require.True(t, after.ReserveAfterTool([]core.UserInput{note, in}))
			require.NoError(t, run.Send(note))
			require.NoError(t, run.Send(in))
			close(decline)
			result, err := run.Wait()
			require.NoError(t, err)
			require.Equal(t, core.StatusOK, result.Status)
			requests := e.llm.Requests()
			require.Equal(t, 2, len(requests))
			require.Equal(t, []string{"initial", "follow up"}, requests[1].UserTexts)
			require.Contains(t, requests[1].DeveloperTexts, note.Text)
		})
	}
}

// Both responses are refused at translation. The decoder only reports
// the first failure for each ID. No later tool can release this input.
func TestPreparedAfterToolRepeatedRefusal(t *testing.T) {
	t.Parallel()

	t.Run("prepared", func(t *testing.T) { repeatedRefusal(t, true) })
	t.Run("unprepared", func(t *testing.T) { repeatedRefusal(t, false) })
}

func repeatedRefusal(t *testing.T, prepared bool) {
	t.Helper()
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	calls := []fakellm.Call{
		{ID: "one", Name: "computer_use", Args: `{"action":"list_apps"}`},
		{ID: "two", Name: "computer_use", Args: `{"action":"list_apps"}`},
	}
	e := newEnv(t, fakellm.Reply{Calls: calls}, fakellm.Reply{Calls: calls, Gate: gate}, fakellm.Reply{Text: "done"})
	cfg := preparedConfig(e)
	cfg.ComputerUse = true
	cfg.ContextPreparation = prepared
	s, ev := openInteractivePrepared(t, cfg, e.settings().WithMode(approval.ModeWorkspace))
	_, err := s.Submit("initial")
	require.NoError(t, err)
	waitSeen(t, e.llm, 2)
	ev.until("second turn", func(e core.Event) bool {
		start, ok := e.(core.TurnStarted)
		return ok && start.Turn == 2
	})
	_, err = s.Send("queued", session.SendAfterTool)
	require.NoError(t, err)
	release()
	require.Equal(t, core.StatusOK, ev.finished().Status)
	req := e.llm.Requests()
	require.Equal(t, 3, len(req), "no extra provider request before the queued input")
	require.Equal(t, []string{"initial", "queued"}, req[2].UserTexts)
}

// A clear holds the next turn open until the session sees ToolFinished.
// Then hold the first of two after-tool inputs while that clear completes.
// No provider response may begin in the gap, or between the two inputs.
func TestPreparedContextAfterToolBatch(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"release", "interrupt", "withdraw first", "withdraw last", "withdraw both"} {
		t.Run(action, func(t *testing.T) {
			response := make(chan struct{})
			finish := sync.OnceFunc(func() { close(response) })
			defer finish()
			e := newEnv(t, waitingTool(response), fakellm.Reply{Text: "done"})
			cfg, armClear, waitClear, resumeClear := gatedProbe(t, e)
			defer resumeClear()
			armInput, waitInput, resumeInput := gateProbe(t, &cfg)
			defer resumeInput()
			s, ev := openInteractivePrepared(t, cfg, e.settings().WithMode(approval.ModeWorkspace))
			_, err := s.Submit("old")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			ev.until("first turn", isA[core.TurnStarted])
			armClear()
			require.NoError(t, s.Clear())
			waitClear()
			var ids []string
			for _, text := range []string{"first", "second"} {
				in, err := s.Send(text, session.SendAfterTool)
				require.NoError(t, err)
				ids = append(ids, in.ID)
			}
			finish()
			ev.until("tool-result turn", isA[core.TurnStarted])
			armInput()
			resumeClear()
			waitInput()
			ev.until("clear completed", isA[engine.Compacted])
			require.Len(t, e.llm.Requests(), 1)
			// The second first: it goes out as soon as the first is taken back.
			withdrawn := map[string][]int{"withdraw first": {0}, "withdraw last": {1}, "withdraw both": {1, 0}}[action]
			for _, i := range withdrawn {
				taken, err := s.Withdraw(ids[i])
				require.NoError(t, err)
				require.True(t, taken)
			}
			var want []string
			for i, text := range []string{"first", "second"} {
				if !slices.Contains(withdrawn, i) {
					want = append(want, text)
				}
			}
			if action == "interrupt" {
				require.NoError(t, s.Interrupt())
				assert.Equal(t, core.StatusInterrupted, ev.finished().Status)
				ev.idle()
				resumeInput()
				send(t, s, ev, "next")
				want = append(want, "next")
			} else {
				resumeInput()
				assert.Equal(t, core.StatusOK, ev.finished().Status)
				ev.idle()
			}
			req := e.llm.Requests()
			require.Len(t, req, 2, "no provider response was cut off")
			assert.Equal(t, want, req[1].UserTexts)
			assert.Empty(t, req[1].ToolOutputs)
			assert.Len(t, req[1].DeveloperTexts, 1)
		})
	}
}

func TestPreparedContextGoalWaitsForSteer(t *testing.T) {
	t.Parallel()

	first, second := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(first) })
	defer finish()
	defer close(second)
	e := newEnv(t, fakellm.Reply{Text: "step one", Gate: first}, fakellm.Reply{Text: "step two", Gate: second})
	cfg, arm, wait, resume := gatedProbe(t, e)
	defer resume()
	s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{
		Interactive: true, Settings: e.settings().WithMode(approval.ModeWorkspace),
		Goals: goal.Settings{TurnsPerRun: 4, MaxContinuations: 4},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	_, err = s.SetGoal("finish the work")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	arm()
	_, err = s.SteerNow("start with tests")
	require.NoError(t, err)
	wait()
	finish()
	// The first run must end, leaving the unsent steer for the next run
	// without spending another automatic continuation.
	waitSeen(t, e.llm, 2)
	g, ok := s.Goal()
	require.True(t, ok)
	assert.Equal(t, 1, g.Continuations)
	req := e.llm.Requests()
	require.Len(t, req, 2)
	require.NotEmpty(t, req[1].UserTexts)
	assert.Equal(t, "start with tests", req[1].UserTexts[len(req[1].UserTexts)-1])
	resume()
	require.NoError(t, s.Interrupt())
	assert.Equal(t, core.StatusOK, ev.finished().Status)
	assert.Equal(t, core.StatusInterrupted, ev.finished().Status)
	ev.idle()
}
