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
	visible, prefix  int
	through, startup sessionstore.Sequence
	raw              []llm.Item
}

func (s runStore) recovery() *coordinator.Recovery {
	if s.prefix == nil {
		return nil
	}
	seed := s.prefix.Recovery
	return &seed
}

func (s runStore) anchor() *resumeAnchor {
	if s.prefix == nil {
		return nil
	}
	startup := s.prefix.Cursor.Sequence
	if tail := s.prefix.Tail; len(tail) > 0 {
		startup = tail[len(tail)-1].Sequence
	}

	return &resumeAnchor{visible: s.prefix.Visible, prefix: s.prefix.Prefix, through: s.prefix.Cursor.Sequence, startup: startup}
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
	if p != nil && !w.subagent && !isSubagent(requested) && p.Resume.Snapshot.Session.ID == session.ID(requested) && p.Current(filepath.Join(dir, requested+".session.jsonl")) && p.key == summaryKey(dir, requested) && p.readActive(ctx, store) == nil {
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
	rec := c.record
	if a := c.anchor; a != nil && a.raw == nil {
		if len(input) < 1+a.prefix {
			return nil, 0, compaction.ErrMismatch
		}
		tail := input[1+a.prefix:]
		c.useProjection(rec.Current(tail))
		tail = c.record.AfterDevelopers(input[1:1+a.visible], tail)
		view := slices.Concat(input[:1+a.visible], compaction.ProjectTail(tail, *c.record))

		return view, a.prefix, nil
	}
	// Published records can be read by a concurrent remote summary.
	// Keep turn-relative markers local to this projection.
	if len(rec.ClearedResults) > 0 {
		local := *rec
		c.history.alignDesktopTail(&local, input)
		rec = &local
	}
	out, current, err := compaction.ApplyCurrent(input, rec)
	if err == nil && current != rec {
		c.useProjection(current)
	}

	return out, rec.Covered, err
}

// Restoring a reused call invalidates the last measured token total,
// including retries before the next response.
func (c *compactor) useProjection(current *compaction.Record) {
	if c.record != current {
		c.record, c.used = current, 0
	}
}

func (c *compactor) expandLocked(input []llm.Item) []llm.Item {
	if a := c.anchor; a != nil && a.raw != nil {
		return slices.Concat(input[:1], a.raw, input[1+a.prefix:])
	}
	return input
}

// A later compaction must see the original covered items and typed
// results. Recover the raw prefix once. Rebuild the receipts through
// each requesting turn only, excluding any later status or steer.
func (c *compactor) historyForSummary(ctx context.Context, input []llm.Item, ask *compactionAsk) ([]llm.Item, error) {
	c.mu.Lock()
	a := c.anchor
	if a == nil {
		c.mu.Unlock()
		return input, nil
	}
	if c.record == nil || c.record.Covered <= 0 || a.prefix < 0 || len(input) <= a.prefix || c.source.log == nil {
		c.mu.Unlock()
		return nil, compaction.ErrMismatch
	}
	rec, expand := *c.record, a.raw == nil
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
	if err := a.restoreFacts(items, ask); err != nil {
		return nil, err
	}
	if expand {
		seed, err := source.reconstruct(ctx, items[:a.through])
		if err != nil {
			return nil, err
		}
		if _, err := compaction.Apply(append([]llm.Item{input[0]}, seed.Input...), rec); err != nil {
			return nil, fmt.Errorf("replay saved summary: %w", err)
		}
		c.mu.Lock()
		a.raw = seed.Input[:rec.Covered]
		c.mu.Unlock()
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.expandLocked(input), nil
}

func (a *resumeAnchor) restoreFacts(items []sessionstore.Item, ask *compactionAsk) error {
	end := ask.cursor.Sequence
	if end == 0 || end < a.through || end > sessionstore.Sequence(len(items)) {
		return compaction.ErrMismatch
	}
	if turn, ok := items[end-1].Data.(session.Turn); !ok || turn.ID != ask.cursor.TurnID {
		return compaction.ErrMismatch
	}
	history := newToolHistory()
	if ask.history != nil {
		ask.history.mu.Lock()
		for id := range ask.history.scripted {
			history.scripted[id] = true
		}
		ask.history.mu.Unlock()
	}
	for _, item := range items[:end] {
		if item.Sequence <= a.startup {
			history.recordHistorical("", item)
			continue
		}
		if ask.history != nil {
			// A historical image request may have used a different root.
			history.workspace = ask.history.workspace
		}
		history.record("", item)
	}
	ask.history, ask.boundary = history, history.boundary()

	return nil
}
