package embedded

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah/internal/engine"
)

var errAgentInterrupted = errors.New("interrupted: the run stopped while this agent call was running, and it was not repeated")

// agentJobs is the runner's RemoteJobHandler for the subagent tools. Each
// call runs on its own goroutine, so a wait never holds up the coordinator.
type agentJobs struct {
	ctx      context.Context
	agents   engine.Subagents // nil: subagents are off
	parentID string
	updates  chan operation.Operation

	mu      sync.Mutex
	cancels map[operation.ID]context.CancelFunc
	pending map[operation.ID]func(bool)
}

func newAgentJobs(ctx context.Context, agents engine.Subagents, parentID string) *agentJobs {
	return &agentJobs{ctx: ctx, agents: agents, parentID: parentID, updates: make(chan operation.Operation), cancels: map[operation.ID]context.CancelFunc{}, pending: map[operation.ID]func(bool){}}
}

func (*agentJobs) RemoteJobPlanType() operation.RemoteJobPlanType       { return agentPlanType }
func (*agentJobs) RemoteJobPlanVersion() operation.RemoteJobPlanVersion { return agentPlanVersion }
func (j *agentJobs) RemoteJobUpdates() <-chan operation.Operation       { return j.updates }

// AddRemoteJob starts a call. A call that had already started before a
// restart fails instead of running twice.
func (j *agentJobs) AddRemoteJob(op operation.Operation) error {
	state, err := operation.DecodeRemoteJobState(op)
	if err != nil {
		return err // the runner's own error
	}
	var plan agentPlan
	if err := json.Unmarshal(state.Plan.Data, &plan); err != nil {
		return err // the operation manager reports it
	}
	if op.Status != operation.StatusReady {
		go j.finish(operation.FailRemoteJob(op, errAgentInterrupted))

		return nil
	}
	ctx, cancel := context.WithCancel(j.ctx)
	j.mu.Lock()
	j.cancels[op.ID] = cancel
	j.mu.Unlock()
	go j.run(ctx, op, state, plan)

	return nil
}

// CancelRemoteJob cancels a running call; it then reports canceled.
func (j *agentJobs) CancelRemoteJob(id operation.ID, _ string) error {
	j.mu.Lock()
	cancel := j.cancels[id]
	j.mu.Unlock()
	if cancel != nil {
		cancel()
	}

	return nil
}

func (j *agentJobs) run(ctx context.Context, op operation.Operation, state operation.RemoteJobState, plan agentPlan) {
	defer func() {
		j.mu.Lock()
		j.cancels[op.ID]()
		delete(j.cancels, op.ID)
		j.mu.Unlock()
	}()
	step, err := operation.UpdateRemoteJob(op, state, operation.StatusAwaiting)
	if err != nil || !j.send(*step.Operation) {
		return
	}
	op = *step.Operation
	out, err := j.call(ctx, op.ID, plan)
	if ctx.Err() == nil && err == nil {
		state.TerminalResult = out
		step, err = operation.UpdateRemoteJob(op, state, operation.StatusCompleted)
		if err == nil && step.Operation != nil && ctx.Err() == nil {
			select {
			case j.updates <- *step.Operation:
				return // wait for the coordinator's recorded terminal status
			case <-ctx.Done():
			}
		}
	}
	if finish := j.takeWait(op.ID); finish != nil {
		finish(false)
	}
	switch {
	case ctx.Err() != nil:
		if j.ctx.Err() == nil {
			j.finish(operation.CancelRemoteJob(op))
		}
	case err != nil:
		j.finish(operation.FailRemoteJob(op, err))
	}
}

func (j *agentJobs) call(ctx context.Context, id operation.ID, plan agentPlan) (string, error) {
	if j.agents == nil {
		return "", errors.New("subagents are not enabled")
	}
	call := engine.AgentCall{ParentID: j.parentID, CallID: plan.CallID, Tool: plan.Tool, Args: plan.Arguments}
	call.OnDelivery = func(finish func(bool)) {
		j.mu.Lock()
		closed := j.pending == nil
		if !closed {
			j.pending[id] = finish
		}
		j.mu.Unlock()
		if closed {
			finish(false)
		}
	}

	return j.agents.Call(ctx, call) // the subagents' errors are for the model
}

// RemoteJobUpdates goes through a forwarding goroutine. Sending there
// cannot establish whether the coordinator actually accepted the result.
func (j *agentJobs) observe(id session.ID, item sessionstore.Item) {
	status, ok := item.Data.(sessionstore.ToolCallStatus)
	if !ok || string(id) != j.parentID {
		return
	}
	for _, op := range status.Operations {
		if op.Type != operation.TypeRemoteJob || !terminal(op.Status) {
			continue
		}
		finish := j.takeWait(op.ID)
		if finish == nil {
			continue
		}
		_, complete := completedOperation(status)
		state, err := operation.DecodeRemoteJobState(op)
		finish(complete && status.Status.Error == "" && err == nil && !state.ResultTruncated && state.TerminalError == "")
	}
}

func (j *agentJobs) takeWait(id operation.ID) func(bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	finish := j.pending[id]
	delete(j.pending, id)

	return finish
}

// The run ended before it persisted these results. The parent's outbox
// can still deliver each unconsumed generation.
func (j *agentJobs) releaseWaits() {
	j.mu.Lock()
	pending := j.pending
	j.pending = nil
	j.mu.Unlock()
	for _, finish := range pending {
		finish(false)
	}
}

// finish sends a step's operation; a step that cannot be built was already
// validated when the job was added, so it is dropped.
func (j *agentJobs) finish(step operation.Step, err error) {
	if err == nil && step.Operation != nil {
		j.send(*step.Operation)
	}
}

func (j *agentJobs) send(op operation.Operation) bool {
	select {
	case j.updates <- op:
		return true
	case <-j.ctx.Done():
		return false
	}
}
