package evalrun

import (
	"context"
	"fmt"
	"math"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah/internal/compaction"
	uahsession "github.com/viktordanov/uah/internal/session"
)

// estimates are what the engine knows to estimate a session's requests
// (compaction.Estimator): the session's model, the reasoning tokens each
// response reported, and the tool tokens the responses reported, by the
// sequence of the response that reported them. The capture runs on its
// own model and tools, so they come from the session's files.
type estimates struct {
	model    string
	reasoned compaction.Reasoned
	tools    []toolsAt
}

type toolsAt struct {
	seq    uint64
	tokens int64
}

// readEstimates reads them from the session's files in dir, as the engine
// reads its store when a run starts (lastUsage).
func readEstimates(ctx context.Context, dir, id string) (estimates, error) {
	sc, _, err := uahsession.ReadSidecar(dir, id)
	if err != nil {
		return estimates{}, err
	}
	store, err := localfile.New(dir)
	if err != nil {
		return estimates{}, fmt.Errorf("failed to open the session store: %w", err)
	}
	out := estimates{reasoned: compaction.Reasoned{}}
	if sc.Settings != nil {
		out.model = sc.Settings.Model
	}
	after := sessionstore.BeforeFirst
	for {
		page, err := store.Items(ctx, session.ID(id), after, math.MaxInt)
		if err != nil {
			return estimates{}, fmt.Errorf("failed to read session %s: %w", id, err)
		}
		for _, item := range page.Items {
			if r, ok := item.Data.(sessionstore.ModelResponse); ok {
				out.reasoned.Add(r.Response.Output, r.Response.Usage)
				if n, ok := compaction.ReportedToolTokens(r.Response.Usage); ok {
					out.tools = append(out.tools, toolsAt{uint64(item.Sequence), n})
				}
			}
		}
		if !page.More {
			return out, nil
		}
		after = page.NextAfter
	}
}

// at is the estimator for a request after the item seq that offers tools:
// the tool tokens the last response before it reported, else the tools'
// estimate.
func (e estimates) at(seq uint64, tools []llm.Tool) compaction.Estimator {
	est := compaction.Estimator{Model: e.model, Reasoned: e.reasoned, Tools: compaction.ToolTokens(tools)}
	for _, t := range e.tools {
		if t.seq > seq {
			break
		}
		est.Tools = t.tokens
	}

	return est
}
