package embedded

import (
	"context"
	"encoding/json/jsontext"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// remoteCompactor is the compaction.RemoteCompactor of one compaction: it
// sends the turn request's model and tools with the history the strategy
// gives, through the switcher, and the transport appends the trigger and
// takes the provider's item out of the answer (remotecompact.go).
type remoteCompactor struct {
	c    *compactor
	req  llm.Request
	opts llm.RequestOptions
	// latest is the compaction the view has applied, nil when none: the
	// call is pinned to the effort its covered history last set.
	latest *compaction.Record
}

func (r remoteCompactor) CompactRemote(ctx context.Context, view []llm.Item) (jsontext.Value, llm.Usage, error) {
	call := &remoteCall{}
	ctx = context.WithValue(ctx, remoteCallKey{}, call)
	if r.latest != nil {
		if effort := compaction.Configured(r.req.Input[1 : 1+r.latest.Covered]); effort != "" {
			ctx = withEffortPin(ctx, effort)
		}
	}
	resp, err := r.c.next.Respond(r.c.withItem(ctx), llm.Request{Model: r.req.Model, Input: view, Tools: r.req.Tools}, r.opts)
	if err != nil {
		return nil, llm.Usage{}, err // the coordinator's model errors read as they are
	}
	item, err := call.result()
	if err != nil {
		return nil, llm.Usage{}, err
	}

	return item, resp.Usage, nil
}

// withItem gives a request the item of the latest compaction, when it is a
// remote one, for the transport to put in place of its placeholder.
func (c *compactor) withItem(ctx context.Context) context.Context {
	c.mu.Lock()
	rec := c.record
	stale := c.stale
	c.mu.Unlock()
	if stale {
		return ctx
	}

	return withRemoteItem(ctx, rec)
}
