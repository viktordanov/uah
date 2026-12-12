package embedded

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/llm/responsesapi"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A failed manual compaction checks overflow after rewriting the request
// and before contacting the provider. Reserve the clear in exactly that gap.
func TestPreparedContextClearBeforeProvider(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	reply := make(chan struct{})
	finish := sync.OnceFunc(func() { close(reply) })
	defer finish()
	srv := fakellm.New(t, fakellm.Reply{Text: "done", Gate: reply})
	client, err := newClient(remoteHTTPClient(nil, 0), ClientConfig{MaxAttempts: 1}, responsesapi.Config{
		Endpoint: srv.URL + "/responses", Headers: map[string][]string{headerContentType: {contentJSON}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return client, nil })
	require.NoError(t, err)
	msg := func(role llm.Role, text string) llm.Item {
		return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
	}
	input := []llm.Item{msg(llm.RoleSystem, "system"), msg(llm.RoleDeveloper, "obsolete guidance"), msg(llm.RoleUser, "prior task"), msg(llm.RoleAssistant, "prior reply")}
	record, err := compaction.NewRecord(input, "old summary", compaction.TriggerManual, "m", time.Now())
	require.NoError(t, err)
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	var once sync.Once
	c := &compactor{
		ctx: ctx, next: sw, log: compaction.OpenLog(t.TempDir(), "s"), emit: func(core.Event) {},
		record: &record, pending: compaction.TriggerManual,
		boundary: clearBoundary{developers: 1, last: "response:old"},
		before:   func(context.Context, compaction.Trigger) error { return errors.New("stop summary") },
		windows: func(string) (int64, bool) {
			once.Do(func() { close(entered); <-release })
			return 100_000, true
		},
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.Respond(ctx, llm.Request{Model: llm.Model{ID: "m"}, Input: input}, llm.RequestOptions{})
		done <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("overflow was not reached")
	}

	c.reserveClear()
	note := contextMessage("fresh guidance", "workspace", "permissions", "project")
	reserved, superseded := c.expectClear([]core.UserInput{note})
	require.True(t, reserved)
	require.False(t, superseded)
	in, err := messageInput(note)
	require.NoError(t, err)
	c.recordLiveInput("s", sessionstore.Item{Kind: sessionstore.ItemInput, Data: in})
	resume()
	select {
	case <-srv.Seen():
	case err := <-done:
		t.Fatalf("no provider request: %v", err)
	case <-ctx.Done():
		t.Fatal("provider request timed out")
	}
	requests := srv.Requests()
	require.Len(t, requests, 1)
	assert.Empty(t, requests[0].UserTexts)
	assert.Equal(t, []string{note.Text}, requests[0].DeveloperTexts)
	finish()
	require.NoError(t, <-done)
	records, corrupt, err := c.log.Records()
	require.NoError(t, err)
	require.Zero(t, corrupt)
	require.Len(t, records, 1)
	assert.Equal(t, compaction.TriggerClear, records[0].Trigger)
	assert.Equal(t, "response:old", records[0].ResetContext)
	after, err := compaction.Apply(input, records[0])
	require.NoError(t, err, "a retry must cover the original history")
	assert.Equal(t, input[:1], after)
}
