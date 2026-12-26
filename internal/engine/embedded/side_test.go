package embedded

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

func TestAnswerSideCodexBoundedAndIndependent(t *testing.T) {
	t.Parallel()

	env := harnesstest.NewEnv(t)
	e := New(Config{Provider: "openai-codex", StateDir: env.StateDir, Getenv: env.Getenv})
	srv := fakellm.New(t,
		fakellm.Reply{Text: "a" + strings.Repeat("🍋", engine.SideAnswerBytes), TurnState: "ignore this"},
		fakellm.Reply{Fail: 400, FailBody: "echo private prompt"},
		fakellm.Reply{Text: "ignored", Calls: []fakellm.Call{{Name: "Bash", Args: "{}"}}},
		fakellm.Reply{Text: strings.Repeat("x", sideResponseBytes+1)},
	)
	ask := func(ctx context.Context) (string, error) {
		return e.AnswerSide(ctx, "openai-codex", srv.URL, "gpt-test", engine.SideInput{Question: "private prompt"})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := ask(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, srv.Requests())
	a, err := ask(t.Context())
	require.NoError(t, err)
	assert.LessOrEqual(t, len(a), engine.SideAnswerBytes)
	assert.True(t, strings.HasSuffix(a, "…") && utf8.ValidString(a))
	for _, name := range []string{"provider echo", "unsolicited tool", "oversized response"} {
		a, err = ask(t.Context())
		require.Error(t, err, "%s returned %d bytes after %d requests", name, len(a), len(srv.Requests()))
		assert.Empty(t, a)
		assert.NotContains(t, err.Error(), "private prompt")
	}
	reqs := srv.Requests()
	require.Len(t, reqs, 4)
	for i, req := range reqs {
		assert.Zero(t, srv.Arrivals()[i].Socket)
		assert.Empty(t, req.CacheKey)
		assert.Empty(t, req.Tools)
		assert.Empty(t, req.TurnState)
		assert.Equal(t, []string{"private prompt"}, req.UserTexts)
	}
	_, err = os.Stat(env.StateDir)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestSideInputBounds(t *testing.T) {
	t.Parallel()

	for _, in := range []engine.SideInput{
		{}, {Question: strings.Repeat("q", engine.SideQuestionBytes+1)},
		{Question: "\xff"},
		{Question: "q", Pairs: []engine.SideMessage{{Text: ""}, {Text: "a", Assistant: true}}},
		{Question: "q", Pairs: []engine.SideMessage{{Text: strings.Repeat("q", engine.SideQuestionBytes+1)}, {Text: "a", Assistant: true}}},
		{Question: "q", Pairs: []engine.SideMessage{{Text: "q"}, {Text: strings.Repeat("a", engine.SideAnswerBytes+1), Assistant: true}}},
		{Question: "q", Pairs: []engine.SideMessage{{Text: "q"}}},
		{Question: "q", Pairs: []engine.SideMessage{{Text: "a", Assistant: true}, {Text: "q"}}},
		{Question: "q", Pairs: make([]engine.SideMessage, engine.SideMessages+2)},
		{Question: "q", Excerpt: make([]engine.SideMessage, engine.SideExcerptMessages+1)},
		{Question: "q", Excerpt: []engine.SideMessage{{Text: strings.Repeat("x", engine.SideExcerptBytes+1)}}},
		{Question: "q", Pairs: []engine.SideMessage{{Text: strings.Repeat("x", engine.SideHistoryBytes)}, {Text: "a", Assistant: true}}},
	} {
		_, err := sideInput(in)
		assert.Error(t, err)
	}
}

func TestSideFullBudgetOnWire(t *testing.T) {
	t.Parallel()

	input := engine.SideInput{Question: strings.Repeat("q", engine.SideQuestionBytes)}
	for i := range engine.SideExcerptMessages {
		input.Excerpt = append(input.Excerpt, engine.SideMessage{Assistant: i%2 == 1, Text: strings.Repeat("e", engine.SideExcerptBytes/engine.SideExcerptMessages)})
	}
	for i := range engine.SideMessages {
		n := engine.SideHistoryBytes / engine.SideMessages
		if i == engine.SideMessages-1 {
			n += engine.SideHistoryBytes % engine.SideMessages
		}
		input.Pairs = append(input.Pairs, engine.SideMessage{Assistant: i%2 == 1, Text: strings.Repeat("p", n)})
	}
	request := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		request <- payload
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintln(w, `data: {"type":"response.completed","response":{"id":"r","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}}`)
		_, _ = fmt.Fprintln(w)
	}))
	defer server.Close()
	env := harnesstest.NewEnv(t)
	e := New(Config{Provider: "openai-codex", StateDir: env.StateDir, Getenv: env.Getenv})
	got, err := e.AnswerSide(t.Context(), "openai-codex", server.URL, "gpt-test", input)
	require.NoError(t, err)
	require.Equal(t, "ok", got)
	raw := <-request
	var req struct {
		Input    []json.RawMessage `json:"input"`
		Tools    []json.RawMessage `json:"tools"`
		CacheKey string            `json:"prompt_cache_key"`
		Store    bool              `json:"store"`
	}
	require.NoError(t, json.Unmarshal(raw, &req))
	require.Empty(t, req.Tools)
	require.Empty(t, req.CacheKey)
	require.False(t, req.Store)
	require.Contains(t, string(req.Input[len(req.Input)-1]), input.Question)
	const textBytes = engine.SideExcerptBytes + engine.SideHistoryBytes + engine.SideQuestionBytes
	require.GreaterOrEqual(t, len(raw), textBytes)
	require.Less(t, len(raw), textBytes+4096, "plain ASCII fixture contains only bounded text and protocol fields")
	t.Logf("%d bytes of text in %d request bytes", textBytes, len(raw))
}

func TestSideResponseWireLimit(t *testing.T) {
	t.Parallel()

	payload := strings.Repeat("a", sideResponseBytes+1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/declared":
			w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
		case "/exact":
			_, _ = io.WriteString(w, payload[:sideResponseBytes])
			return
		default:
			w.(http.Flusher).Flush()
		}
		_, _ = io.WriteString(w, payload)
	}))
	defer server.Close()
	wire := sideTransport{base: server.Client().Transport}
	for _, name := range []string{"declared", "chunked", "exact"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/"+name, nil)
		require.NoError(t, err)
		resp, err := wire.RoundTrip(req)
		if name == "declared" {
			if resp != nil {
				_ = resp.Body.Close()
			}
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		n, err := io.Copy(io.Discard, resp.Body)
		require.NoError(t, resp.Body.Close())
		require.EqualValues(t, sideResponseBytes, n)
		if name == "exact" {
			require.NoError(t, err)
		} else {
			require.Error(t, err, "an oversized body is not a successful EOF")
		}
	}
}
