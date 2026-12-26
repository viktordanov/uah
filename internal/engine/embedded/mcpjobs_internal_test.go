package embedded

import (
	"context"
	"encoding/json/jsontext"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/mcp"
)

func TestMCPJobs_DesktopDelayedPastClear(t *testing.T) {
	t.Parallel()

	asked := false
	computer := mcp.NewComputer(t.Context(), "test", func(context.Context, approval.Prompt) approval.Answer {
		asked = true
		return approval.Decline
	}, nil)
	jobs := newMCPJobs(t.Context(), nil, mcpRun{computer: computer})
	spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{
		Type: mcpPlanType, Version: mcpPlanVersion, Data: jsontext.Value(`{"op":"computer_use","arguments":{"action":"list_apps"}}`),
	})
	require.NoError(t, err)
	op := operation.Operation{ID: "job", Type: spec.Type, Version: spec.Version, MaxOutputLength: spec.MaxOutputLength, State: spec.State, Status: operation.StatusReady}
	require.NoError(t, jobs.AddRemoteJob(op))
	// The awaiting update is unbuffered. Hold it until both resets finish.
	computer.ForgetObservation()
	computer.ForgetObservation()
	require.Equal(t, operation.StatusAwaiting, (<-jobs.RemoteJobUpdates()).Status)
	final := <-jobs.RemoteJobUpdates()
	state, err := operation.DecodeRemoteJobState(final)
	require.NoError(t, err)
	assert.Contains(t, state.TerminalError, "context changed")
	assert.False(t, asked)
}

// A call found awaiting after a restart fails instead of running twice.
func TestMCPJobs_InterruptedCallIsNotRepeated(t *testing.T) {
	t.Parallel()

	jobs := newMCPJobs(t.Context(), nil, mcpRun{})
	spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{
		Type: mcpPlanType, Version: mcpPlanVersion, Data: jsontext.Value(`{"server":"s","tool":"t","arguments":{}}`),
	})
	require.NoError(t, err)
	op := operation.Operation{ID: "op-1", Type: spec.Type, Version: spec.Version, MaxOutputLength: spec.MaxOutputLength, State: spec.State, Status: operation.StatusAwaiting}

	require.NoError(t, jobs.AddRemoteJob(op))
	select {
	case got := <-jobs.RemoteJobUpdates():
		assert.Equal(t, operation.StatusFailed, got.Status)
		state, err := operation.DecodeRemoteJobState(got)
		require.NoError(t, err)
		assert.Contains(t, state.TerminalError, "interrupted")
		result, err := mcpTranslator{name: "mcp__s__t"}.TranslateResult("call-1", tool.CallStatus{}, []operation.Operation{got})
		require.NoError(t, err)
		assert.Contains(t, result.Output[0].Value, "Error: interrupted")
	case <-time.After(5 * time.Second):
		t.Fatal("no update")
	}
}

// Ready operations can return from disk without passing through the
// current translator or tool policy. Only the exact saved identity runs.
func TestMCPJobs_RequiresOfferedIdentity(t *testing.T) {
	t.Parallel()

	m, err := mcp.NewManager(map[string]mcp.ServerConfig{
		"pending": {Command: "/nonexistent/must-not-start"},
		"ready":   {Command: "/nonexistent/must-not-start"},
	}, mcp.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	run := mcpRun{ready: []string{"ready"}, tools: newRunTools([]mcp.Tool{{Server: "ready", Tool: "echo"}}), resources: []string{mcp.ListResourcesTool}}
	jobs := newMCPJobs(t.Context(), m, run)
	for _, data := range []string{
		`{"server":"pending","tool":"echo","arguments":{}}`,
		`{"server":"ready","tool":"hidden","arguments":{}}`,
		`{"server":"ready","op":"resources/read","uri":"resource"}`,
		`{"op":"computer_use","arguments":{"action":"list_apps"}}`,
	} {
		spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{
			Type: mcpPlanType, Version: mcpPlanVersion, Data: jsontext.Value(data),
		})
		require.NoError(t, err)
		op := operation.Operation{ID: operation.ID(data), Type: spec.Type, Version: spec.Version, MaxOutputLength: spec.MaxOutputLength, State: spec.State, Status: operation.StatusReady}
		require.NoError(t, jobs.AddRemoteJob(op))
		select {
		case got := <-jobs.RemoteJobUpdates():
			require.Equal(t, operation.StatusFailed, got.Status)
			state, err := operation.DecodeRemoteJobState(got)
			require.NoError(t, err)
			require.Contains(t, state.TerminalError, "not offered in this run")
		case <-time.After(5 * time.Second):
			t.Fatal("no update")
		}
	}
	require.True(t, run.offers(mcpPlan{Server: "ready", Tool: "echo"}))
	require.True(t, run.offers(mcpPlan{Op: opListResources}))
	require.False(t, run.offers(mcpPlan{Op: "unknown"}))
}
