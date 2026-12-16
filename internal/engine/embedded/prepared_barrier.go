package embedded

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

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
	stable     string // last boundary outside the current task’s rewindable updates
	// Live external inputs since the most recent response, and the last
	// durable boundary before the first of them.
	unanswered int
	anchor     string
}

// Match replay and live delivery. A claimed request can be canceled,
// so only a recorded response consumes the outstanding user inputs.
func (b *clearBoundary) observeTask(item sessionstore.Item, in inbox.Input) {
	if item.Kind == sessionstore.ItemModelResponse {
		b.unanswered, b.anchor = 0, ""
	} else if item.Kind == sessionstore.ItemInput && in.Kind == inbox.InputExternal {
		if b.unanswered == 0 {
			b.anchor = b.stable
		}
		b.unanswered++
	}
}

func (b *clearBoundary) advance(item sessionstore.Item) {
	key := contextBoundary(item)
	if key == "" {
		return
	}
	b.last = key
	if in, ok := item.Data.(inbox.Input); ok {
		b.developers++
		// prefix leaves these updates with their pending task. Rewind
		// can cut them without invalidating the covered clear.
		if taskRule(in) != "" {
			return
		}
	}
	b.stable = key
}

// A clear accepted while preparation is busy takes precedence over any
// earlier pending clear. The session submits their batches in FIFO order.
// c.mu protects the reservation until it becomes an immutable job input.
type liveClear struct {
	ready     chan struct{}
	preparing int
	notes     []core.UserInput
	before    clearBoundary
	idle      bool // recovered idle clear, whose marker covers all earlier users
}

func (c *compactor) reserveClear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidateDesktop()
	if c.clear == nil || c.clear.ready == nil {
		c.clear = &liveClear{ready: make(chan struct{})}
	}
	c.clear.preparing++
	c.pending, c.focus, c.pendingClearID = compaction.TriggerClear, "", ""
}

// Arm the observer before the first inbox submission can reach the store.
// An unprepared run can recover an older cut but has no reservation.
// Leave its boundary in place and let the caller request the newer ID.
func (c *compactor) expectClear(notes []core.UserInput) (reserved, superseded bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.clear == nil || c.clear.preparing == 0 {
		return false, false
	}
	c.clear.preparing--
	if c.clear.preparing > 0 {
		return true, true
	}
	c.clear.notes = notes

	return true, false
}

// Wait for every remaining user in the reserved batch. Each ID stays
// reserved from acceptance through the turn that includes it, unless
// the session withdraws that input before delivery.
type afterToolDelivery struct {
	pending map[string]reservedInput
	ready   chan struct{}
	active  <-chan struct{} // cancellation of the current provider request
	session bool            // a session loop acknowledges TurnStarted
	refused bool
	turnID  string
	turn    chan struct{}
}

type reservedInput struct {
	developer bool
	recorded  bool
}

// Developer notes travel with the next user message but cannot request
// a turn. They must not hold the current request once that user is gone.
func (d *afterToolDelivery) waitingForUser() bool {
	for _, in := range d.pending {
		if !in.developer {
			return true
		}
	}

	return false
}

// A failure can produce no ToolFinished event for a reused ID. Don't let
// the provider outrun the session's last chance to reserve the batch. The
// coordinator can still receive steers and cancel this request meanwhile.
func (c *compactor) turnReady(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := &c.afterTool; d.turn != nil && d.turnID == id {
		close(d.turn)
		d.turn = nil
	}
}

func (c *compactor) reserveAfterTool(batch []core.UserInput) bool {
	// Only a user message requests a turn. A trailing developer note
	// would wait forever if the coordinator had drained the user first.
	if len(batch) == 0 || batch[len(batch)-1].Role == core.RoleDeveloper {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	d := &c.afterTool
	if d.active != nil {
		select {
		case <-d.active: // a canceled provider may still be unwinding
		default:
			return false
		}
	}
	pending := make(map[string]reservedInput, len(batch))
	for _, in := range batch {
		_, duplicate := pending[in.ID]
		_, reserved := d.pending[in.ID]
		if in.ID == "" || duplicate || reserved {
			return false
		}
		pending[in.ID] = reservedInput{developer: in.Role == core.RoleDeveloper}
	}
	if d.ready == nil {
		d.pending = pending
		d.ready = make(chan struct{})
	} else {
		maps.Copy(d.pending, pending)
	}

	return true
}

func (c *compactor) withdrawAfterTool(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := &c.afterTool
	if in, ok := d.pending[id]; ok && !in.recorded {
		delete(d.pending, id)
		if !d.waitingForUser() {
			close(d.ready)
			d.pending, d.ready = nil, nil
		}
	}
}

func (c *compactor) recordAfterTool(_ session.ID, item sessionstore.Item) {
	if status, ok := item.Data.(sessionstore.ToolCallStatus); ok {
		if c.afterTool.session && status.Status.Error != "" && len(status.Operations) == 0 {
			c.mu.Lock()
			c.afterTool.refused = true
			c.mu.Unlock()
		}
		return
	}
	if item.Kind != sessionstore.ItemTurn && item.Kind != sessionstore.ItemInput {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	d := &c.afterTool
	if turn, ok := item.Data.(session.Turn); ok && d.refused {
		d.turnID, d.turn = string(turn.ID), make(chan struct{})
		d.refused = false
	}
	if d.ready == nil {
		return
	}
	if item.Kind == sessionstore.ItemTurn {
		for id, in := range d.pending {
			if in.recorded {
				delete(d.pending, id)
			}
		}
		if !d.waitingForUser() {
			// The coordinator cancels the old request before this
			// turn. Only the new turn may reach the provider.
			d.pending, d.ready = nil, nil
		}
	}
	if in, ok := item.Data.(inbox.Input); ok && (in.Kind == inbox.InputExternal || in.Kind == inbox.InputDeveloper) {
		if entry, reserved := d.pending[string(in.ID)]; reserved {
			entry.recorded = true
			d.pending[string(in.ID)] = entry
		}
	}
}

func (c *compactor) clearingLocked() bool {
	return c.pending == compaction.TriggerClear || c.job != nil && c.job.clearing
}

type permissionsPreparedKey struct{}

var errDesktopHeld = errors.New("desktop follow-up superseded before admission")

// Recheck a clear under the same lock that starts the provider response.
// A reservation can arrive while applying a prior summary or checking its
// size. Retry from the coordinator's original history and unpinned effort.
// Keep the projected history for measurement before a live permission
// correction can insert a message in the middle of the retained prefix.
func (c *compactor) beginResponse(ctx context.Context, req llm.Request, opts llm.RequestOptions) (context.Context, llm.Request, []llm.Item, error) {
	for {
		fresh, err := c.awaitCompaction(ctx, req, opts)
		if err != nil {
			return ctx, llm.Request{}, nil, err
		}
		pinned, view := c.applyPinned(ctx, req.Input)
		base := req
		base.Input = compaction.ProjectGoalSkills(includeFresh(view, fresh))
		candidate := base
		permissions := c.next != nil && c.next.permissions != nil
		if permissions {
			pinned = context.WithValue(pinned, permissionsPreparedKey{}, true)
		}
		retry, err := c.claimResponse(ctx, func() error {
			if r := currentProgress(ctx); r != nil && r.discardedOnly {
				// Consume the discarded deadlines on this local response.
				// Unlike a superseded request, there is nothing to rebuild.
				return errDesktopHeld
			}
			if permissions {
				candidate = c.next.permissions(pinned, base)
			}

			return c.overflow(candidate.Input, candidate.Tools)
		})
		if !retry {
			return pinned, candidate, base.Input, err
		}
	}
}

// Keep any freshly prepared clear notes when an entire batch is
// withdrawn. Only a newer clear requires rebuilding the pinned view.
func (c *compactor) claimResponse(ctx context.Context, prepare func() error) (bool, error) {
	for {
		// A withdrawn batch can release this request under a new policy.
		// Render and measure it again, discarding the previous estimate.
		err := ctx.Err()
		if err == nil {
			err = prepare()
		}
		unlock, admissionErr := lockScriptAdmission(ctx)
		if unlock == nil {
			if admissionErr != nil {
				return false, admissionErr
			}
			continue
		}
		if err == nil {
			err = admissionErr
		}
		wait, retry, err := c.tryClaimResponse(ctx, err)
		unlock()
		if wait == nil {
			return retry, err
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

func (c *compactor) tryClaimResponse(ctx context.Context, err error) (wait <-chan struct{}, retry bool, failure error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.clearingLocked() {
		return nil, true, nil
	}
	if c.clearErr != nil {
		return nil, false, c.clearErr
	}
	if c.afterTool.turn != nil {
		return c.afterTool.turn, false, nil
	}
	if c.afterTool.ready != nil {
		return c.afterTool.ready, false, nil
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		c.afterTool.active = ctx.Done()
		if c.scopes != nil {
			c.scopes.claim()
		}
	}

	return nil, false, err
}

func (c *compactor) endResponse(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// The coordinator cancels the previous request before starting
	// another. Its late return cannot release the replacement.
	if c.afterTool.active == ctx.Done() {
		c.afterTool.active = nil
	}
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
	if c.scopes != nil {
		c.scopes.observe(item)
	}
	c.boundary.observeTask(item, in)
	if item.Kind == sessionstore.ItemModelResponse && c.clear != nil {
		c.clear.before.unanswered = 0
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

// Once a job starts, a cut without a new batch came from the journal.
func (g *liveClear) recovered() bool { return g != nil && len(g.notes) == 0 }

func (c *compactor) clearRequest(req *compaction.Request, g *liveClear) {
	if g.recovered() {
		// A recovered marker is already in the coordinator's history.
		req.Input = g.prefix(req.Input)
		req.ResetContext = g.before.anchor
	} else if c.resetContext != nil {
		req.ResetContext = c.resetContext()
	} else if g != nil && g.before.unanswered > 0 {
		req.Input = g.prefix(req.Input)
		req.ResetContext = g.before.anchor
	} else if g != nil && g.present(req.Input) == 0 {
		// Built before the baseline. Add the fresh notes only in the model view.
		req.ResetContext = g.before.last
	}
}

// A rebuild may already include some or all of the new baseline.
// Cover only the prefix preceding the first unanswered steer, so
// later inputs, a retry and replay all see the same clear record.
func (g *liveClear) prefix(input []llm.Item) []llm.Item {
	end := len(input)
	developers := g.before.developers
	for i, item := range input {
		if msg, ok := item.Data.(llm.Message); ok && msg.Role == llm.RoleDeveloper {
			if developers == 0 {
				if g.idle {
					// Include the baseline so even a trailing unanswered user
					// before it is covered. Every later task stays in the tail.
					return input[:i+1]
				}
				end = i

				break
			}
			developers--
		}
	}
	pending := g.before.unanswered
	for i := end - 1; i > 0 && pending > 0; i-- {
		if compaction.IsUserMessage(input[i]) {
			pending--
			end = i
		}
	}

	// Include skills and scoped developer notes in the tail. Only
	// superseded notices will be removed when the baseline arrives.
	return input[:min(len(input), 1+compaction.Coverable(input[:end]))]
}

func includeFresh(view []llm.Item, fresh []core.UserInput) []llm.Item {
	if len(fresh) == 0 {
		return view
	}
	view = slices.Grow(slices.Clip(view), len(fresh))
	for _, in := range fresh {
		view = append(view, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleDeveloper, Text: in.Text}})
	}

	return compaction.LiveClearTail(view)
}

// Never hold the lock while waiting for the coordinator or preparation.
// Recheck after a running summary: a clear can have arrived during it.
func (c *compactor) awaitCompaction(ctx context.Context, req llm.Request, opts llm.RequestOptions) ([]core.UserInput, error) {
	// The coordinator cancels an older request before recording a new turn.
	// Check cancellation after capturing the turn boundary, before starting work.
	cursor, _ := ctx.Value(requestCursor{}).(localfile.Cursor)
	boundary := c.history.boundary()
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
		// The original waiter may already have been canceled by a
		// steer. Its replacement must observe the same failed clear.
		if err := c.clearErr; err != nil && !c.clearingLocked() {
			c.mu.Unlock()
			return nil, err
		}
		job := c.startOrJoinLocked(currentProgress(ctx), req, opts, boundary, cursor) //nolint:contextcheck // the job deliberately outlives the request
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
		again, failure := c.clearingLocked(), c.clearErr
		history := req.Input
		if job.clear != nil {
			history = c.expandLocked(history)
		}
		c.mu.Unlock()
		if again {
			continue
		}
		if failure != nil {
			return nil, failure
		}
		if g := job.clear; g != nil {
			return g.notes[g.present(history):], nil
		}

		return nil, nil
	}
}
