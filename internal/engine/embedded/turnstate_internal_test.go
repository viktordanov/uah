package embedded

import (
	"context"
	"encoding/base64"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/testing/fakellm"
)

// TestTurnState_SharedByTheRunsClients: a run's clients share its turn
// state, so a request on the priority client, after /fast, carries the
// token the other client's answer brought.
func TestTurnState_SharedByTheRunsClients(t *testing.T) {
	t.Parallel()

	srv := fakellm.New(t, fakellm.Reply{Text: "candidate", TurnState: "ignore"}, fakellm.Reply{Text: "a", TurnState: "ts-1"}, fakellm.Reply{Text: "b", TurnState: "ts-2"})
	claims := `{"exp":` + strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10) + `,"https://api.openai.com/auth":{"chatgpt_account_id":"acct-1"}}`
	env := map[string]string{"OPENAI_CODEX_ACCESS_TOKEN": "x." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".y"}
	state := new(atomic.Pointer[string])
	for i, tier := range []string{"", "", tierPriority} {
		c, err := codexClient(ClientConfig{BaseURL: srv.URL, MaxAttempts: 1, ServiceTier: tier, Getenv: func(k string) string { return env[k] }, turnState: state})
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close() })
		ctx := t.Context()
		if i == 0 {
			ctx = context.WithValue(ctx, backgroundKey{}, true)
		}
		_, err = c.Respond(ctx, llm.Request{
			Model: llm.Model{ID: "m"},
			Input: []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "hi"}}},
		}, llm.RequestOptions{})
		require.NoError(t, err)
	}
	reqs := srv.Requests()
	require.Len(t, reqs, 3)
	assert.Empty(t, reqs[0].TurnState)
	assert.Empty(t, reqs[1].TurnState)
	assert.Equal(t, "ts-1", reqs[2].TurnState)
}
