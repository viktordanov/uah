package embedded

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"

	"github.com/viktordanov/uah-core/harness/coordinator"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah/internal/compaction"
)

// resumeAnchor translates between the coordinator's small projected
// prefix and the original item numbering in durable compaction records.
// Protected by compactor.mu. raw is loaded only for a later compaction.
type resumeAnchor struct {
	visible, prefix int
	through         sessionstore.Sequence
	raw             []llm.Item
}

func (s runStore) recovery() *coordinator.Recovery {
	if s.prefix == nil {
		return nil
	}
	seed := s.prefix.Recovery
	return &seed
}

// A projected history cannot be paired with a different compaction
// record. After opening the store, fail the run rather than mixing a
// stale prefix with full replay. A new open can recover from the log.
func (s runStore) compactionState(log compaction.Log, dir string) ([]compaction.Record, int, compaction.Cuts, error) {
	if s.prefix != nil {
		if s.prefix.key == "" {
			return nil, 0, nil, compaction.ErrMismatch
		}
		records, _, err := summaryRecords(dir, string(s.id), s.prefix.key)

		return records, 0, nil, err
	}
	records, corrupt, err := log.Records()
	if err != nil {
		return nil, 0, nil, err
	}
	cuts, err := compaction.OpenRewinds(dir, string(s.id)).Records()

	return records, corrupt, cuts, err
}

func (s runStore) anchor() *resumeAnchor {
	if s.prefix == nil {
		return nil
	}
	return &resumeAnchor{visible: s.prefix.Visible, prefix: s.prefix.Prefix, through: s.prefix.Cursor.Sequence}
}

func (p *restoredPrefix) head() logHead {
	h := newLogHead(nil)
	h.seq, h.last = p.Cursor.Sequence, p.Cursor.TurnID
	for _, turn := range p.Index.Turns {
		h.turns[turn] = true
	}
	for _, turn := range p.Index.Responded {
		h.responded[turn] = true
	}
	for _, call := range p.Index.Calls {
		h.statuses[[2]string{string(call.Turn), call.ID}] = true
	}
	for _, op := range p.Index.Operations {
		h.ops[op.ID] = operation.Operation{Type: op.Type, Version: op.Version}
	}
	h.addItems(p.Tail)

	return h
}

// openHistory gets the initial validation keys and startup metadata.
// The normal localfile Items method always exposes the complete log.
func (l *logStore) openHistory(ctx context.Context) (logHead, []sessionstore.Item, error) {
	if p := l.prefix; p != nil {
		if !p.Current(l.path) {
			return logHead{}, nil, fmt.Errorf("session %q changed before open", l.id)
		}
		items := make([]sessionstore.Item, 0, len(p.Metadata)+len(p.Tail))
		items = append(items, p.Metadata...)

		return p.head(), append(items, p.Tail...), nil
	}
	items, err := allItems(ctx, l.Store, l.id)
	if err != nil {
		return logHead{}, nil, err
	}

	return newLogHead(items), items, nil
}

func (w *wiring) resumeSession(ctx context.Context, store *localfile.Store, requested string) (session.ID, sessionstore.ResumeState, *restoredPrefix, error) {
	p, _ := w.l.Checkpoint.(*restoredPrefix)
	w.l.Checkpoint = nil
	dir := w.l.SessionsDir
	if p != nil && p.Resume.Snapshot.Session.ID == session.ID(requested) && p.Current(filepath.Join(dir, requested+".session.jsonl")) && p.key == summaryKey(dir, requested) && p.readInputs(ctx, store, w.e.cfg.ContextPreparation) == nil {
		return session.ID(requested), p.Resume, p, nil
	}
	id, state, err := openSession(ctx, store, requested)

	return id, state, nil, err
}

func (c *compactor) savePrefix(ctx context.Context, cursor localfile.Cursor) {
	if c.source.log == nil || cursor.Sequence == 0 || len(c.cuts) != 0 {
		return
	}
	if err := c.source.save(ctx, cursor); err != nil && c.logger != nil {
		c.logger.LogAttrs(ctx, slog.LevelDebug, "checkpoint unavailable, using session replay", slog.String("error", err.Error()))
	}
}

// An ordinary resumed request only needs to apply the saved tail rules.
// An effort update kept for routing is not transmitted a second time.
func (c *compactor) projectLocked(input []llm.Item) ([]llm.Item, int, error) {
	if c.record == nil {
		return nil, 0, compaction.ErrMismatch
	}
	rec := *c.record
	if a := c.anchor; a != nil && a.raw == nil {
		if len(input) < 1+a.prefix {
			return nil, 0, compaction.ErrMismatch
		}
		view := slices.Concat(input[:1+a.visible], compaction.ProjectTail(input[1+a.prefix:], rec))
		return view, a.prefix, nil
	}
	out, err := compaction.Apply(input, rec)

	return out, rec.Covered, err
}

func (c *compactor) expandLocked(input []llm.Item) []llm.Item {
	if a := c.anchor; a != nil && a.raw != nil {
		return slices.Concat(input[:1], a.raw, input[1+a.prefix:])
	}
	return input
}

// A later compaction must see exactly the same covered items, calls and
// boundaries as a full replay. Reconstruct them from the log once, with
// the current tools. Do not recast a summary as historical user input.
func (c *compactor) historyForSummary(ctx context.Context, input []llm.Item) ([]llm.Item, error) {
	c.mu.Lock()
	a := c.anchor
	if a != nil && (c.record == nil || c.record.Covered <= 0 || a.prefix < 0 || len(input) <= a.prefix || c.source.log == nil) {
		c.mu.Unlock()

		return nil, compaction.ErrMismatch
	}
	if a == nil || a.raw != nil {
		out := c.expandLocked(input)
		c.mu.Unlock()
		return out, nil
	}
	rec := *c.record
	c.mu.Unlock()
	source := c.source
	store, err := localfile.New(filepath.Dir(source.log.path))
	if err != nil {
		return nil, fmt.Errorf("reopen summary history: %w", err)
	}
	items, err := allItems(ctx, store, source.log.id)
	if err != nil {
		return nil, err
	}
	if sessionstore.Sequence(len(items)) < a.through {
		return nil, compaction.ErrMismatch
	}
	seed, err := source.reconstruct(ctx, items[:a.through])
	if err != nil {
		return nil, err
	}
	if _, err := compaction.Apply(append([]llm.Item{input[0]}, seed.Input...), rec); err != nil {
		return nil, fmt.Errorf("replay saved summary: %w", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	a.raw = seed.Input[:rec.Covered]

	return c.expandLocked(input), nil
}
