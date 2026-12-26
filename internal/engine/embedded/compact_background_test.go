package embedded_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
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
	t.Parallel()

	for _, remote := range []bool{false, true} {
		name := "local"
		if remote {
			name = "remote"
		}
		t.Run(name, func(t *testing.T) {
			gate := make(chan struct{})
			e := newEnv(t,
				fakellm.Reply{Commands: []string{"echo prefix"}, InputTokens: 220000},
				fakellm.Reply{Commands: []string{
					"echo first >> one; echo result-while-summarizing",
					"echo second >> two; echo parallel-result",
				}, InputTokens: 250000},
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
			// Both late tools must progress while the summary is blocked. Neither
			// its text nor an early compaction belongs in the transcript.
			waitSeen(t, e.llm, 3)
			for range 3 {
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
				assert.Equal(t, 1, strings.Count(strings.Join(r.ToolOutputs, " "), "parallel-result"))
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
			before := reqs[len(reqs)-1]
			verify(before)
			require.NoError(t, s.Close())
			again, more := e.open(t, e.preparing(remote), s.ID())
			ask(t, again, more, "resume")
			reqs = e.llm.Requests()
			verify(reqs[len(reqs)-1])
			assert.Equal(t, before.ToolOutputs, reqs[len(reqs)-1].ToolOutputs)
			for name, want := range map[string]string{"one": "first\n", "two": "second\n"} {
				data, err := os.ReadFile(filepath.Join(e.Workspace, name))
				require.NoError(t, err)
				assert.Equal(t, want, string(data), "a completed command ran again")
			}
		})
	}
}

func TestEmbedded_BackgroundCompactionStopsWithTheRun(t *testing.T) {
	t.Parallel()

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
	t.Parallel()

	for _, tt := range []struct {
		name   string
		remote bool
		fail   fakellm.Reply
	}{
		{"rejected", false, fakellm.Reply{Fail: 400, FailCode: "invalid_prompt"}},
		{"overflow", false, fakellm.Reply{Fail: 400, FailCode: "context_length_exceeded"}},
		{"disconnected", false, fakellm.Reply{Drop: true}},
		{"remote", true, fakellm.Reply{Fail: 400, FailCode: "invalid_prompt"}},
		{"missing remote item", true, fakellm.Reply{Text: "no item"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t,
				fakellm.Reply{Commands: []string{"echo one"}, InputTokens: 220000},
				fakellm.Reply{Commands: []string{"echo two"}, InputTokens: 225000},
				fakellm.Reply{Commands: []string{"echo three"}, InputTokens: 250000},
				fakellm.Reply{Text: "answer"},
			)
			if tt.remote {
				e.llm.RouteCompaction(tt.fail, fakellm.Reply{Compaction: "FRESH"})
				e.llm.Route(compaction.Prompt, fakellm.Reply{Text: "EARLY FALLBACK"})
			} else {
				e.llm.Route(compaction.Prompt, tt.fail, fakellm.Reply{Text: "FRESH"})
			}
			s, ev := e.open(t, e.preparing(tt.remote), "")
			ask(t, s, ev, "first")
			started, done := compactions(ev.all)
			require.Len(t, started, 1)
			require.Len(t, done, 1)
			require.Empty(t, done[0].Err)
			reqs := e.llm.Requests()
			require.Len(t, reqs, 6)
			assert.Len(t, reqs[4].ToolOutputs, 3)
			if tt.remote {
				assert.Contains(t, inputTypes(t, reqs[5]), "compaction")
			} else {
				assert.Contains(t, reqs[5].UserTexts, summaryText("FRESH"))
			}
		})
	}
}

func TestEmbedded_BackgroundCompactionPrefersNewlyEligibleElision(t *testing.T) {
	t.Parallel()

	hold := make(chan struct{})
	defer close(hold)
	e := newEnv(t,
		fakellm.Reply{Commands: []string{"head -c 2048 /dev/zero | tr '\\0' x"}, InputTokens: 220000},
		fakellm.Reply{Commands: []string{"echo second"}, InputTokens: 250000},
		fakellm.Reply{Text: "answer"},
	)
	e.llm.Route(compaction.Prompt, fakellm.Reply{Text: "UNNEEDED", Gate: hold})
	eng := embedded.New(embedded.Config{
		StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, ContextWindow: 272000,
		Compaction: compaction.Settings{Percent: 90, Background: true, Elision: compaction.Elision{AfterCalls: 1}},
	})
	s, ev := e.open(t, eng, "")
	ask(t, s, ev, "first")
	_, done := compactions(ev.all)
	require.Len(t, done, 1)
	require.NotNil(t, done[0].Stats)
	require.Equal(t, compaction.StrategyElide, done[0].Stats.Strategy)
	reqs := e.llm.Requests()
	last := reqs[len(reqs)-1]
	assert.NotContains(t, last.UserTexts, summaryText("UNNEEDED"))
	assert.Contains(t, strings.Join(last.ToolOutputs, " "), "second")
}

func TestEmbedded_BackgroundCompactionWithdrawn(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"model", "adaptive", "permissions", "manual", "clear"} {
		t.Run(action, func(t *testing.T) {
			hold, turn := make(chan struct{}), make(chan struct{})
			e := newEnv(t,
				fakellm.Reply{Commands: []string{"echo prefix"}, InputTokens: 220000},
				fakellm.Reply{Commands: []string{"echo tail"}, InputTokens: 250000, Gate: turn},
				fakellm.Reply{Text: "answer"},
			)
			e.llm.Route(compaction.Prompt, fakellm.Reply{Text: "STALE", Gate: hold}, fakellm.Reply{Text: "FRESH"})
			s, ev := e.open(t, e.preparing(false), "")
			_, err := s.Submit("first")
			require.NoError(t, err)
			waitSeen(t, e.llm, 3)
			trigger := compaction.TriggerAuto
			switch action {
			case "manual":
				trigger = compaction.TriggerManual
				require.NoError(t, s.Compact())
			case "clear":
				trigger = compaction.TriggerClear
				require.NoError(t, s.Clear())
			default:
				next := e.settings()
				switch action {
				case "model":
					next.Model = "gpt-other"
				case "adaptive":
					next.AdaptiveEffort = session.AdaptiveTwoSteps
				case "permissions":
					next = next.WithMode(approval.ModeReadOnly)
				}
				applied, err := s.SetSettings(next)
				require.NoError(t, err)
				require.Equal(t, session.AppliedLive, applied)
			}
			close(hold)
			close(turn)
			require.Equal(t, core.StatusOK, ev.finished().Status)
			ev.idle()
			_, done := compactions(ev.all)
			require.Len(t, done, 1)
			assert.Equal(t, trigger, done[0].Trigger)
			reqs := e.llm.Requests()
			if action == "clear" {
				require.Len(t, reqs, 4)
				assert.NotContains(t, reqs[3].UserTexts, "first")
				assert.Empty(t, done[0].Summary)
				return
			}
			require.Len(t, reqs, 5)
			assert.Equal(t, "FRESH", done[0].Summary)
			assert.Len(t, reqs[3].ToolOutputs, 2)
			if action == "model" {
				assert.Equal(t, "gpt-other", reqs[3].Model)
			}
		})
	}
}

func TestEmbedded_BackgroundCompactionInterruptAndRewind(t *testing.T) {
	t.Parallel()

	hold := make(chan struct{})
	defer close(hold)
	e := newEnv(t,
		fakellm.Reply{Commands: []string{"echo prefix"}, InputTokens: 220000},
		fakellm.Reply{Commands: []string{"echo tail"}, InputTokens: 250000},
		fakellm.Reply{Text: "answer"},
	)
	e.llm.Route(compaction.Prompt, fakellm.Reply{Text: "STALE", Gate: hold})
	s, ev := e.open(t, e.preparing(false), "")
	in, err := s.Submit("old")
	require.NoError(t, err)
	waitSeen(t, e.llm, 3)
	for range 2 {
		ev.until("tool", isA[core.ToolFinished])
	}
	require.ErrorIs(t, s.Rewind(in.ID), session.ErrRewindBusy)
	require.NoError(t, s.Interrupt())
	require.Equal(t, core.StatusInterrupted, ev.finished().Status)
	ev.idle()
	require.NoFileExists(t, filepath.Join(e.StateDir, "sessions", s.ID()+".compaction.jsonl"))
	require.NoError(t, s.Rewind(in.ID))
	require.NoError(t, s.Close())
	again, more := e.open(t, e.preparing(false), s.ID())
	ask(t, again, more, "replacement")
	reqs := e.llm.Requests()
	require.Len(t, reqs, 4)
	assert.Equal(t, []string{"replacement"}, reqs[3].UserTexts)
	assert.Empty(t, reqs[3].ToolOutputs)
}

func TestEmbedded_BackgroundCompactionExclusions(t *testing.T) {
	t.Parallel()

	for _, tc := range []string{"off", "below threshold", "hook"} {
		t.Run(tc, func(t *testing.T) {
			used := 220000
			if tc == "below threshold" {
				used = 190000
			}
			e := newEnv(t, fakellm.Reply{Commands: []string{"echo prefix"}, InputTokens: used}, fakellm.Reply{Text: "answer"})
			cfg := embedded.Config{
				StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, ContextWindow: 272000,
				Compaction: compaction.Settings{Percent: 90, Background: tc != "off"},
			}
			if tc == "hook" {
				cfg.BeforeCompact = func(context.Context, string, compaction.Trigger) error {
					t.Error("speculative PreCompact")
					return nil
				}
			}
			s, ev := e.open(t, embedded.New(cfg), "")
			ask(t, s, ev, "first")
			require.Len(t, e.llm.Requests(), 2)
		})
	}
}

func TestEmbedded_BackgroundCompactionStopsOnClose(t *testing.T) {
	t.Parallel()

	hold := make(chan struct{})
	defer close(hold)
	e := newEnv(t,
		fakellm.Reply{Commands: []string{"echo prefix"}, InputTokens: 220000},
		fakellm.Reply{Text: "unused", Gate: hold},
	)
	e.llm.RouteCompaction(fakellm.Reply{Compaction: "UNUSED", Gate: hold})
	s, _ := e.open(t, e.preparing(true), "")
	_, err := s.Submit("first")
	require.NoError(t, err)
	waitSeen(t, e.llm, 3)
	require.NoError(t, s.Close())
	assert.Len(t, e.llm.Requests(), 3)
	assert.NoFileExists(t, filepath.Join(e.StateDir, "sessions", s.ID()+".compaction.jsonl"))
}
