package agents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

func TestWaitBudgetWithFacts(t *testing.T) {
	t.Parallel()
	fact := compaction.Outcome{CallID: "build", JobID: "id", Command: "go test", Directory: "/work", Exit: new(1), Tail: strings.Repeat("x", 910)}
	for _, message := range []string{strings.Repeat("x", 32800) + strings.Repeat("\n", 3200), strings.Repeat("\"\\\n<&界", 22000), strings.Repeat("界", 36000)} {
		statuses := map[string]Status{"child": {State: engine.AgentCompleted, Message: message, outcomes: []compaction.Outcome{fact}}}
		got := newWaitResult(statuses, false)
		b, err := json.Marshal(got)
		require.NoError(t, err)
		assert.True(t, json.Valid(b))
		assert.LessOrEqual(t, utf8.RuneCount(b), operation.DefaultMaxOutputLength)
		_, truncated := operation.BoundOutput(string(b), operation.DefaultMaxOutputLength)
		assert.False(t, truncated)
		assert.Equal(t, []compaction.Outcome{fact}, got.Facts["child"])
		assert.NotEmpty(t, got.Status["child"].Message)
		assert.Equal(t, message, statuses["child"].Message, "the waiting child's copy must be untouched")
	}
	oversized := newWaitResult(map[string]Status{strings.Repeat("\\", 40001): {State: engine.AgentNotFound}}, false)
	assert.Empty(t, oversized.Status)
	assert.Contains(t, oversized.Note, "fewer")
}

func TestWaitSharesFactCapacity(t *testing.T) {
	t.Parallel()
	fact := func(id string, tail int) compaction.Outcome {
		return compaction.Outcome{CallID: id, JobID: id, Command: "go test", Directory: "/work", Exit: new(1), Tail: strings.Repeat("x", tail)}
	}
	first := []compaction.Outcome{fact("a", 600), fact("b", 750)}
	second := []compaction.Outcome{fact("c", 100)}
	statuses := map[string]Status{
		"worker":  {State: engine.AgentCompleted, outcomes: first},
		"other":   {State: engine.AgentErrored, outcomes: second},
		"done":    {State: engine.AgentCompleted},
		"missing": {State: engine.AgentNotFound},
		"unknown": {State: engine.AgentNotFound},
	}
	got := newWaitResult(statuses, false)
	assert.Equal(t, first, got.Facts["worker"], "redistribute remaining capacity to complete entries")
	assert.Equal(t, second, got.Facts["other"])
	assert.Empty(t, got.Note)
}

func TestWaitRetriesChildFacts(t *testing.T) {
	t.Parallel()
	makeChild := func(id string) *child {
		facts := []compaction.Outcome{{CallID: id, JobID: id, Command: "go test", Directory: "/work", Exit: new(1), Tail: strings.Repeat("x", 1450)}}
		return &child{id: id, parent: "owner", gen: 1, notified: 1, s: &session.Session{}, status: Status{State: engine.AgentCompleted, Message: "done", outcomes: facts}}
	}
	m := &Manager{children: map[string]*child{"a": makeChild("a"), "b": makeChild("b")}}
	wait := func(ids ...string) waitResult {
		result, err := m.wait(t.Context(), "owner", ids, time.Second)
		require.NoError(t, err)
		return result
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := m.wait(canceled, "owner", []string{"a"}, time.Second)
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, m.children["a"].waited, "a canceled wait cannot consume a notification")
	require.Zero(t, m.children["a"].waiters)
	got := wait("b", strings.Repeat("\\", 40001))
	require.Contains(t, got.Note, "fewer")
	require.Empty(t, got.Status)
	require.Zero(t, m.children["b"].waited, "a wait returning no status must not consume the child's notification")
	require.Len(t, wait("b").Facts["b"], 1, "complete retry after oversized result")
	got = wait("b", "a")
	require.Contains(t, got.Note, "fewer")
	require.Len(t, got.Facts, 1)
	require.Len(t, got.Facts["a"], 1, "stable order")
	require.Equal(t, m.children["b"].status.outcomes, wait("b").Facts["b"], "retry after partial result")
	require.Equal(t, m.children["a"].status.outcomes, wait("a").Facts["a"])
	m.children["a"].told = 1
	assert.Empty(t, wait("a").Facts, "a confirmed notification already contained the facts")
}

func TestWaitRetriesWholeEditHistory(t *testing.T) {
	t.Parallel()
	// The first child leaves room for the second child's deletion
	// alone. Sending that first would reverse the edits on a retry.
	busy := compaction.Outcome{CallID: "busy", JobID: "busy", Command: "build " + strings.Repeat("p", 1760), Directory: "/work", Exit: new(1), Tail: strings.Repeat("x", 240)}
	path := strings.Repeat("x", 75) + ".go"
	edits := []compaction.Outcome{
		{CallID: "create", JobID: "create", Started: 1, Sequence: 2, Edits: []compaction.FileChange{{Path: path, Created: true, Added: 4}}},
		{CallID: "delete", JobID: "delete", Started: 3, Sequence: 4, Edits: []compaction.FileChange{{Path: path, Deleted: true, Removed: 4}}},
	}
	other := compaction.Outcome{CallID: "other", JobID: "other", Command: "test", Exit: new(1)}
	statuses := map[string]Status{
		"a": {State: engine.AgentCompleted, outcomes: []compaction.Outcome{busy}},
		"b": {State: engine.AgentCompleted, outcomes: edits},
		"c": {State: engine.AgentCompleted, outcomes: []compaction.Outcome{other}},
	}
	require.Equal(t, []compaction.Outcome{busy, edits[1]}, boundFacts([]compaction.Outcome{busy, edits[1]}, factsBudget))
	got := newWaitResult(statuses, false)
	require.Contains(t, got.Note, "fewer")
	require.Contains(t, got.Facts, "a")
	assert.NotContains(t, got.Facts, "b")
	assert.Contains(t, got.Facts, "c", "continue fitting other complete batches")
	retry := newWaitResult(map[string]Status{"b": statuses["b"]}, false)
	require.Empty(t, retry.Note)
	require.Equal(t, edits, retry.Facts["b"])
	out := append(got.Facts["b"], retry.Facts["b"]...)
	out = append(out, retry.Facts["b"]...)
	changes := compaction.ExtractFacts(nil, out...).Changed
	require.Equal(t, []compaction.FileChange{{Path: path, Deleted: true, Added: 4, Removed: 4}}, changes)
}

func TestWaitDropsOlderEditsAtOversizedPatch(t *testing.T) {
	t.Parallel()
	create := compaction.Outcome{CallID: "c", JobID: "create", Edits: []compaction.FileChange{{Path: "same", Created: true, Added: 1}}}
	remove := compaction.Outcome{CallID: "r", JobID: "delete", Edits: []compaction.FileChange{
		{Path: "same", Deleted: true, Removed: 1},
		{Path: strings.Repeat("x", factsBudget), Created: true},
	}}
	failure := compaction.Outcome{CallID: "f", JobID: "failure", Exit: new(5), Command: "test"}
	assert.Empty(t, boundFacts([]compaction.Outcome{create, remove}, factsBudget))
	assert.Equal(t, []compaction.Outcome{failure}, boundFacts([]compaction.Outcome{create, remove, failure}, factsBudget))
}

func TestWaitOmittedFactsAcrossGenerations(t *testing.T) {
	for _, mode := range []string{"held", "held retry", "deferred", "live"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := New(Config{})
				newWorker := func(id string) *child {
					c := newChild(id, "owner", "", "worker")
					t.Cleanup(c.cancel)
					c.s, c.gen = &session.Session{}, 1
					m.children[id] = c
					c.status = Status{State: engine.AgentCompleted, Message: "original"}
					c.outcomes = []compaction.Outcome{{CallID: id, JobID: id, Command: "build", Exit: new(1), Tail: strings.Repeat("x", 1400)}}
					return c
				}
				a, b := newWorker("a"), newWorker("b")
				a.notified, a.status.outcomes, a.outcomes = a.gen, a.outcomes, nil
				facts := b.outcomes
				var notes []string
				withdrawn := 0
				m.parents["owner"] = engine.AgentParent{Inject: func(text string) (func(), bool) {
					notes = append(notes, text)
					return func() { withdrawn++ }, mode == "live"
				}}
				if mode == "deferred" {
					b.waiters++ // another wait still deciding when this one returns
				}
				m.notify(b)
				synctest.Wait()
				got, err := m.wait(t.Context(), "owner", []string{"a", "b"}, time.Minute)
				require.NoError(t, err)
				require.Contains(t, got.Status, "b")
				require.Contains(t, got.Facts, "a")
				require.NotContains(t, got.Facts, "b")
				if mode == "live" {
					require.Equal(t, toldNote, got.Status["b"].Message)
				} else {
					require.Contains(t, got.Note, "fewer")
				}
				if mode == "held retry" {
					retry, err := m.wait(t.Context(), "owner", []string{"b"}, time.Minute)
					require.NoError(t, err)
					require.Equal(t, facts, retry.Facts["b"])
				}
				synctest.Wait()
				m.mu.Lock()
				m.observe(b, core.RunStarted{}) // automatic wake replaces the frozen status
				if mode == "deferred" {
					m.leaveWait(b)
				}
				b.waiters++
				b.status = Status{State: engine.AgentCompleted, Message: "next"}
				m.notifyLocked(b)
				m.mu.Unlock()
				next, err := m.wait(t.Context(), "owner", []string{"b"}, time.Minute)
				require.NoError(t, err)
				require.Empty(t, next.Facts)
				require.Equal(t, "next", next.Status["b"].Message)
				m.mu.Lock()
				m.leaveWait(b)
				m.mu.Unlock()
				synctest.Wait()
				require.Len(t, notes, 1)
				require.Equal(t, facts, engine.NotificationFacts(notes[0])["b"])
				if mode == "held retry" {
					require.Equal(t, 1, withdrawn)
				} else {
					require.Zero(t, withdrawn)
				}
			})
		})
	}
}

func TestWaitFitsNoAnswer(t *testing.T) {
	for _, state := range []string{engine.AgentCompleted, engine.AgentErrored} {
		t.Run(state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := New(Config{})
				c := newChild("child", "owner", "", "Ada")
				defer c.cancel()
				c.s = &session.Session{}
				c.gen = 1
				c.status = Status{State: state, Message: strings.Repeat("x", 100)}
				m.children[c.id] = c
				withdrawn := 0
				m.parents[c.parent] = engine.AgentParent{Inject: func(string) (func(), bool) { return func() { withdrawn++ }, false }}
				m.notify(c)
				synctest.Wait()
				// Leave room for precisely the metadata and a genuinely empty answer.
				base := newWaitResult(map[string]Status{c.id: {State: state}, "": {State: engine.AgentNotFound}}, false)
				data, err := json.Marshal(base)
				require.NoError(t, err)
				pad := strings.Repeat("p", operation.DefaultMaxOutputLength-utf8.RuneCount(data))
				empty := newWaitResult(map[string]Status{c.id: {State: state}, pad: {State: engine.AgentNotFound}}, false)
				require.Equal(t, state, empty.Status[c.id].State)
				require.Empty(t, empty.Note)
				got, err := m.wait(t.Context(), c.parent, []string{c.id, pad}, time.Minute)
				require.NoError(t, err)
				synctest.Wait()
				require.Contains(t, got.Note, "fewer")
				require.Empty(t, got.Status)
				require.Zero(t, withdrawn)
				require.Zero(t, c.waited)
				got, err = m.wait(t.Context(), c.parent, []string{c.id}, time.Minute)
				require.NoError(t, err)
				require.Equal(t, c.status.Message, got.Status[c.id].Message)
				synctest.Wait()
				require.Equal(t, 1, withdrawn)
			})
		})
	}
}
