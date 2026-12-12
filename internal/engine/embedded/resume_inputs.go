package embedded

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
	"github.com/viktordanov/uah-core/harness/tool"
)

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

// Reread only active tool records before appending. Missing or changed
// records send the caller back to the full store while it can still do so.
func (p *restoredPrefix) readActive(ctx context.Context, store *localfile.Store) error {
	if p.Active.Start == 0 {
		return nil
	}
	if p.Active.Start > p.Cursor.Sequence || p.Cursor.Sequence != sessionstore.Sequence(len(p.Index.Offsets)) {
		return errors.New("invalid active item range")
	}
	selected := make([]sessionstore.Sequence, 0, p.Cursor.Sequence-p.Active.Start+1)
	for seq := p.Active.Start; seq <= p.Cursor.Sequence; seq++ {
		selected = append(selected, seq)
	}
	items, err := store.CheckpointItems(ctx, p.Checkpoint, selected)
	if err != nil {
		return fmt.Errorf("read active checkpoint inputs: %w", err)
	}
	p.active = items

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
