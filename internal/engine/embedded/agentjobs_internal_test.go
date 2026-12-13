package embedded

import (
	"context"
	"encoding/json/jsontext"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/engine"
)

type pendingWait struct {
	engine.Subagents
	encoded, release chan struct{}
	decisions        []bool
}

func (p *pendingWait) Call(_ context.Context, call engine.AgentCall) (string, error) {
	call.OnDelivery(func(ok bool) { p.decisions = append(p.decisions, ok) })
	close(p.encoded)
	<-p.release
	return `{"status":{"child":"interrupted"}}`, nil
}

func TestAgentJobsWaitDelivery(t *testing.T) {
	for _, mode := range []string{"recorded", "cancel", "cancel on send", "unrecorded", "truncated", "shutdown during call"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				p := &pendingWait{encoded: make(chan struct{}), release: make(chan struct{})}
				jobs := newAgentJobs(ctx, p, "owner")
				spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{Type: agentPlanType, Version: agentPlanVersion, Data: jsontext.Value(`{"tool":"wait_agent","arguments":{"targets":["child"]}}`)})
				require.NoError(t, err)
				op := operation.Operation{ID: "wait", Type: spec.Type, Version: spec.Version, MaxOutputLength: spec.MaxOutputLength, State: spec.State, Status: operation.StatusReady}
				if mode == "truncated" {
					op.MaxOutputLength = 5
				}
				require.NoError(t, jobs.AddRemoteJob(op))
				require.Equal(t, operation.StatusAwaiting, (<-jobs.RemoteJobUpdates()).Status)
				<-p.encoded
				require.Empty(t, p.decisions)
				if mode == "cancel" {
					require.NoError(t, jobs.CancelRemoteJob(op.ID, "stop"))
				}
				if mode == "shutdown during call" {
					jobs.releaseWaits()
					cancel()
				}
				close(p.release)
				synctest.Wait()
				if mode == "cancel on send" {
					require.NoError(t, jobs.CancelRemoteJob(op.ID, "stop"))
					synctest.Wait()
				}
				if mode != "shutdown during call" {
					update := <-jobs.RemoteJobUpdates()
					if mode == "cancel" || mode == "cancel on send" {
						require.Equal(t, operation.StatusCanceled, update.Status)
					} else {
						require.Equal(t, operation.StatusCompleted, update.Status)
						require.Empty(t, p.decisions, "the forwarding channel is not an acknowledgment")
						event := sessionstore.Item{Data: sessionstore.ToolCallStatus{Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}}, Operations: []operation.Operation{update}}}
						jobs.observe("other", event)
						require.Empty(t, p.decisions)
						if mode != "unrecorded" {
							jobs.observe("owner", event)
							jobs.observe("owner", event)
						}
					}
				}
				jobs.releaseWaits()
				synctest.Wait()
				require.Equal(t, []bool{mode == "recorded"}, p.decisions)
			})
		})
	}
}
