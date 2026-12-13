package agents_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/agents"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Hold a real failure between interruption and RunFinished. Both routes
// must carry it in the stalled status, never in the next message's result.
func TestAgents_StalledChildToolFacts(t *testing.T) {
	for _, path := range []string{"wait", "notify", "timeout", "close"} {
		t.Run(path, func(t *testing.T) {
			afterSpawn := fakellm.Reply{Text: "started"}
			if path != "notify" {
				afterSpawn = callWith("wait_agent", `{"targets":["ID"]}`)
			}
			e := newEnv(t, agents.Config{StallAfter: 500 * time.Millisecond},
				fakellm.Reply{Calls: []fakellm.Call{call("spawn_agent", `{"message":"CHILD-SF run the check"}`)}},
				afterSpawn, fakellm.Reply{Text: "heard"},
				callWith("send_input", `{"target":"ID","message":"CHILD-SF next task"}`),
				callWith("wait_agent", `{"targets":["ID"]}`),
				fakellm.Reply{Text: "again"})
			never, second := make(chan struct{}), make(chan struct{})
			e.llm.Route("CHILD-SF",
				fakellm.Reply{Commands: []string{"echo StallFailure >&2; exit 29"}},
				fakellm.Reply{Gate: never, Text: "never"},
				fakellm.Reply{Gate: second, Text: "next answer"})
			s, ev := e.open(t, false)
			arrived, release := e.mgr.DelayOutcomes()
			t.Cleanup(release)
			_, err := s.Submit("delegate")
			require.NoError(t, err)
			if path == "notify" {
				require.Equal(t, "started", ev.finished().Answer)
			}
			id := ev.agentState(engine.AgentRunning).ID
			if path != "notify" {
				require.Eventually(t, func() bool { return e.mgr.Waiting(s.ID(), id) == 1 }, waitTimeout, time.Millisecond)
			}
			select {
			case <-arrived:
			case <-time.After(waitTimeout):
				t.Fatal("no tool facts during interrupted shutdown")
			}
			_, timedOut, err := e.mgr.Wait(t.Context(), s.ID(), []string{id}, time.Millisecond)
			require.NoError(t, err)
			require.True(t, timedOut, "the stalled generation was finalized before the handoff")

			deadline := e.mgr.StallDeadline(id)
			require.NotNil(t, deadline)
			switch path {
			case "timeout":
				deadline() // the gate still holds the real engine result
			case "close":
				done := make(chan error, 1)
				go func() {
					_, err := e.mgr.Call(t.Context(), engine.AgentCall{ParentID: s.ID(), Tool: agents.ToolClose, Args: []byte(`{"target":"` + id + `"}`)})
					done <- err
				}()
				require.Eventually(t, func() bool { return e.mgr.StallDeadline(id) == nil }, waitTimeout, time.Millisecond)
				deadline()
				release()
				require.NoError(t, <-done)
			default:
				release()
			}
			require.Equal(t, "heard", ev.finished().Answer)
			req := lastParent(e)
			payload := strings.Join(req.ToolOutputs, "\n")
			if path == "notify" {
				payload = strings.Join(req.UserTexts, "\n")
			}
			if path == "close" {
				require.Contains(t, payload, engine.AgentShutdown)
				require.NotContains(t, payload, "StallFailure")
				require.NotContains(t, payload, "stopped: no activity")

				return
			}
			require.Contains(t, payload, "stopped: no activity")
			if path == "timeout" {
				require.Contains(t, payload, "Tool facts may be incomplete")
				require.NotContains(t, payload, `"tool_facts"`)
				_, err = e.mgr.Call(t.Context(), engine.AgentCall{ParentID: s.ID(), Tool: agents.ToolSend, Args: []byte(`{"target":"` + id + `","message":"try early","interrupt":true}`)})
				require.ErrorContains(t, err, "still stopping")
				release()
				require.Eventually(t, func() bool { return e.mgr.StallDeadline(id) == nil }, waitTimeout, time.Millisecond)
			} else {
				require.Contains(t, payload, `"tool_facts"`)
				require.Contains(t, payload, "StallFailure")
			}
			_, err = s.Submit("delegate again")
			require.NoError(t, err)
			require.Eventually(t, func() bool { return e.mgr.Waiting(s.ID(), id) == 1 }, waitTimeout, time.Millisecond)
			deadline() // a late timer cannot publish against the next generation
			close(second)
			require.Equal(t, "again", ev.finished().Answer)
			out := lastParent(e).ToolOutputs
			require.NotEmpty(t, out)
			require.Contains(t, out[len(out)-1], "next answer")
			require.NotContains(t, out[len(out)-1], `"tool_facts"`)
		})
	}
}
