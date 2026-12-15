package embedded

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

var errUnknownOutcome = errors.New("the call was interrupted and its outcome is unknown. It was not repeated. Check its effects before trying again")

// durableDispatch makes Ready durable before the manager can cause an
// external effect. The coordinator records the entire batch before its
// first Add, so the remaining calls share that sync. Start the command
// timer only once this succeeds.
type durableDispatch struct {
	operation.Manager

	log *logStore
}

func (d durableDispatch) Add(op operation.Operation) error {
	if op.Status == operation.StatusReady && (op.Type == operation.TypeShell || op.Type == operation.TypeRemoteJob) {
		if err := d.log.sync(); err != nil {
			return fmt.Errorf("save operation %q before dispatch: %w", op.ID, err)
		}
	}

	return d.Manager.Add(op)
}

// restoreOperations applies only to the snapshots loaded at startup.
// The manager can start work before the coordinator saves its first
// update. Ready therefore cannot distinguish a call yet to start from
// one that took effect just before a crash. Finish both as unknown
// without dispatching them. The coordinator records the terminal
// tool status and checkpointStore pairs it with the operation marker.
func (c *checkpointStore) restoreOperations(ctx context.Context, log *logStore, state *sessionstore.ResumeState) error {
	if cut, ok := c.Store.(*cutStore); ok {
		if err := log.open(ctx, log.id); err != nil {
			return err
		}
		state.Operations = visibleOperations(log.items, cut.cuts, state.Operations)
	}
	for i, op := range state.Operations {
		restored, err := restoreOperation(op)
		if err != nil {
			return fmt.Errorf("restore operation %q: %w", op.ID, err)
		}
		if restored.Status == op.Status {
			continue
		}
		if err := c.SaveOperation(ctx, log.id, restored); err != nil {
			return err
		}
		state.Operations[i] = restored
	}

	return nil
}

// A rewind can leave a command's first status visible but hide its
// result. Resume omits that finished operation, while the coordinator
// would dispatch it from the visible status. Restore only calls still
// open in that history, preferring newer operation records when present.
func visibleOperations(items []sessionstore.Item, cuts compaction.Cuts, pending []operation.Operation) []operation.Operation {
	open := map[operation.ID]operation.Operation{}
	for _, item := range items {
		if cuts.Hides(uint64(item.Sequence)) {
			continue
		}
		switch data := item.Data.(type) {
		case sessionstore.Fork:
			clear(open)
		case sessionstore.ToolCallStatus:
			for _, op := range data.Operations {
				if finalOperation(op.Status) {
					delete(open, op.ID)
				} else {
					open[op.ID] = op
				}
			}
		}
	}
	for _, op := range pending {
		if _, ok := open[op.ID]; ok {
			open[op.ID] = op
		}
	}

	return slices.Collect(maps.Values(open))
}

func restoreOperation(op operation.Operation) (operation.Operation, error) {
	// No desktop worker survives a restart. Record the interruption
	// before the first request, just as for Ready jobs. Otherwise the
	// prefetcher can see a pending action the new session never started.
	if (op.Status == operation.StatusAwaiting || op.Status == operation.StatusCanceling) && desktopOperation(op) {
		failed, err := operation.FailRemoteJob(op, errInterrupted)
		if err != nil {
			return op, err
		}

		return *failed.Operation, nil
	}
	if op.Status != operation.StatusReady && op.Status != operation.StatusAwaiting {
		return op, nil
	}
	switch op.Type {
	case operation.TypeShell:
		state, err := operation.DecodeShellState(op)
		if err != nil {
			return op, err
		}
		// Older journals can include the create phases. Like Ready they
		// would launch the command. Process and read_out have their own
		// safe recovery, including reading captured output after exit.
		switch state.Phase {
		case "", operation.ShellPhaseCreateDirectory, operation.ShellPhaseCreateOut, operation.ShellPhaseCreateErr:
			state.Phase = ""
			state.TerminalError, state.ErrorTruncated = operation.BoundOutput(errUnknownOutcome.Error(), op.MaxOutputLength)
			op.Status = operation.StatusFailed
			op.State, err = json.Marshal(state)
			if err != nil {
				return op, fmt.Errorf("encode interrupted command: %w", err)
			}
		}
	case operation.TypeRemoteJob:
		state, err := operation.DecodeRemoteJobState(op)
		if err != nil {
			return op, err
		}
		// These jobs only deliver a result saved in the plan.
		if state.Plan.Type == engine.GoalPlanType || state.Plan.Type == engine.QuestionPlanType {
			return op, nil
		}
		// Other handlers already report interruption on Awaiting. A
		// patch may have written any or all of its files by then.
		if op.Status == operation.StatusAwaiting && state.Plan.Type != engine.PatchPlanType {
			return op, nil
		}
		failed, err := operation.FailRemoteJob(op, errUnknownOutcome)
		if err != nil {
			return op, err
		}

		return *failed.Operation, nil
	}

	return op, nil
}
