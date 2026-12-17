package session

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/goal"
)

func TestHeldGoalOrigin(t *testing.T) {
	t.Parallel()
	var s Session
	const task = "read a&b/main.go"
	s.hold(goal.UserSet(task, goal.StatusActive))
	s.hold(goal.UserCleared())
	turn := goalTurn(goal.Goal{Objective: task})
	disabled := turn
	disabled.ID = NoDiscoveryPrefix + disabled.ID
	for _, original := range []core.UserInput{s.held[0], s.held[1], turn, disabled} {
		replay := replayHeld(original)
		require.NotEqual(t, original.ID, replay.ID)
		require.Equal(t, original.Text, replay.Text)
		sc := Sidecar{Held: []string{replay.Text}, HeldIDs: []string{replay.ID}}
		id := sc.heldIDs()[0]
		require.Equal(t, replay.ID, id)
		require.Equal(t, original == turn, DiscoverPaths(id))
		require.Equal(t, original == turn || original == disabled, IsGoalTurn(id))
		require.Equal(t, original.Text, UserText(id, original.Text))
		if original == turn || original == disabled {
			require.Equal(t, task, TaskText(id, original.Text))
		} else {
			require.Empty(t, TaskText(id, original.Text))
		}
	}
}
