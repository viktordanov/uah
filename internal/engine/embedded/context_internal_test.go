package embedded

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"
)

func TestLastRequests_CloseBelongsToOneRun(t *testing.T) {
	t.Parallel()

	var cache lastRequests
	request := llm.Request{Input: []llm.Item{advisorMessage(llm.RoleUser, "question")}}
	answer := llm.Response{Usage: llm.Usage{InputTokens: 543}, Output: []llm.Item{advisorCall("a", toolAdvisor)}}

	run := cache.recorder("s")
	run.record(request, answer, "high", remoteItem{})
	live, ok := cache.get("s")
	require.True(t, ok)
	_, ok = cache.transcript("s", "a")
	require.True(t, ok)

	// A second startup can fail before issuing a request.
	require.NoError(t, cache.recorder("s").close())
	_, ok = cache.transcript("s", "a")
	require.True(t, ok)
	require.NoError(t, run.close())
	_, ok = cache.transcript("s", "a")
	assert.False(t, ok)
	idle, ok := cache.get("s")
	require.True(t, ok)
	assert.Nil(t, idle.live)
	assert.Equal(t, live.snapshot(), idle.snapshot())
	assert.Equal(t, int64(543), idle.input)

	next := cache.recorder("s")
	next.record(request, llm.Response{}, "low", remoteItem{})
	run.record(request, answer, "high", remoteItem{})
	require.NoError(t, run.close())
	current, ok := cache.get("s")
	require.True(t, ok)
	require.NotNil(t, current.live)
	assert.Equal(t, "low", current.live.effort)

	cache.forget("s")
	require.NoError(t, next.close())
	next.record(request, answer, "high", remoteItem{})
	_, ok = cache.get("s")
	assert.False(t, ok, "a late response cannot resurrect a forgotten session")
}
