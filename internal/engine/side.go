package engine

import "context"

// SideMessage is text only. It has no item, run or session identifier.
type SideMessage struct {
	Assistant bool
	Text      string
}

// SideInput holds a frozen excerpt of the main conversation, earlier
// complete pairs from the open panel, and one new question.
type SideInput struct {
	Excerpt, Pairs []SideMessage
	Question       string
}

// The total retained input budget is separate from the transport limit.
// No limit is in runes. A large paste must not pin a large byte buffer.
const (
	SideExcerptMessages = 6
	SideExcerptBytes    = 12 << 10
	SideHistoryBytes    = 32 << 10
	SideQuestionBytes   = 4 << 10
	SideAnswerBytes     = 8 << 10
	SideMessages        = 12
)

// SideResponder is optional. It can only answer a one-shot question.
// There is no operation on which to fork, resume, queue or call tools.
type SideResponder interface {
	AnswerSide(ctx context.Context, provider, baseURL, model string, in SideInput) (string, error)
}
