package embedded

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah/internal/engine"
)

// A wait result goes through a forwarding goroutine. Only a matching
// terminal status in the session log proves that the coordinator accepted
// it. Retain the identity of the proposed result, not its potentially
// large model-facing payload or the caller's repeated shell IDs.
type shellDelivery struct {
	held  []*shell
	state [sha256.Size]byte
}

func (w shellWait) completion(op operation.Operation, state operation.RemoteJobState) (operation.Operation, error) {
	data, err := json.Marshal(w)
	if err != nil {
		return operation.Operation{}, err
	}
	state.TerminalResult = string(data)
	state.Handle = shellHandle{Exits: shellExits(w.Shells)}.encoded()
	step, err := operation.UpdateRemoteJob(op, state, operation.StatusCompleted)
	if err != nil {
		return operation.Operation{}, err
	}

	return *step.Operation, nil
}

// Use the same evidence checks as replay. Truncating the model-facing
// result does not truncate its separate handle. A user-stopped shell has
// no exit fact and requires the complete result instead.
func (d shellDelivery) recorded(status sessionstore.ToolCallStatus) map[string]bool {
	op, ok := completedOperation(status)
	if !ok || status.Status.Error != "" || sha256.Sum256(op.State) != d.state {
		return nil
	}
	state, err := operation.DecodeRemoteJobState(op)
	if err != nil || state.TerminalError != "" {
		return nil
	}
	ids := map[string]bool{}
	if plan, handle, ok := shellEvidence(state); ok && plan.Op == shellOpWait {
		for _, exit := range handle.checkedExits(plan) {
			ids[exit.ID] = true
		}
	}
	if !state.ResultTruncated {
		for _, sh := range d.held {
			if sh.killed {
				ids[sh.id] = true
			}
		}
	}

	return ids
}

func (j *shellJobs) sendWait(ctx context.Context, op operation.Operation) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case j.updates <- op:
		return true
	case <-ctx.Done():
		return false
	}
}

func (j *shellJobs) runWait(ctx context.Context, op operation.Operation, state operation.RemoteJobState, plan shellPlan) {
	if !j.sendWait(ctx, op) {
		if j.ctx.Err() == nil {
			j.finish(operation.CancelRemoteJob(op))
		}
		return
	}
	wait, err := j.shells.waitFor(ctx, time.Duration(plan.TimeoutMS)*time.Millisecond, j.sessionID, plan.IDs)
	if err == nil {
		var update operation.Operation
		update, err = wait.completion(op, state)
		if err == nil && ctx.Err() == nil && j.holdWait(update, wait.held) {
			if j.sendWait(ctx, update) {
				return
			}
			// Cancellation or shutdown may already have released it.
			wait.held = j.takeWait(op.ID).held
		}
		j.shells.releaseWait(wait.held, nil)
	}
	if ctx.Err() != nil {
		if j.ctx.Err() == nil {
			j.finish(operation.CancelRemoteJob(op))
		}
	} else if err != nil {
		j.finish(operation.FailRemoteJob(op, err))
	}
}

func (j *shellJobs) holdWait(op operation.Operation, held []*shell) bool {
	d := shellDelivery{held: held, state: sha256.Sum256(op.State)}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.pending == nil {
		return false
	}
	j.pending[op.ID] = d

	return true
}

func (j *shellJobs) takeWait(id operation.ID) shellDelivery {
	j.mu.Lock()
	defer j.mu.Unlock()
	d := j.pending[id]
	delete(j.pending, id)

	return d
}

func (j *shellJobs) observe(id session.ID, item sessionstore.Item) {
	status, ok := item.Data.(sessionstore.ToolCallStatus)
	if !ok || string(id) != j.sessionID {
		return
	}
	for _, op := range status.Operations {
		if op.Type != operation.TypeRemoteJob || !terminal(op.Status) {
			continue
		}
		d := j.takeWait(op.ID)
		if len(d.held) == 0 {
			continue
		}
		j.shells.releaseWait(d.held, d.recorded(status))
	}
}

// A run that exits without persisting the wait must leave its shell
// notifications available, including ones held back during the wait.
func (j *shellJobs) releaseWaits() {
	j.mu.Lock()
	pending := j.pending
	j.pending = nil
	j.mu.Unlock()
	for _, d := range pending {
		j.shells.releaseWait(d.held, nil)
	}
}

// The snapshot sent to the model keeps the order and repeats it asked
// for. Each distinct completed shell stays held until the job is recorded.
type shellWait struct {
	Shells   []engine.ShellEnd `json:"shells"`
	TimedOut bool              `json:"timed_out"`

	held []*shell
}

func (s *shells) waitList(sessionID string, ids []string) ([]*shell, error) {
	if len(ids) == 0 {
		return nil, errors.New("shell_ids must name at least one shell")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.sessions[sessionID]
	seen := map[string]bool{}
	var list []*shell
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if ss == nil || ss.byID[id] == nil {
			return nil, fmt.Errorf("%s: %w", raw, errUnknownShell)
		}
		if !seen[id] {
			seen[id] = true
			list = append(list, ss.byID[id])
		}
	}
	for _, sh := range list {
		sh.waiters++
	}

	return list, nil
}

// waitFor returns once one shell ends or the timeout passes. Cancellation
// leaves all notifications available, even if an end raced with the wait.
func (s *shells) waitFor(ctx context.Context, timeout time.Duration, sessionID string, ids []string) (shellWait, error) {
	list, err := s.waitList(sessionID, ids)
	if err != nil {
		return shellWait{}, err
	}
	result := shellWait{TimedOut: shellTimedOut(ctx, timeout, list)}
	if err := ctx.Err(); err != nil {
		s.releaseWait(list, nil)

		return shellWait{}, err
	}

	// A shell that finishes after the snapshot needs its own notification.
	ends := make(map[string]engine.ShellEnd, len(list))
	s.mu.Lock()
	for _, sh := range list {
		end := sh.end()
		ends[sh.id] = end
		if end.State == engine.ShellRunning {
			sh.waiters--
		} else {
			result.held = append(result.held, sh)
		}
	}
	s.mu.Unlock()
	result.Shells = make([]engine.ShellEnd, 0, len(ids))
	for _, id := range ids {
		result.Shells = append(result.Shells, ends[strings.TrimSpace(id)])
	}

	return result, nil
}

// A long list of finished shells takes no goroutines. Only a group
// that's still running (at most maxShells) needs one watcher per shell.
func shellTimedOut(ctx context.Context, timeout time.Duration, list []*shell) bool {
	for _, sh := range list {
		select {
		case <-sh.done:
			return false
		default:
		}
	}
	ended := make(chan struct{}, len(list))
	stop := make(chan struct{})
	defer close(stop)
	for _, sh := range list {
		go func() {
			select {
			case <-sh.done:
				ended <- struct{}{}
			case <-stop:
			}
		}()
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ended:
		return false
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// Only the exits in a committed handle can replace their notifications.
// A canceled wait or an omitted exit releases its claim without consuming.
func (s *shells) releaseWait(list []*shell, recorded map[string]bool) {
	var untold []*shell
	var withdraws []func()
	s.mu.Lock()
	for _, sh := range list {
		sh.waiters--
		select {
		case <-sh.done:
			if recorded[sh.id] {
				sh.told, sh.consumed = true, true
				if sh.withdraw != nil {
					withdraws = append(withdraws, sh.withdraw)
					sh.withdraw = nil
				}
			} else if sh.waiters == 0 && !sh.told && !sh.ss.closed {
				sh.told = true
				untold = append(untold, sh)
			}
		default:
		}
	}
	s.mu.Unlock()
	for _, w := range withdraws {
		w()
	}
	for _, sh := range untold {
		s.tell(sh)
	}
}
