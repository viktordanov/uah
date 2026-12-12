package embedded

import (
	"context"
	"slices"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/compaction"
)

// The coordinator commits a turn before Respond runs. A developer input
// reaches its history without rebuilding an in-flight request. Count those
// inputs in the original history, where each produces one developer item,
// so even two byte-identical baselines are distinguishable.
type clearBoundary struct {
	developers int
	last       string
}

func (b *clearBoundary) advance(item sessionstore.Item) {
	if key := contextBoundary(item); key != "" {
		b.last = key
		if item.Kind == sessionstore.ItemInput {
			b.developers++
		}
	}
}

// A clear accepted while preparation is busy takes precedence over any
// earlier pending clear. The session submits their batches in FIFO order.
// c.mu protects the reservation until it becomes an immutable job input.
type liveClear struct {
	ready     chan struct{}
	preparing int
	notes     []core.UserInput
	before    clearBoundary
}

func (c *compactor) reserveClear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.clear == nil || c.clear.ready == nil {
		c.clear = &liveClear{ready: make(chan struct{})}
	}
	c.clear.preparing++
	c.pending, c.focus = compaction.TriggerClear, ""
}

// Arm the observer before the first inbox submission can reach the store.
// A direct, synchronous Run.Clear has no reservation.
func (c *compactor) expectClear(notes []core.UserInput) (reserved, superseded bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.clear == nil {
		return false, false
	}
	c.clear.preparing--
	if c.clear.preparing > 0 {
		return true, true
	}
	c.clear.notes = notes

	return true, false
}

// Reserve the last user ID in the FIFO batch before its probes start.
// The coordinator cancels a prebuilt request before recording the new
// turn, so only the new turn may release the reservation. c.mu serializes
// a reservation against the start of an actual provider response.
type afterToolDelivery struct {
	id       string
	recorded bool
	active   int
}

func (c *compactor) reserveAfterTool(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.afterTool.active != 0 {
		return false
	}
	c.afterTool.id, c.afterTool.recorded = id, false

	return true
}

func (c *compactor) clearingLocked() bool {
	return c.pending == compaction.TriggerClear || c.job != nil && c.job.clear != nil
}

// Recheck a clear under the same lock that starts the provider response.
// A reservation can arrive while applying a prior summary or checking its
// size. Retry from the coordinator's original history and unpinned effort.
func (c *compactor) beginResponse(ctx context.Context, req llm.Request, opts llm.RequestOptions) (context.Context, []llm.Item, error) {
	for {
		fresh, err := c.awaitCompaction(ctx, req, opts)
		if err != nil {
			return ctx, nil, err
		}
		pinned, view := c.applyPinned(ctx, req.Input)
		view = includeFresh(view, fresh)
		err = c.overflow(view, req.Tools)

		c.mu.Lock()
		if c.clearingLocked() {
			c.mu.Unlock()
			continue
		}
		wait := c.afterTool.id != ""
		if err == nil {
			err = ctx.Err()
		}
		if !wait && err == nil {
			c.afterTool.active++
		}
		c.mu.Unlock()
		if wait {
			// The coordinator cancels this request before building
			// the turn with the reserved user input, or stops the run.
			<-ctx.Done()

			return ctx, nil, ctx.Err()
		}

		return pinned, view, err
	}
}

func (c *compactor) endResponse() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.afterTool.active--
}

// The coordinator continues draining the inbox while Respond waits. A
// clear waits for its developer batch. A user input needs a new turn.
func (c *compactor) recordLiveInput(_ session.ID, item sessionstore.Item) {
	if item.Kind != sessionstore.ItemInput && item.Kind != sessionstore.ItemModelResponse && item.Kind != sessionstore.ItemTurn {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	in, ok := item.Data.(inbox.Input)
	if item.Kind == sessionstore.ItemTurn && c.afterTool.recorded {
		c.afterTool.id, c.afterTool.recorded = "", false
	}
	if ok && in.Kind == inbox.InputExternal && string(in.ID) == c.afterTool.id {
		c.afterTool.recorded = true
	}
	if pending := c.clear; ok && pending != nil && pending.ready != nil && pending.preparing == 0 {
		if string(in.ID) == pending.notes[0].ID {
			pending.before = c.boundary
		}
		if string(in.ID) == pending.notes[len(pending.notes)-1].ID {
			close(pending.ready)
			pending.ready = nil
		}
	}
	c.boundary.advance(item)
}

// A turn already committed without some or all of these developer inputs
// needs them once in its model view. Never hash synthetic history: on the
// next turn (including resume) they are in the real history, after the cut.
func (g *liveClear) present(history []llm.Item) int {
	n := -g.before.developers
	for _, item := range history {
		if msg, ok := item.Data.(llm.Message); ok && msg.Role == llm.RoleDeveloper {
			n++
		}
	}

	return min(max(n, 0), len(g.notes))
}

func includeFresh(view []llm.Item, fresh []core.UserInput) []llm.Item {
	if len(fresh) == 0 {
		return view
	}
	view = slices.Grow(slices.Clip(view), len(fresh))
	for _, in := range fresh {
		view = append(view, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleDeveloper, Text: in.Text}})
	}

	return view
}

// Never hold the lock while waiting for the coordinator or preparation.
// Recheck after a running summary: a clear can have arrived during it.
func (c *compactor) awaitCompaction(ctx context.Context, req llm.Request, opts llm.RequestOptions) ([]core.UserInput, error) {
	for {
		c.mu.Lock()
		if g := c.clear; g != nil && g.ready != nil {
			ready := g.ready
			c.mu.Unlock()
			select {
			case <-ready:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if err := ctx.Err(); err != nil {
			c.mu.Unlock()
			return nil, err
		}
		job := c.startOrJoinLocked(req, opts) //nolint:contextcheck // the job deliberately outlives the request
		c.mu.Unlock()
		if job == nil {
			return nil, nil
		}
		select {
		case <-job.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if job.interrupted {
			// The stop that interrupted it cancels this request next.
			<-ctx.Done()
			return nil, ctx.Err()
		}
		c.mu.Lock()
		again := c.clearingLocked()
		c.mu.Unlock()
		if again {
			continue
		}
		if g := job.clear; g != nil {
			return g.notes[g.present(req.Input):], nil
		}

		return nil, nil
	}
}
