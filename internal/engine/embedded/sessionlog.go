package embedded

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
)

var (
	// syncWindow is how long a record that does not need a sync waits for
	// one.
	syncWindow = 100 * time.Millisecond
	// sessionSyncs counts the session files' syncs, for the perf harness.
	sessionSyncs atomic.Int64
	// onSync, when set, gets the size of the file each sync made durable.
	onSync func(path string, size int64)

	errLogClosed = errors.New("the session file is closed")
)

// SessionSyncs is how many times the engine has synced a session file.
func SessionSyncs() int64 { return sessionSyncs.Load() }

// logStore is the run's session store with uah's own write path: it
// appends the lines localfile's Append methods and SaveOperation write,
// byte for byte, but where localfile syncs the file after each, it syncs
// only before a record a crash must not lose is reported written, and
// covers every record before it with that sync (group commit). Reads go
// to localfile, which reads the file, so they see every record written.
// See docs/design/state.md.
//
// A record is written at once, so a crash of the process loses nothing.
// A failure of the system loses the records after the last sync; on Darwin
// a sync is a write barrier (syncLog), so it can also lose some before it,
// but only a tail: no record or effect written after a sync survives
// without the records before it. The file is synced before the call
// returns after:
//   - an operation state that is not terminal: the write-ahead point of
//     the operation's next step, or a command's process group and exit
//     code, which a resume and the harness read;
//   - a tool status that ends an operation other than a command, whose
//     result a resume from the state before would not have (a command's
//     exit code is in read_out);
//   - a model response, which either ends the turn or can start
//     pre-tool hooks as soon as the observers receive it.
//
// Any other record is synced with the next of those, within syncWindow,
// or at Close. A caller that needs a sync while another runs waits for
// it, and the next one covers both.
//
// It refuses what localfile would refuse on the way to a line its reader
// could not apply: a turn out of order, a response or status for a turn
// not the session's own, a state for an unknown operation.
//
// Its one read of the file, at the first write or read, builds that check
// and serves the usage seed's and the coordinator's restore's pages, where
// localfile decodes the whole file per page and again for its first
// append. The items it writes join them, until it has served a page: the
// next item it writes sends later reads to the file.
type logStore struct {
	*localfile.Store

	path string
	id   session.ID
	now  func() time.Time

	mu        sync.Mutex
	f         *os.File
	size      int64 // the bytes written
	head      logHead
	prefix    *restoredPrefix
	observers map[sessionstore.ObserverID]sessionstore.Observer
	order     []sessionstore.ObserverID
	timer     *time.Timer
	closed    bool
	items     []sessionstore.Item // the history, while pages come from it
	served    bool                // a page came from items
	err       error               // a write or sync failed: the file's end is unknown

	syncMu  sync.Mutex
	synced  int64 // written through this offset, ordered on Darwin
	flushed int64 // written through this offset, flushed from the drive's cache

	// flushCalls flushes a response with calls, whose PreToolUse or
	// PermissionRequest hooks can have effects before dispatch.
	flushCalls bool
}

// syncMode is when write syncs a record.
type syncMode int

const (
	syncLater   syncMode = iota // with the next sync, within syncWindow
	syncOrdered                 // before write returns: a barrier on Darwin
	syncFlushed                 // before write returns, flushed from the drive's cache
)

// operationSync is when an operation state is synced: a nonterminal one
// before the save returns.
func operationSync(status operation.Status) syncMode {
	if finalOperation(status) {
		return syncLater
	}

	return syncOrdered
}

func newLogStore(store *localfile.Store, path string, id session.ID) *logStore {
	return &logStore{Store: store, path: path, id: id, now: time.Now, observers: map[sessionstore.ObserverID]sessionstore.Observer{}}
}

func (l *logStore) AddObserver(o sessionstore.Observer) sessionstore.ObserverID {
	id := uuid.New()
	l.observers[id], l.order = o, append(l.order, id)

	return id
}

func (l *logStore) RemoveObserver(id sessionstore.ObserverID) {
	delete(l.observers, id)
	l.order = slices.DeleteFunc(l.order, func(o sessionstore.ObserverID) bool { return o == id })
}

func (l *logStore) AppendInput(ctx context.Context, id session.ID, in inbox.Input) error {
	return l.append(ctx, id, sessionstore.ItemInput, in, syncLater, func(*logHead) error { return in.Validate() }) // localfile's message
}

func (l *logStore) AppendTurn(ctx context.Context, id session.ID, t session.Turn) error {
	return l.append(ctx, id, sessionstore.ItemTurn, t, syncLater, func(h *logHead) error {
		if _, exists := h.turns[t.ID]; t.ID == "" || exists || t.PreviousTurnID != h.last {
			return fmt.Errorf("append turn %q after %q to session %q, whose last turn is %q: %w", t.ID, t.PreviousTurnID, id, h.last, fs.ErrInvalid)
		}
		h.turns[t.ID], h.last = true, t.ID

		return nil
	})
}

func (l *logStore) AppendModelResponse(ctx context.Context, id session.ID, r sessionstore.ModelResponse) error {
	// A call's PreToolUse hooks can start as soon as the observers get the
	// response, and their effects can land on another drive.
	mode := syncOrdered
	if l.flushCalls && slices.ContainsFunc(r.Response.Output, func(it llm.Item) bool { return it.Type == llm.ItemToolCall }) {
		mode = syncFlushed
	}

	return l.append(ctx, id, sessionstore.ItemModelResponse, r, mode, func(h *logHead) error {
		if !h.turns[r.TurnID] || h.responded[r.TurnID] {
			return fmt.Errorf("append model response for turn %q: %w", r.TurnID, fs.ErrInvalid)
		}
		h.responded[r.TurnID] = true

		return nil
	})
}

func (l *logStore) AppendToolCallStatus(ctx context.Context, id session.ID, s sessionstore.ToolCallStatus) error {
	ops := s.Operations
	mode := syncLater
	if slices.ContainsFunc(ops, func(op operation.Operation) bool { return op.Type != operation.TypeShell && finalOperation(op.Status) }) {
		mode = syncOrdered
	}

	return l.append(ctx, id, sessionstore.ItemToolCallStatus, s, mode, func(h *logHead) error {
		key := [2]string{string(s.TurnID), s.CallID}
		if !h.turns[s.TurnID] || s.CallID == "" {
			return fmt.Errorf("append tool-call status for turn %q and call %q: %w", s.TurnID, s.CallID, fs.ErrInvalid)
		}
		if h.statuses[key] {
			return nil
		}
		for _, op := range ops {
			if _, exists := h.ops[op.ID]; exists {
				return fmt.Errorf("initialize operation %q: %w", op.ID, fs.ErrExist)
			}
		}
		h.init(key, ops)

		return nil
	})
}

func (l *logStore) SaveOperation(ctx context.Context, id session.ID, v operation.Operation) error {
	return l.write(ctx, id, func(h *logHead, enc *localfile.LogEncoder) error {
		if known, ok := h.ops[v.ID]; !ok || known.Type != v.Type || known.Version != v.Version {
			return fmt.Errorf("save operation %q in session %q: unknown, or its type or version changed: %w", v.ID, id, fs.ErrInvalid)
		}

		return enc.WriteOperation(v)
	}, operationSync(v.Status))
}

// append writes the item; check refuses it or records it in the head,
// once the item is encoded.
func (l *logStore) append(ctx context.Context, id session.ID, kind sessionstore.ItemKind, data any, mode syncMode, check func(*logHead) error) error {
	var item sessionstore.Item
	err := l.write(ctx, id, func(h *logHead, enc *localfile.LogEncoder) error {
		item = sessionstore.Item{Sequence: h.seq + 1, RecordedAt: l.now().UTC(), Kind: kind, Data: data}
		if err := enc.WriteItem(item); err != nil {
			return err
		}
		if err := check(h); err != nil {
			return err
		}
		h.seq++
		if l.served {
			l.items = nil
		} else if l.items != nil {
			l.items = append(l.items, item)
		}

		return nil
	}, mode)
	if err != nil {
		return err
	}
	for _, o := range l.order {
		l.observers[o](id, item)
	}

	return nil
}

// write appends the line record makes, and syncs the file as mode says or
// schedules a sync.
func (l *logStore) write(ctx context.Context, id session.ID, record func(*logHead, *localfile.LogEncoder) error, mode syncMode) error {
	if err := context.Cause(ctx); err != nil {
		return err // as localfile returns it
	}
	l.mu.Lock()
	err := l.open(ctx, id)
	// Complete one record before changing the file. A failed encoding must
	// leave the next append and its sequence number intact.
	var line bytes.Buffer
	if err == nil {
		err = record(&l.head, localfile.NewLogEncoder(&line))
	}
	if err == nil {
		var n int
		n, err = l.f.Write(line.Bytes())
		l.size += int64(n)
		if err != nil {
			l.err = fmt.Errorf("failed to append to the session file: %w", err)
		}
	}
	if err == nil && mode == syncLater && l.timer == nil {
		l.timer = time.AfterFunc(syncWindow, func() { _ = l.sync() })
	}
	f, want := l.f, l.size
	l.mu.Unlock()
	if err == nil && mode != syncLater {
		err = l.syncThrough(f, want, mode == syncFlushed)
	}

	return err
}

// Items serves the run's session from the items read at the start, until
// they are stale.
func (l *logStore) Items(ctx context.Context, id session.ID, after sessionstore.Sequence, limit int) (sessionstore.Page, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if id == l.id && limit > 0 && !l.served && !l.closed {
		if err := l.open(ctx, id); err != nil {
			return sessionstore.Page{}, err
		}
	}
	if id != l.id || limit <= 0 || l.items == nil {
		return l.Store.Items(ctx, id, after, limit) // localfile's errors pass through
	}
	l.served = true
	// A checkpoint supplies sparse metadata followed by contiguous tail items.
	start := sort.Search(len(l.items), func(i int) bool { return l.items[i].Sequence > after })
	rest := l.items[start:]
	n := min(limit, len(rest))
	if n > 0 {
		after = rest[n-1].Sequence
	}

	return sessionstore.Page{Items: append([]sessionstore.Item(nil), rest[:n]...), NextAfter: after, More: n < len(rest)}, nil
}

// sync makes every record written so far durable, unless a sync that
// started after the last of them has done so.
func (l *logStore) sync() error { return l.syncAll(false) }

// flush syncs like sync, but with a full flush of the drive's cache
// (F_FULLFSYNC on Darwin), not a barrier. It is the write-ahead point before
// a call's effects, which can land on another drive than the session file,
// such as a workspace on an external disk, where a barrier orders nothing.
func (l *logStore) flush() error { return l.syncAll(true) }

func (l *logStore) syncAll(full bool) error {
	l.mu.Lock()
	want, f, err := l.size, l.f, l.err
	l.mu.Unlock()
	if err != nil || f == nil {
		return err
	}

	return l.syncThrough(f, want, full)
}

// A timer or another writer can finish a sync while we wait. Check both
// its error and the durable offset under the lock: a later successful
// fsync cannot repair an earlier writeback failure.
func (l *logStore) syncThrough(f *os.File, want int64, full bool) error {
	l.syncMu.Lock()
	defer l.syncMu.Unlock()
	l.mu.Lock()
	if err := l.err; err != nil || l.synced >= want && (!full || l.flushed >= want) {
		l.mu.Unlock()
		return err
	}
	upto := l.size
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	l.mu.Unlock()
	sync := syncLog
	if full {
		sync = (*os.File).Sync
	}
	if err := sync(f); err != nil {
		l.mu.Lock()
		l.err = fmt.Errorf("failed to sync the session file: %w", err)
		l.mu.Unlock()

		return l.err
	}
	l.synced = upto
	if full {
		l.flushed = upto
	}
	sessionSyncs.Add(1)
	if onSync != nil {
		onSync(l.path, upto)
	}

	return nil
}

// Close syncs the file and closes it.
func (l *logStore) Close() error {
	err := l.sync()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if l.f != nil {
		err = errors.Join(err, l.f.Close())
	}
	l.f, l.closed = nil, true

	return err
}

// logHead is what the writer checks a record against: the items'
// sequence, the turns (true for the session's own, after its last fork),
// and the session's own responses, statuses, and operations.
type logHead struct {
	seq       sessionstore.Sequence
	last      session.TurnID
	turns     map[session.TurnID]bool
	responded map[session.TurnID]bool
	statuses  map[[2]string]bool
	ops       map[operation.ID]operation.Operation
}

func newLogHead(items []sessionstore.Item) logHead {
	h := logHead{turns: map[session.TurnID]bool{}}
	h.reset()
	h.addItems(items)
	return h
}

func (h *logHead) addItems(items []sessionstore.Item) {
	for _, it := range items {
		h.seq = it.Sequence
		switch d := it.Data.(type) {
		case session.Turn:
			h.turns[d.ID], h.last = true, d.ID
		case sessionstore.ModelResponse:
			h.responded[d.TurnID] = true
		case sessionstore.ToolCallStatus:
			if key := [2]string{string(d.TurnID), d.CallID}; !h.statuses[key] {
				h.init(key, d.Operations)
			}
		case sessionstore.Fork:
			h.reset()
		}
	}
}

// reset leaves the turns so far to the parent, as a fork does.
func (h *logHead) reset() {
	for id := range h.turns {
		h.turns[id] = false
	}
	h.responded, h.statuses, h.ops = map[session.TurnID]bool{}, map[[2]string]bool{}, map[operation.ID]operation.Operation{}
}

// init records the first status of a call and the operations it starts.
func (h *logHead) init(key [2]string, ops []operation.Operation) {
	h.statuses[key] = true
	for _, op := range ops {
		h.ops[op.ID] = operation.Operation{Type: op.Type, Version: op.Version}
	}
}
