package embedded_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

func (e *env) preparing(remote bool) *embedded.Engine {
	return embedded.New(embedded.Config{
		StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, ContextWindow: 272000,
		Compaction: compaction.Settings{Percent: 90, Background: true, Remote: remote},
	})
}

func TestEmbedded_BackgroundCompactionKeepsTheLiveTail(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := "local"
		if remote {
			name = "remote"
		}
		t.Run(name, func(t *testing.T) {
			gate := make(chan struct{})
			e := newEnv(t,
				fakellm.Reply{Commands: []string{"echo prefix"}, InputTokens: 220000},
				fakellm.Reply{Commands: []string{"echo result-while-summarizing"}, InputTokens: 250000},
				fakellm.Reply{Text: "answer"},
				fakellm.Reply{Text: "resumed"},
			)
			if remote {
				e.llm.RouteCompaction(fakellm.Reply{Compaction: "REMOTE", Gate: gate})
			} else {
				e.llm.Route(compaction.Prompt, fakellm.Reply{Text: "PREPARED", Gate: gate})
			}
			s, ev := e.open(t, e.preparing(remote), "")
			_, err := s.Submit("first")
			require.NoError(t, err)
			// Both calls must progress while the summary is blocked. Neither
			// its text nor an early compaction belongs in the transcript.
			waitSeen(t, e.llm, 3)
			for range 2 {
				ev.until("tool finished", isA[core.ToolFinished])
			}
			started, done := compactions(ev.all)
			require.Empty(t, started)
			require.Empty(t, done)
			path := filepath.Join(e.StateDir, "sessions", s.ID()+".compaction.jsonl")
			require.NoFileExists(t, path)
			_, err = s.SteerNow("late message")
			require.NoError(t, err)
			ev.until("delivery", isA[session.InputDelivered])
			close(gate)
			ev.finished()
			ev.idle()
			started, done = compactions(ev.all)
			require.Len(t, started, 1)
			require.Len(t, done, 1)
			require.Empty(t, done[0].Err)
			verify := func(r fakellm.Request) {
				t.Helper()
				if remote {
					assert.Contains(t, inputTypes(t, r), "compaction")
				} else {
					assert.Contains(t, r.UserTexts, summaryText("PREPARED"))
				}
				assert.Equal(t, 1, strings.Count(strings.Join(r.UserTexts, " "), "late message"))
				assert.Equal(t, 1, strings.Count(strings.Join(r.ToolOutputs, " "), "result-while-summarizing"))
				assert.NotContains(t, strings.Join(r.ToolOutputs, " "), "prefix")
			}
			reqs := e.llm.Requests()
			require.GreaterOrEqual(t, len(reqs), 4)
			n := 0
			for _, r := range reqs {
				if slices.Contains(r.UserTexts, compaction.Prompt) || slices.Contains(inputTypes(t, r), "compaction_trigger") {
					n++
				}
			}
			require.Equal(t, 1, n)
			verify(reqs[len(reqs)-1])
			require.NoError(t, s.Close())
			again, more := e.open(t, e.preparing(remote), s.ID())
			ask(t, again, more, "resume")
			reqs = e.llm.Requests()
			verify(reqs[len(reqs)-1])
		})
	}
}

func TestEmbedded_BackgroundCompactionStopsWithTheRun(t *testing.T) {
	gate, finish := make(chan struct{}), make(chan struct{})
	defer close(gate)
	e := newEnv(t,
		fakellm.Reply{Commands: []string{"echo first"}, InputTokens: 220000},
		fakellm.Reply{Text: "final", Gate: finish},
	)
	e.llm.Route(compaction.Prompt, fakellm.Reply{Text: "unused", Gate: gate})
	s, ev := e.open(t, e.preparing(false), "")
	_, err := s.Submit("first")
	require.NoError(t, err)
	waitSeen(t, e.llm, 3)
	start := time.Now()
	close(finish)
	ev.finished()
	ev.idle()
	assert.Less(t, time.Since(start), 4*time.Second, "no wait for the five-second stream drain timeout")
	started, done := compactions(ev.all)
	assert.Empty(t, started)
	assert.Empty(t, done)
	require.NoFileExists(t, filepath.Join(e.StateDir, "sessions", s.ID()+".compaction.jsonl"))
}

func TestEmbedded_BackgroundCompactionRetriesOnlyWhenDue(t *testing.T) {
	e := newEnv(t,
		fakellm.Reply{Commands: []string{"echo one"}, InputTokens: 220000},
		fakellm.Reply{Commands: []string{"echo two"}, InputTokens: 225000},
		fakellm.Reply{Commands: []string{"echo three"}, InputTokens: 250000},
		fakellm.Reply{Text: "answer"},
	)
	e.llm.Route(compaction.Prompt, fakellm.Reply{Fail: 400, FailCode: "invalid_prompt"}, fakellm.Reply{Text: "FRESH"})
	s, ev := e.open(t, e.preparing(false), "")
	ask(t, s, ev, "first")
	started, done := compactions(ev.all)
	require.Len(t, started, 1)
	require.Len(t, done, 1)
	require.Empty(t, done[0].Err)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 6)
	assert.Len(t, reqs[4].ToolOutputs, 3)
	assert.Contains(t, reqs[5].UserTexts, summaryText("FRESH"))
}
