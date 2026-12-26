package embedded

import (
	"encoding/json/v2"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

func TestDispatchStopsOnSyncError(t *testing.T) {
	t.Parallel()

	for _, kind := range []operation.Type{operation.TypeShell, operation.TypeRemoteJob} {
		t.Run(string(kind), func(t *testing.T) {
			file, err := os.CreateTemp(t.TempDir(), "journal")
			require.NoError(t, err)
			n, err := file.WriteString("unsynced\n")
			require.NoError(t, err)
			require.NoError(t, file.Close())
			ops := &fakeOperations{}
			dispatch := durableDispatch{Manager: ops, log: &logStore{f: file, size: int64(n)}}
			err = dispatch.Add(operation.Operation{ID: "fresh", Status: operation.StatusReady, Type: kind})
			require.ErrorIs(t, err, os.ErrClosed)
			require.Empty(t, ops.added)
		})
	}
}

func TestRestoreRemoteOperation(t *testing.T) {
	t.Parallel()

	for _, kind := range []operation.RemoteJobPlanType{
		engine.PatchPlanType, agentPlanType, mcpPlanType, advisorPlanType, shellPlanType,
		engine.QuestionPlanType, engine.GoalPlanType,
	} {
		t.Run(string(kind), func(t *testing.T) {
			spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{Type: kind, Version: 1, Data: []byte(`{"result":"saved"}`)})
			require.NoError(t, err)
			op := operation.Operation{ID: "job", Type: spec.Type, Version: spec.Version, State: spec.State, Status: operation.StatusReady, MaxOutputLength: spec.MaxOutputLength}
			got, err := restoreOperation(op)
			require.NoError(t, err)
			if kind == engine.QuestionPlanType || kind == engine.GoalPlanType {
				require.Equal(t, op, got, "the plan already holds the outcome")
				return
			}
			require.Equal(t, operation.StatusFailed, got.Status)
			state, err := operation.DecodeRemoteJobState(got)
			require.NoError(t, err)
			require.Contains(t, state.TerminalError, "outcome is unknown")
			require.Empty(t, state.TerminalResult)
			require.Equal(t, op.ID, got.ID)
			again, err := restoreOperation(got)
			require.NoError(t, err)
			require.Equal(t, got, again)
		})
	}
}

func TestRestoreDesktopBeforeFirstRequest(t *testing.T) {
	t.Parallel()

	spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{
		Type: mcpPlanType, Version: mcpPlanVersion, Data: []byte(`{"op":"computer_use","arguments":{"action":"list_apps"}}`),
	})
	require.NoError(t, err)
	for _, status := range []operation.Status{operation.StatusReady, operation.StatusAwaiting, operation.StatusCanceling} {
		t.Run(string(status), func(t *testing.T) {
			op := operation.Operation{ID: "desktop", Type: spec.Type, Version: spec.Version, State: spec.State, Status: status, MaxOutputLength: spec.MaxOutputLength}
			got, err := restoreOperation(op)
			require.NoError(t, err)
			require.Equal(t, operation.StatusFailed, got.Status)
			state, err := operation.DecodeRemoteJobState(got)
			require.NoError(t, err)
			require.Contains(t, state.TerminalError, "interrupted")
			require.Contains(t, state.TerminalError, "not repeated")
			again, err := restoreOperation(got)
			require.NoError(t, err)
			require.Equal(t, got, again)
		})
	}
}

func TestRestoreShellPhases(t *testing.T) {
	t.Parallel()

	spec, err := operation.NewShellSpec(operation.ShellInput{Shell: "/bin/sh", Command: "echo test"}, t.TempDir(), 4096)
	require.NoError(t, err)
	op := operation.Operation{ID: "sh", Type: spec.Type, Version: spec.Version, Status: operation.StatusAwaiting, State: spec.State, MaxOutputLength: spec.MaxOutputLength}
	state, err := operation.DecodeShellState(op)
	require.NoError(t, err)
	for _, phase := range []operation.ShellPhase{operation.ShellPhaseCreateDirectory, operation.ShellPhaseCreateOut, operation.ShellPhaseCreateErr,
		operation.ShellPhaseProcess, operation.ShellPhaseReadOut, operation.ShellPhaseReadOutTail, operation.ShellPhaseReadErr, operation.ShellPhaseReadErrTail} {
		state.Phase = phase
		op.State, err = json.Marshal(state)
		require.NoError(t, err)
		got, err := restoreOperation(op)
		require.NoError(t, err)
		switch phase {
		case operation.ShellPhaseCreateDirectory, operation.ShellPhaseCreateOut, operation.ShellPhaseCreateErr:
			require.Equal(t, operation.StatusFailed, got.Status)
			failed, err := operation.DecodeShellState(got)
			require.NoError(t, err)
			require.Contains(t, failed.TerminalError, "outcome is unknown")
		default:
			require.Equal(t, op, got)
		}
	}
}

// A rewind can hide some work entirely. An operation marker for a
// surviving start takes precedence, even before a final tool status.
func TestRestoreVisibleOperations(t *testing.T) {
	t.Parallel()

	ready := operation.Operation{ID: "kept", Status: operation.StatusReady}
	hidden := operation.Operation{ID: "hidden", Status: operation.StatusReady}
	done := ready
	done.Status = operation.StatusCompleted
	items := []sessionstore.Item{
		{Sequence: 1, Data: sessionstore.ToolCallStatus{Operations: []operation.Operation{ready}}},
		{Sequence: 3, Data: sessionstore.ToolCallStatus{Operations: []operation.Operation{hidden}}},
	}
	cuts := compaction.Cuts{{From: 2, To: 4}}
	require.Equal(t, []operation.Operation{done}, visibleOperations(items, cuts, []operation.Operation{hidden, done}))
}
