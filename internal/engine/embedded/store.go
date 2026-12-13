package embedded

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

// runStore is the session a run records to.
// The store leaves out what the session's rewinds cut (cutStore), writes
// fewer operation records (checkpointStore), and reads the file once for
// the run's start and syncs it in groups (logStore).
type runStore struct {
	store        sessionstore.Store
	id           session.ID
	restored     sessionstore.ResumeState
	messages     []core.UserInput
	records      []compaction.Record
	cuts         compaction.Cuts
	resetContext func() string
	clearing     bool
	clearID      string
	boundary     clearBoundary
	recovery     *liveClear
	// early includes retried notifications persisted by a failed startup.
	early    []sessionstore.Item
	borrowed int // leading notifications already counted in boundary
}

// openStore opens the session store and the requested session. The run's
// effort and messages go in the session first, unless an operation is
// still to finish: the coordinator restores them with the session's unread
// inputs (a stopped run's, or a fork's inherited ones) and asks the model
// once, where it would ask at once for those alone and cancel the request
// when the inbox brought the messages. With an operation to finish, the
// messages go through the inbox, so the model is asked once its result is
// in. The run's output goes to runs/<id>/events.jsonl only: the runner's
// copy in logs/<time>.jsonl was byte for byte the same, and nothing read it.
func (w *wiring) openStore(ctx context.Context, req core.Request, messages []core.UserInput, opts engine.Options) (runStore, error) {
	store, err := localfile.New(w.l.SessionsDir)
	if err != nil {
		return runStore{}, fmt.Errorf("failed to open the session store: %w", err)
	}
	id, restored, err := openSession(ctx, store, req.SessionID)
	if err != nil {
		return runStore{}, err
	}
	log := newLogStore(store, filepath.Join(w.l.SessionsDir, string(id)+".session.jsonl"), id)
	w.closers = append(w.closers, closer{close: log.Close, saves: true}) // after the checkpoints' flush
	cut, err := withCuts(log, w.l.SessionsDir, string(id))
	if err != nil {
		return runStore{}, err
	}
	records, err := w.compactions(ctx, string(id))
	if err != nil {
		return runStore{}, err
	}
	var cuts compaction.Cuts
	if c, ok := cut.(*cutStore); ok {
		cuts = c.cuts
	}
	if err := log.open(ctx, id); err != nil {
		return runStore{}, err
	}
	var resetContext func() string
	clearID, clearing := pendingClear(log.items, cuts, records, opts)
	recovery, boundary := restoredBoundary(log.items, cuts, clearID, w.e.cfg.ContextPreparation || clearing)
	if w.e.cfg.ContextPreparation {
		w.prepared = replayWithClear(afterContextReset(log.items, cuts, records), cuts, w.ruleSource(req), recovery)
		if len(records) > 0 && len(cuts) == 0 {
			w.prepared.confirmNotices(records[len(records)-1])
		}
		var request string
		if resetBaseline(clearing, recovery) {
			// A fresh idle clear deliberately discards all prior tasks.
			request = ensureClearID(opts.ClearID)
			boundary.unanswered, boundary.anchor = 0, ""
			w.prepared.pending.tasks, w.prepared.recovered = nil, nil
		}
		messages = w.prepare(ctx, req, w.prepared, messages, request).messages
		if recovery == nil {
			clearID = replacementID(messages)
		}
	} else {
		resetContext = trackContextBoundary(log, cuts)
		if !resetBaseline(clearing, recovery) {
			prior := replayPrepared(afterContextReset(log.items, cuts, records), cuts)
			if w.e.cfg.retirePrior(req, prior) {
				messages = append(prior.withdrawRules(nil), messages...)
			}
		} else {
			messages, clearID = boundary.separateIdle(messages, opts.ClearID)
		}
	}
	// A fork can inherit a prepared parent even when preparation is
	// disabled in the child's settings.
	if note := w.forkNote(req, messages); note != "" && !clearing {
		messages = append([]core.UserInput{{ID: uuid.NewString(), Text: note, Role: core.RoleDeveloper}}, messages...)
	}
	var early []sessionstore.Item
	var borrowed int
	if !slices.ContainsFunc(restored.Operations, func(op operation.Operation) bool { return !finalOperation(op.Status) }) {
		early, messages, err = retryWakes(ctx, cut, id, restored.ExternalInputIDs, messages)
		if err != nil {
			return runStore{}, err
		}
		borrowed = len(early)
		first := log.AddObserver(func(_ session.ID, it sessionstore.Item) {
			early = append(early, it)
		})
		err = w.recordInputs(ctx, log, id, messages, req.Effort)
		log.RemoveObserver(first)
		if err != nil {
			return runStore{}, err
		}
	}
	ck := &checkpointStore{Store: cut}
	w.closers = append(w.closers, closer{close: func() error { return ck.flush(context.WithoutCancel(ctx)) }, saves: true}) // after the coordinator

	return runStore{store: ck, id: id, restored: restored, early: early, borrowed: borrowed, messages: messages, records: records, cuts: cuts, resetContext: resetContext, boundary: boundary, clearing: clearing, clearID: clearID, recovery: recovery}, nil
}

// recordInputs puts the run's effort and messages in the session, as the
// inbox would.
func (w *wiring) recordInputs(ctx context.Context, store sessionstore.Store, id session.ID, messages []core.UserInput, effort string) error {
	control, err := w.openingSettings(effort)
	inputs := []inbox.Input{control}
	for _, m := range messages {
		in, merr := messageInput(m)
		inputs, err = append(inputs, in), errors.Join(err, merr)
	}
	for _, in := range inputs {
		if err == nil {
			err = store.AppendInput(ctx, id, in)
		}
	}
	if err != nil {
		return fmt.Errorf("failed to record the run's messages: %w", err)
	}

	return nil
}

// firstEffort is the effort of the session's first settings among items, a
// fork's inherited ones included; "" when it has none.
func firstEffort(items []sessionstore.Item) llm.ReasoningEffort {
	for _, it := range items {
		in, ok := it.Data.(inbox.Input)
		if !ok || in.Kind != inbox.InputControl {
			continue
		}
		msg, err := in.DecodeControlMessage()
		if settings, ok := msg.Parameters.(inbox.Settings); err == nil && ok {
			return settings.ReasoningEffort
		}
	}

	return ""
}

// openSession resumes the session, or creates it when it does not exist.
func openSession(ctx context.Context, store *localfile.Store, requested string) (session.ID, sessionstore.ResumeState, error) {
	id := session.ID(strings.TrimSpace(requested))
	if id == "" {
		id = session.ID(uuid.NewString())
	}
	restored, err := store.Resume(ctx, id)
	if err == nil {
		return id, restored, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", sessionstore.ResumeState{}, fmt.Errorf("failed to open session %q: %w", id, err)
	}
	snapshot, err := store.Create(ctx, id)
	if err != nil {
		return "", sessionstore.ResumeState{}, fmt.Errorf("failed to create session %q: %w", id, err)
	}

	return id, sessionstore.ResumeState{Snapshot: snapshot}, nil
}
