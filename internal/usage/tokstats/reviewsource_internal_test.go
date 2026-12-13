package tokstats

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uah/internal/session"
)

func TestReviewSource(t *testing.T) {
	assert.Equal(t, SourceReview, sourceOf(session.Sidecar{Review: true, Source: session.SourceSubagent}))
	assert.Equal(t, SourceExec, sourceOf(session.Sidecar{Source: session.SourceReview}), "the CLI parent is not a reviewer")
}
