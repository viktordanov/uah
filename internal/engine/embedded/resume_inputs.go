package embedded

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
	"github.com/viktordanov/uah-core/harness/tool"
)

// Reapply the same bounded input lookback after a tail arrives. An
// oversized input still consumes a position. It consumes no byte budget,
// so even an older input can become eligible on a later resume.
const (
	recentInputLimit = 128
	recentInputBytes = 1 << 20
)

type recentInput struct {
	Sequence sessionstore.Sequence
	Bytes    int
}

func recentPositions(items []sessionstore.Item) []recentInput {
	var positions []recentInput
	for _, it := range slices.Backward(items) {
		in, ok := it.Data.(inbox.Input)
		if !ok || in.Kind != inbox.InputExternal {
			continue
		}
		positions = append(positions, recentInput{Sequence: it.Sequence, Bytes: len(in.Payload)})
		if len(positions) == recentInputLimit {
			break
		}
	}

	return positions
}

func (p *restoredPrefix) recentSelection() []sessionstore.Sequence {
	count, budget := recentInputLimit, recentInputBytes
	for _, in := range recentPositions(p.Tail) {
		count--
		if in.Bytes <= budget {
			budget -= in.Bytes
		}
	}
	var selected []sessionstore.Sequence
	for _, in := range p.Recent[:min(count, len(p.Recent))] {
		if in.Bytes <= budget {
			selected = append(selected, in.Sequence)
			budget -= in.Bytes
		}
	}

	return selected
}

// Active tool outputs may change with the current renderer or sandbox.
// Keep positions for the short suffix of original records and reconstruct
// its outputs on the next run. A boundary crossing a dropped call uses
// the complete history if this independent reconstruction differs.
type activeRecords struct {
	Start sessionstore.Sequence
	Turn  session.TurnID
}

func (a activeRecords) withTurn(items []sessionstore.Item) []sessionstore.Item {
	if a.Turn == "" {
		return items
	}
	turn := sessionstore.Item{Kind: sessionstore.ItemTurn, Data: session.Turn{ID: a.Turn, Type: session.TurnRegular}}

	return append([]sessionstore.Item{turn}, items...)
}

func (s replaySource) indexActive(ctx context.Context, d *resumeData, items []sessionstore.Item) error {
	raw := d.Recovery.Input[d.Prefix:]
	if !slices.ContainsFunc(raw, func(it llm.Item) bool { return it.Type == llm.ItemToolResult }) {
		return nil
	}
	start := activeStart(raw, items)
	if start < 0 {
		return errors.New("active tool result has no replay boundary")
	}
	d.Active.Start = items[start].Sequence
	if response, ok := items[start].Data.(sessionstore.ModelResponse); ok {
		d.Active.Turn = response.TurnID
	}
	active := d.Active.withTurn(items[start:])
	if !selfContained(active) {
		return errors.New("active results overlap the covered history")
	}
	rendered, err := s.reconstruct(ctx, active)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(rendered.Input, raw) {
		return errors.New("active tool results require complete replay")
	}
	d.Recovery.Input = d.Recovery.Input[:d.Prefix]

	return nil
}

// readInputs runs before any append. A missed range or a changed file
// sends the caller back to the full store while it can still do so.
func (p *restoredPrefix) readInputs(ctx context.Context, store *localfile.Store, prepared bool) error {
	var selected []sessionstore.Sequence
	if prepared {
		selected = p.recentSelection()
	}
	recent := len(selected)
	if p.Active.Start != 0 {
		if p.Active.Start > p.Cursor.Sequence || p.Cursor.Sequence != sessionstore.Sequence(len(p.Index.Offsets)) {
			return errors.New("invalid active item range")
		}
		for seq := p.Active.Start; seq <= p.Cursor.Sequence; seq++ {
			selected = append(selected, seq)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	items, err := store.CheckpointItems(ctx, p.Checkpoint, selected)
	if err != nil {
		return fmt.Errorf("read checkpoint inputs: %w", err)
	}
	p.Metadata = append(p.Metadata, items[:recent]...)
	slices.SortFunc(p.Metadata, func(a, b sessionstore.Item) int { return cmp.Compare(a.Sequence, b.Sequence) })
	p.active = items[recent:]

	return nil
}

func (p *restoredPrefix) renderActive(ctx context.Context, tools tool.Registry) error {
	if p.Active.Start == 0 {
		return nil
	}
	source := replaySource{tools: tools}
	active, err := source.reconstruct(ctx, p.Active.withTurn(p.active))
	if err != nil {
		return fmt.Errorf("restore active tool results: %w", err)
	}
	p.active = nil
	p.Recovery.Input = append(p.Recovery.Input, active.Input...)

	return nil
}
