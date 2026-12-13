package llmcall_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/llm/clients/openai"

	"github.com/viktordanov/uah/internal/llmcall"
	"github.com/viktordanov/uah/testing/fakellm"
)

func client(t *testing.T, srv *fakellm.Server) llm.Adapter {
	t.Helper()
	attempts := 1
	c, err := openai.NewClient(openai.Config{APIKey: "test-key", BaseURL: srv.URL, MaxAttempts: &attempts})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })

	return c
}

func TestCall_SendsMessagesAndReturnsText(t *testing.T) {
	srv := fakellm.New(t, fakellm.Reply{Text: "the summary"})
	res, err := llmcall.Call(context.Background(), client(t, srv), llmcall.Request{
		Model: "gpt-test", Effort: llm.ReasoningEffortLow, Instructions: "Be brief.",
		Input: []llm.Item{llmcall.Message(llm.RoleUser, "first"), llmcall.Message(llm.RoleUser, "second")},
	})
	require.NoError(t, err)
	assert.Equal(t, "the summary", res.Text)
	assert.Equal(t, int64(100), res.Usage.InputTokens)
	reqs := srv.Requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "gpt-test", reqs[0].Model)
	assert.Equal(t, "low", reqs[0].Effort)
	assert.Equal(t, "Be brief.", reqs[0].System)
	assert.Equal(t, []string{"first", "second"}, reqs[0].UserTexts)
	assert.Empty(t, reqs[0].Tools)
}

func TestCall_NoText(t *testing.T) {
	srv := fakellm.New(t, fakellm.Reply{Commands: []string{"ls"}})
	_, err := llmcall.Call(context.Background(), client(t, srv), llmcall.Request{
		Model: "gpt-test", Input: []llm.Item{llmcall.Message(llm.RoleUser, "hi")},
	})
	require.ErrorIs(t, err, llmcall.ErrNoText)
}

func TestCall_Timeout(t *testing.T) {
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	srv := fakellm.New(t, fakellm.Reply{Text: "late", Gate: gate})
	start := time.Now()
	_, err := llmcall.Call(context.Background(), client(t, srv), llmcall.Request{
		Model: "gpt-test", Input: []llm.Item{llmcall.Message(llm.RoleUser, "hi")}, Timeout: 200 * time.Millisecond,
	})
	require.Error(t, err)
	assert.Less(t, time.Since(start), 10*time.Second)
}

func TestCall_ToolCalls(t *testing.T) {
	srv := fakellm.New(t, fakellm.Reply{Calls: []fakellm.Call{{Name: "exec_command", Args: `{"cmd":"ls"}`}}})
	res, err := llmcall.Call(context.Background(), client(t, srv), llmcall.Request{
		Model: "gpt-test", Input: []llm.Item{llmcall.Message(llm.RoleUser, "hi")},
		Tools: []llm.Tool{{Type: llm.ToolFunction, Name: "exec_command", Parameters: map[string]any{"type": "object"}}},
	})
	require.NoError(t, err, "a call is an answer when the request offers tools")
	require.Len(t, res.Calls, 1)
	assert.Equal(t, `{"cmd":"ls"}`, res.Calls[0].Arguments)
	assert.NotEmpty(t, res.Output)
	assert.Equal(t, []string{"exec_command"}, srv.Requests()[0].ToolNames)
}

// deadline records the deadline of the last call's context.
type deadline struct {
	at  time.Time
	set bool
}

func (d *deadline) Respond(ctx context.Context, _ llm.Request, _ llm.RequestOptions) (llm.Response, error) {
	d.at, d.set = ctx.Deadline()

	return llm.Response{Output: []llm.Item{llmcall.Message(llm.RoleAssistant, "ok")}}, nil
}

func TestCall_Deadline(t *testing.T) {
	d := &deadline{}
	_, err := llmcall.Call(context.Background(), d, llmcall.Request{})
	require.NoError(t, err)
	require.True(t, d.set)
	assert.WithinDuration(t, time.Now().Add(llmcall.DefaultTimeout), d.at, time.Minute, "DefaultTimeout when none is set")

	_, err = llmcall.Call(context.Background(), d, llmcall.Request{Timeout: -time.Second})
	require.NoError(t, err)
	assert.True(t, d.set, "a timeout that ran out is not no deadline")

	_, err = llmcall.Call(context.Background(), d, llmcall.Request{Timeout: time.Second, NoDeadline: true})
	require.NoError(t, err)
	assert.False(t, d.set, "NoDeadline sets none")
}

func TestCall_OverflowLlamaCPP(t *testing.T) {
	body := `{"error":{"code":400,"message":"request (288800 tokens) exceeds the available context size (102400 tokens), try increasing it","type":"exceed_context_size_error","n_prompt_tokens":288800,"n_ctx":102400}}`
	srv := fakellm.New(t,
		fakellm.Reply{Fail: 400, FailBody: body},
		fakellm.Reply{Fail: 400, FailCode: "context_length_exceeded"},
	)

	_, err := llmcall.Call(context.Background(), client(t, srv), llmcall.Request{
		Model: "gpt-test", Input: []llm.Item{llmcall.Message(llm.RoleUser, "hi")},
	})
	require.ErrorIs(t, err, llmcall.ErrContextWindow)
	// 96000 * 102400 * 8 / (288800 * 10) = 27231 < 72000 (96000 * 3 / 4)
	assert.Equal(t, int64(27231), llmcall.NextBudget(96_000, err))

	_, genericErr := llmcall.Call(context.Background(), client(t, srv), llmcall.Request{
		Model: "gpt-test", Input: []llm.Item{llmcall.Message(llm.RoleUser, "hi")},
	})
	require.ErrorIs(t, genericErr, llmcall.ErrContextWindow)
	assert.Equal(t, int64(72_000), llmcall.NextBudget(96_000, genericErr))
}

func TestCall_OverflowTypeWithoutCounts(t *testing.T) {
	srv := fakellm.New(t, fakellm.Reply{Fail: 400, FailBody: `{"error":{"message":"input too large","type":"exceed_context_size_error"}}`})
	_, err := llmcall.Call(t.Context(), client(t, srv), llmcall.Request{
		Model: "gpt-test", Input: []llm.Item{llmcall.Message(llm.RoleUser, "hi")},
	})
	require.ErrorIs(t, err, llmcall.ErrContextWindow)
	assert.Equal(t, int64(72_000), llmcall.NextBudget(96_000, err))
}

func TestNextBudget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		detail string
		want   int64
	}{
		{"message only", "request (200 tokens) exceeds the available context size (100 tokens)", 38_400},
		{"counts only", `{"n_ctx": 100, "n_prompt_tokens": 200}`, 38_400},
		{"small overflow", `{"n_ctx": 99, "n_prompt_tokens": 100}`, 72_000},
		{"missing count", `{"n_ctx": 100}`, 72_000},
		{"inconsistent", `{"n_ctx": 100, "n_prompt_tokens": 90}`, 72_000},
		{"invalid number", `{"n_ctx": 1.5, "n_prompt_tokens": 200}`, 72_000},
		{"out of range", `{"n_ctx": 100, "n_prompt_tokens": 999999999999999999999}`, 72_000},
		{"large counts", `{"n_ctx": 1000000000000000, "n_prompt_tokens": 2000000000000000}`, 38_400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, llmcall.NextBudget(96_000, errors.New(tc.detail)))
		})
	}
}
