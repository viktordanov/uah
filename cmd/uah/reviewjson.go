package main

import (
	"cmp"
	"strings"

	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/codereview"
)

// reviewJSON is `uah review --json`: Codex's review output (the findings,
// the verdict, its explanation, and the confidence), with how the review
// ended and what it ran on and used, its tokens in `usage` as uah exec
// --json reports a model response's.
type reviewJSON struct {
	codereview.Output

	Target         string              `json:"target"`
	Validity       codereview.Validity `json:"validity"`
	ValidityReason string              `json:"validity_reason,omitempty"`
	RawResponse    string              `json:"raw_response"`
	// Instructions are the user's: the custom instructions, or those
	// that went with the target.
	Instructions string           `json:"instructions,omitempty"`
	Status       string           `json:"status"` // ok, interrupted, or failed
	Error        string           `json:"error,omitempty"`
	Limit        string           `json:"limit,omitempty"` // time or token: the limit that stopped it
	Model        string           `json:"model"`
	Effort       string           `json:"effort"`
	DurationMS   int64            `json:"duration_ms"`
	Usage        stream.TokensDTO `json:"usage"`
	// SessionID is the session the findings wait in (uah exec -s
	// continues it), left out when none keeps them, and ReviewerSessionID
	// the reviewer's own, once it opened.
	SessionID         string `json:"session_id,omitempty"`
	ReviewerSessionID string `json:"reviewer_session_id,omitempty"`
}

func (o *reviewOutput) document() reviewJSON {
	f, t := o.finished, o.finished.Tokens
	doc := reviewJSON{
		Target: o.target.TargetHint(), Instructions: strings.TrimSpace(o.target.Instructions), Status: "ok", Error: f.Err, Limit: string(f.Limit), Model: o.started.Model, Effort: o.started.Effort,
		DurationMS: f.At.Sub(o.started.At).Milliseconds(), Output: f.Output,
		Validity: cmp.Or(f.Output.Validity, codereview.Unavailable), ValidityReason: f.Output.ValidityReason, RawResponse: f.Output.RawResponse,
		SessionID: o.sessionID,
		Usage: stream.TokensDTO{
			Input: t.InputTokens, CachedInput: t.CachedInputTokens, CacheWriteInput: t.CacheWriteInputTokens,
			Output: t.OutputTokens, Reasoning: t.ReasoningTokens,
		},
	}
	switch {
	case f.Interrupted:
		doc.Status = "interrupted"
	case f.Err != "":
		doc.Status = "failed"
	}
	if doc.Findings == nil {
		doc.Findings = []codereview.Finding{}
	}
	doc.ReviewerSessionID = o.reviewerID

	return doc
}
