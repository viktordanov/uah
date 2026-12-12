package agents_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/agents"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Hold the last send's settlement past a fast real run. A second Idle
// never arrives, and the next generation must still be usable.
func TestAgents_ChildIdleDuringSend(t *testing.T) {
	gate := make(chan struct{})
	e := newEnv(t, agents.Config{},
		fakellm.Reply{Calls: []fakellm.Call{call("spawn_agent", `{"message":"CHILD-FAST build"}`)}},
		callWith("wait_agent", `{"targets":["ID"]}`),
		fakellm.Reply{Text: "heard"},
		callWith("send_input", `{"target":"ID","message":"CHILD-FAST again"}`),
		callWith("wait_agent", `{"targets":["ID"]}`),
		fakellm.Reply{Text: "again"})
	e.llm.Route("CHILD-FAST",
		fakellm.Reply{Gate: gate, Commands: []string{"echo FastFailure >&2; exit 23"}},
		fakellm.Reply{Text: "first answer"},
		fakellm.Reply{Text: "second answer"})
	s, ev := e.open(t, false)
	_, err := s.Submit("delegate")
	require.NoError(t, err)
	id := ev.agentState(engine.AgentRunning).ID
	require.Eventually(t, func() bool { return e.mgr.Waiting(s.ID(), id) == 1 }, waitTimeout, time.Millisecond)
	w, err := s.WatchAgent(id)
	require.NoError(t, err)
	defer w.Stop()
	settle := e.mgr.HoldSettlement(id)
	defer settle()
	close(gate)
	until := time.After(waitTimeout)
	waiting := true
	for waiting {
		select {
		case event, ok := <-w.Next:
			require.True(t, ok)
			_, idle := event.(session.Idle)
			waiting = !idle
		case <-until:
			t.Fatal("no Idle from the fast child")
		}
	}
	settle()
	statuses, timeout, err := e.mgr.Wait(t.Context(), s.ID(), []string{id}, 250*time.Millisecond)
	require.NoError(t, err)
	require.False(t, timeout, "settlement lost the session's only Idle")
	require.Equal(t, "first answer", statuses[id].Message)
	require.Equal(t, "heard", ev.finished().Answer)
	require.Contains(t, answers(e), "FastFailure")
	_, err = s.Submit("more")
	require.NoError(t, err)
	require.Equal(t, "again", ev.finished().Answer)
	require.Contains(t, answers(e), "second answer")
}
