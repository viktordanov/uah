package embedded

import (
	"context"
	"net/http/httptrace"
	"sync"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
)

// ResumeTurn records a single foreground request. Ready is the attempt
// start after encoding and any body rewrite. Connected and Written track
// the last send, since a refused upgrade can precede an HTTP request.
type ResumeTurn struct {
	Started, Restored, Encoding, Ready time.Time
	Connected, Written, Text           time.Time
	Checkpoint, Reused, OK             bool
	Attempts                           int
	Bytes, BodyBytes                   int64
}

// ResumeProbe observes an otherwise unmodified session. It wraps the
// actual engine and its provider instead of replacing their transports.
type ResumeProbe struct {
	*Engine
	mu    sync.Mutex
	turns []*ResumeTurn
}

// TraceResume installs the probe on a fresh isolated engine before open.
// The test has one session and submits its turns in sequence.
func TraceResume(e *Engine) *ResumeProbe {
	p := &ResumeProbe{Engine: e}
	for i, provider := range e.cfg.Providers {
		e.cfg.Providers[i].NewClient = func(cfg ClientConfig) (Client, error) {
			client, err := provider.NewClient(cfg)
			if err != nil {
				return nil, err
			}
			return resumeClient{client, p}, nil
		}
	}
	return p
}

func (p *ResumeProbe) Start(ctx context.Context, req core.Request, opts engine.Options, sink core.Sink) (engine.Run, error) {
	turn := &ResumeTurn{Started: time.Now()}
	p.mu.Lock()
	p.turns = append(p.turns, turn)
	p.mu.Unlock()
	// The same checkpoint witness as WatchCheckpointRestores. Start
	// returns after the hook ran, before the queued user input is sent.
	hook := func(w *wiring, a *agent) {
		if w.e == p.Engine {
			a.compactor.mu.Lock()
			hit := a.compactor.anchor != nil
			a.compactor.mu.Unlock()
			p.mu.Lock()
			turn.Restored, turn.Checkpoint = time.Now(), hit
			p.mu.Unlock()
		}
	}
	previous := onStart.Swap(&hook)
	defer onStart.Store(previous)
	return p.Engine.Start(ctx, req, opts, func(event core.Event) {
		p.mu.Lock()
		switch ev := event.(type) {
		case engine.TextDelta:
			if turn.Text.IsZero() && ev.Text != "" {
				turn.Text = ev.At
			}
		case core.RunFinished:
			turn.OK = ev.Result.Status == core.StatusOK
		}
		p.mu.Unlock()
		sink(event)
	})
}

func (p *ResumeProbe) Turns() []ResumeTurn {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]ResumeTurn, len(p.turns))
	for i, turn := range p.turns {
		out[i] = *turn
	}
	return out
}

type resumeClient struct {
	Client
	p *ResumeProbe
}

func (c resumeClient) Respond(ctx context.Context, r llm.Request, opts llm.RequestOptions) (llm.Response, error) {
	p := c.p
	p.mu.Lock()
	if len(p.turns) == 0 {
		p.mu.Unlock()
		return c.Client.Respond(ctx, r, opts)
	}
	turn := p.turns[len(p.turns)-1]
	turn.Encoding = time.Now()
	p.mu.Unlock()
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			p.mu.Lock()
			turn.Connected, turn.Reused = time.Now(), info.Reused
			p.mu.Unlock()
		},
		WroteRequest: func(httptrace.WroteRequestInfo) {
			p.mu.Lock()
			turn.Written = time.Now()
			p.mu.Unlock()
		},
	}
	response, err := c.Client.Respond(httptrace.WithClientTrace(ctx, trace), r, opts)
	if call, ok := ctx.Value(callKey{}).(*modelCall); ok {
		call.mu.Lock()
		attempt := call.a
		call.mu.Unlock()
		p.mu.Lock()
		turn.Ready, turn.Attempts = attempt.At, attempt.Attempt
		turn.Bytes, turn.BodyBytes = attempt.SentBytes, attempt.BodyBytes
		p.mu.Unlock()
	}
	return response, err
}
