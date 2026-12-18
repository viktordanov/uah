package embedded

import (
	"context"
	"encoding/json/v2"
	"reflect"
	"slices"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah/internal/compaction"
	uahsession "github.com/viktordanov/uah/internal/session"
)

// forkProjection lists original session items, in the order to copy to an
// independent child. The child's own summary covers only the retained
// messages and the effort baseline. The rest are original active calls,
// outputs and later inputs, the same records replay already copies.
type forkProjection struct {
	Items   []sessionstore.Sequence
	Covered int
	Hash    string
}

func (f forkProjection) rebase(rec compaction.Record) compaction.Record {
	// This shorter covered range has no tool results, so Shape == Hash.
	rec.Covered, rec.Hash, rec.Shape = f.Covered, f.Hash, f.Hash
	return rec
}

// A remote summary depends on the original hash, a clear has its own floor,
// and a future summary rebuilds the ledger from raw tool calls.
func forkSummaryEligible(r compaction.Record) bool {
	return r.Ledger == "" && len(r.Remote) == 0 && r.Floor == 0
}

// makeForkProjection verifies the proposed history against the parent's
// actual projected input before saving it. Keep the complete history if
// work is still open at the boundary or any check is ambiguous.
func (s replaySource) makeForkProjection(ctx context.Context, d resumeData, rec compaction.Record, items []sessionstore.Item) *forkProjection {
	if !forkSummaryEligible(rec) || len(d.Recovery.Calls) > 0 || d.Visible == 0 {
		return nil
	}
	visible := d.Recovery.Input[:d.Visible]
	kept := visible[:len(visible)-1] // exclude the local summary itself
	baseline := slices.Concat(kept, d.Recovery.Input[d.Visible:d.Prefix])
	if len(baseline) == 0 {
		return nil
	}
	raw := d.Recovery.Input[d.Prefix:]
	start := activeStart(raw, items)
	if start < 0 {
		return nil
	}
	selected, ok := selectForkItems(items[:start], kept, compaction.Configured(baseline), items[start])
	if !ok {
		return nil
	}
	if !canProjectHistory(items[:start], selected) {
		return nil
	}
	selected = append(selected, items[start:]...)
	if !selfContained(selected) {
		return nil
	}
	candidate, err := s.reconstruct(ctx, selected)
	if err != nil || len(candidate.Calls) != 0 {
		return nil
	}
	hash, err := compaction.Hash(baseline)
	if err != nil {
		return nil
	}
	plan := &forkProjection{Covered: len(baseline), Hash: hash}
	actual, err := compaction.Apply(append([]llm.Item{{}}, candidate.Input...), plan.rebase(rec))
	want := slices.Concat([]llm.Item{{}}, visible, compaction.ProjectTail(raw, rec))
	if err != nil || !reflect.DeepEqual(actual, want) {
		return nil
	}
	for _, it := range selected {
		plan.Items = append(plan.Items, it.Sequence)
	}

	return plan
}

// Today's request can be identical even when a later clear, replay or
// child result would differ. Keep the whole history for pending jobs,
// earlier reports, failures (including resolved ones) or any change in
// the ordered context inputs. Plain successful shell output can go.
func canProjectHistory(original, kept []sessionstore.Item) bool {
	h := newToolHistory()
	for _, item := range original {
		if status, ok := item.Data.(sessionstore.ToolCallStatus); ok && patchRefusal(status.Status, status.Operations) {
			return false
		}
		h.record("", item)
	}
	if len(h.calls) != 0 || len(h.launches) != 0 || len(h.overlap) != 0 {
		return false
	}
	for _, event := range h.events {
		if event.FromChild || event.Exit == nil || *event.Exit != 0 {
			return false
		}
	}

	return slices.Equal(forkContextIDs(original), forkContextIDs(kept))
}

func forkContextIDs(items []sessionstore.Item) []inbox.ID {
	var ids []inbox.ID
	var tasks discoveryTasks
	for i, item := range items {
		in, ok := item.Data.(inbox.Input)
		if !ok {
			continue
		}
		disabled, count := tasks.disabled, tasks.count
		tasks.observe(i, in)
		if in.Kind == inbox.InputDeveloper || projectArchiveControl(in) || disabled != tasks.disabled || count != tasks.count || uahsession.IsReportID(string(in.ID)) {
			ids = append(ids, in.ID)
		}
	}

	return ids
}

// A kept-call window starts at a model response. With no kept calls it
// starts at the pending messages and settings just before the turn.
// A range that would split a response cannot use the bounded copy.
func activeStart(raw []llm.Item, items []sessionstore.Item) int {
	generated := 0
	for _, item := range raw {
		if modelOutput(item) {
			generated++
		}
	}
	if generated > 0 {
		for i, it := range slices.Backward(items) {
			if r, ok := it.Data.(sessionstore.ModelResponse); ok {
				generated -= len(r.Response.Output)
				if generated == 0 {
					return i
				}
				if generated < 0 {
					return -1
				}
			}
		}

		return -1
	}
	pending := len(raw)
	for i, it := range slices.Backward(items) {
		switch value := it.Data.(type) {
		case session.Turn:
			if value.EffortUpdate != "" {
				pending--
			}
		case inbox.Input:
			if value.Kind == inbox.InputExternal || value.Kind == inbox.InputDeveloper {
				pending--
			}
		default:
			return -1
		}
		if pending == 0 {
			return i
		}
	}

	return -1
}

// forkMessage matches exactly the message the ordinary builder renders.
func forkMessage(in inbox.Input) (llm.Message, bool) {
	role := llm.RoleUser
	if in.Kind == inbox.InputDeveloper {
		role = llm.RoleDeveloper
	} else if in.Kind != inbox.InputExternal {
		return llm.Message{}, false
	}
	var text string
	if json.Unmarshal(in.Payload, &text) != nil {
		return llm.Message{}, false
	}

	return llm.Message{Role: role, Text: text, Origin: in.Origin}, true
}

// selectForkItems preserves original inbox IDs, including preparation
// fingerprints and image references. A truncated message that cannot be
// matched exactly forces a complete copy.
func selectForkItems(items []sessionstore.Item, kept []llm.Item, effort llm.ReasoningEffort, first sessionstore.Item) ([]sessionstore.Item, bool) {
	var selected []sessionstore.Item
	wanted := map[llm.Message][]sessionstore.Item{}
	for _, it := range kept {
		msg, ok := it.Data.(llm.Message)
		if !ok {
			return nil, false
		}
		wanted[msg] = nil
	}
	response, _ := first.Data.(sessionstore.ModelResponse)
	var baseline, turn sessionstore.Item
	for i, it := range items {
		switch value := it.Data.(type) {
		case session.Turn:
			// A kept response needs its own turn. Without one, retain
			// the last covered turn so rewind stops before the messages
			// that the inherited summary covers. forkPoint drops the
			// requesting turn itself.
			if response.TurnID == "" || value.ID == response.TurnID {
				turn = it
			}
			if effort != "" && value.EffortUpdate == effort {
				baseline = it
			}
		case inbox.Input:
			if value.Kind == inbox.InputControl {
				if len(selected) == 0 && (projectArchiveControl(value) || firstEffort(items[i:i+1]) != "") {
					selected = append(selected, it)
				}
				continue
			}
			msg, ok := forkMessage(value)
			if !ok {
				continue
			}
			if matches, ok := wanted[msg]; ok {
				wanted[msg] = append(matches, it)
			}
		}
	}
	messages, ok := matchForkMessages(kept, wanted, turn.Sequence)
	if !ok {
		return nil, false
	}
	selected = append(selected, messages...)
	if baseline.Sequence != 0 {
		selected = append(selected, baseline)
	}
	if turn.Sequence > baseline.Sequence {
		selected = append(selected, turn)
	}

	return selected, true
}

// A summary keeps the last occurrence of each repeated message. Match
// backwards so equal messages retain their distinct original input IDs.
func matchForkMessages(kept []llm.Item, wanted map[llm.Message][]sessionstore.Item, before sessionstore.Sequence) ([]sessionstore.Item, bool) {
	messages := make([]sessionstore.Item, len(kept))
	for i, it := range slices.Backward(kept) {
		msg, _ := it.Data.(llm.Message)
		matches := wanted[msg]
		if len(matches) == 0 {
			return nil, false
		}
		messages[i] = matches[len(matches)-1]
		if messages[i].Sequence >= before {
			return nil, false // no original turn separating this message from the tail
		}
		wanted[msg] = matches[:len(matches)-1]
	}

	return messages, true
}

// selfContained rules out late statuses or responses for a dropped turn.
func selfContained(items []sessionstore.Item) bool {
	turns := map[session.TurnID]bool{}
	for _, item := range items {
		switch value := item.Data.(type) {
		case session.Turn:
			turns[value.ID] = true
		case sessionstore.ModelResponse:
			if !turns[value.TurnID] {
				return false
			}
		case sessionstore.ToolCallStatus:
			if !turns[value.TurnID] {
				return false
			}
		}
	}

	return true
}

type forkHistory struct {
	items   []sessionstore.Item
	records []compaction.Record
}

func boundedFork(ctx context.Context, store *localfile.Store, dir, parentID, callID string) (forkHistory, bool) {
	p := readPrefixFor(ctx, dir, parentID, true)
	if p == nil || p.Fork == nil || len(p.Fork.Items) == 0 {
		return forkHistory{}, false
	}
	for _, call := range p.Index.Calls {
		if call.ID == callID {
			return forkHistory{}, false
		} // ambiguous reused ID
	}
	records, _, err := summaryRecords(dir, parentID, p.key)
	if err != nil {
		return forkHistory{}, false
	}
	rec := &records[len(records)-1]
	items, err := store.CheckpointItems(ctx, p.Checkpoint, p.Fork.Items)
	if err != nil {
		return forkHistory{}, false
	}
	// Earlier checkpoints could save just the requesting turn, which
	// forkPoint removes. Never use such a plan for a new child.
	boundary := slices.IndexFunc(items, func(it sessionstore.Item) bool { return it.Kind == sessionstore.ItemTurn })
	if boundary < 0 || boundary == len(items)-1 {
		return forkHistory{}, false
	}
	items = append(items, p.Tail...)
	cut, at, err := forkPoint(items, callID)
	if err != nil || rec.At.After(at) || rec.Ledger != "" || !selfContained(items[:cut]) || callsWithoutStatus(items[:cut]) {
		return forkHistory{}, false
	}
	summary := p.Fork.rebase(*rec)

	return forkHistory{items: items[:cut], records: []compaction.Record{summary}}, true
}
