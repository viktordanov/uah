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
	"github.com/viktordanov/uah/internal/contextprep"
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

func TestPreparedContextRebuiltLiveClear(t *testing.T) {
	for _, rebuilt := range []bool{false, true} {
		srv := fakellm.New(t, fakellm.Reply{Text: "ok"})
		client, err := newClient(remoteHTTPClient(nil, 0), ClientConfig{MaxAttempts: 1}, responsesapi.Config{Endpoint: srv.URL + "/responses", Headers: map[string][]string{headerContentType: {contentJSON}}})
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })
		sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return client, nil })
		require.NoError(t, err)
		c := &compactor{ctx: t.Context(), next: sw, log: compaction.OpenLog(t.TempDir(), "s"), emit: func(core.Event) {}, boundary: clearBoundary{last: "response:old", stable: "response:old"}}
		msg := func(role llm.Role, text string) llm.Item {
			return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
		}
		history := []llm.Item{msg(llm.RoleSystem, "system"), msg(llm.RoleUser, "prior task"), msg(llm.RoleAssistant, "prior reply")}
		add := func(message core.UserInput) {
			in, err := messageInput(message)
			require.NoError(t, err)
			c.recordLiveInput("s", sessionstore.Item{Kind: sessionstore.ItemInput, Data: in})
			role := llm.RoleUser
			if message.Role == core.RoleDeveloper {
				role = llm.RoleDeveloper
			}
			history = append(history, msg(role, message.Text))
		}
		add(core.UserInput{ID: "first", Text: "first"})
		add(contextMessage(contextprep.Update(contextprep.DirectoryPrefix+"api", "obsolete"), "v"))
		add(core.UserInput{ID: "second", Text: "second"})
		before := history
		c.reserveClear()
		fresh := contextMessage(contextprep.Open+"\nfresh\n"+contextprep.Close, "workspace", "permissions", "project")
		c.expectClear([]core.UserInput{fresh})
		add(fresh)
		add(core.UserInput{ID: "third", Text: "third"})
		want := []string{"first", "second"}
		if rebuilt {
			before = history
			want = append(want, "third")
		}
		_, err = c.Respond(t.Context(), llm.Request{Model: llm.Model{ID: "m"}, Input: before}, llm.RequestOptions{})
		require.NoError(t, err)
		req := srv.Requests()
		require.Len(t, req, 1)
		assert.Equal(t, want, req[0].UserTexts)
		assert.Equal(t, []string{fresh.Text}, req[0].DeveloperTexts)
		records, _, err := c.log.Records()
		require.NoError(t, err)
		require.Len(t, records, 1)
		assert.Equal(t, "response:old", records[0].ResetContext)
		view, err := compaction.Apply(history, records[0])
		require.NoError(t, err)
		assert.Equal(t, []llm.Item{history[0], history[3], history[5], history[6], history[7]}, view)
	}
}

func TestPreparedContextDirectClearReservesBeforePreparation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := &compactor{}
	a := &agent{ctx: ctx, compactor: c}
	a.prepare = func(_ context.Context, in *core.UserInput, _ string) liveBatch {
		require.Nil(t, in)
		require.NotNil(t, c.clear)
		require.Equal(t, 1, c.clear.preparing)
		require.Equal(t, compaction.TriggerClear, c.pending)
		cancel() // stop before any inputs need to reach a real coordinator
		return liveBatch{}
	}
	r := preparedRun{&run{agent: a}}
	require.ErrorIs(t, r.Clear(), context.Canceled)
}
