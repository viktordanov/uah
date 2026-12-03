package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/compaction/evalrun"
)

// TestPromptedSummaries_EachStrategysOwnPrompt: --chain gives a strategy
// with its own prompt (S4, S5) summaries cached and written with that
// prompt, not the ordinary one.
func TestPromptedSummaries_EachStrategysOwnPrompt(t *testing.T) {
	strategies := evalrun.ChainStrategies()
	var asked []string
	closed := 0
	live := func(prompt string) (compaction.Summarizer, func() error, error) {
		asked = append(asked, prompt)

		return func(context.Context, []llm.Item) (compaction.Summary, error) { return compaction.Summary{}, nil },
			func() error { closed++; return nil }, nil
	}
	prompted, closeAll, err := promptedSummaries(strategies, "cache", live)
	require.NoError(t, err)
	n := 0
	for _, s := range strategies {
		if s.Prompt == "" {
			continue
		}
		n++
		sums := prompted[s.Prompt]
		require.NotNil(t, sums, s.Name)
		assert.Equal(t, s.Prompt, sums.Prompt, s.Name)
		assert.Equal(t, "cache", sums.Dir)
		assert.NotNil(t, sums.Live, s.Name)
	}
	assert.Positive(t, n, "some chained strategies have their own prompt")
	assert.Len(t, asked, len(prompted), "one live summarizer per prompt")
	closeAll()
	assert.Equal(t, len(prompted), closed)
}
