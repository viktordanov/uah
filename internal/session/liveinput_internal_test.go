package session

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
)

type blockedRun struct {
	engine.Run
	engine.LivePreparer
}

func (blockedRun) WithdrawAfterTool(string) {}

// Drive the loop directly so a premature reply is observable without a
// timing assumption. Two steers are waiting behind a separate active job.
func TestQueuedSteerWaitsForItsOwnBatch(t *testing.T) {
	s := &Session{state: StateRunning, run: blockedRun{}}
	s.preparing.pending = []*liveInput{{input: &core.UserInput{ID: "busy"}}}
	s.preparing.cancel = func() {}
	batch := func(a, b string) chan reply {
		s.queue = []core.UserInput{{ID: a}, {ID: b}}
		result := make(chan reply, 1)
		s.handleRequest(request{cmd: cmdSteerQueued{}, reply: result})

		return result
	}
	first := batch("1", "2")
	second := batch("3", "4")
	require.True(t, s.withdrawPreparing("2"))
	require.Empty(t, first)
	require.True(t, s.withdrawPreparing("3"))
	require.Empty(t, second)
	require.True(t, s.withdrawPreparing("4"))
	require.Len(t, second, 1)
	require.Equal(t, 2, (<-second).value)
	require.Empty(t, first)
	s.cancelPreparations()
	require.Len(t, first, 1)
	require.Equal(t, 2, (<-first).value)
	require.Equal(t, []core.UserInput{{ID: "busy"}, {ID: "1"}}, s.queue)
}
