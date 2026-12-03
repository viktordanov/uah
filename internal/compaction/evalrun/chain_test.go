package evalrun_test

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/compaction/eval"
	"github.com/viktordanov/uah/internal/compaction/evalrun"
)

// chainWindow is small enough that the fixture session (about 11k tokens,
// 5.5k of them the system message, and the capture's tools, which every
// request estimate counts) compacts at least three times.
const chainWindow = 9_000

// TestRunChain_Fixtures replays the fixture session whole with every
// strategy and holds each to its bounds. Verify checks the running
// estimate against the rewritten request at every request point. No model
// is called.
func TestRunChain_Fixtures(t *testing.T) {
	// S4 and S5 load skills again, and S5 files too, which the fixture's
	// small window cannot hold; TestRunChain_Hybrid replays S4.
	strategies := slices.DeleteFunc(evalrun.ChainStrategies(), func(s evalrun.Chained) bool {
		return s.Name == evalrun.ClaudeCodeStyle || s.Name == evalrun.UahHybrid
	})
	rep, err := evalrun.RunChain(context.Background(), fixtureDir, evalrun.ChainOptions{
		Scratch: t.TempDir(), Strategies: strategies, Window: chainWindow, Progress: testLog{t}, Verify: true,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Sessions)
	assert.Zero(t, rep.Skipped)
	assert.Equal(t, compaction.AutoLimit(chainWindow, compaction.DefaultAutoPercent), rep.Limit)
	assert.Zero(t, rep.Sources[evalrun.SourceModel], "no model calls")
	require.Len(t, rep.Runs, len(strategies))

	chains := map[string]evalrun.Chain{}
	for _, c := range rep.Runs {
		chains[c.Strategy] = c
		assert.Greater(t, c.Requests, 10, "%s: the session's model requests", c.Strategy)
		// Two rounds compact an already compacted context; how many more
		// the small window takes depends on the platform's system prompt.
		require.GreaterOrEqual(t, len(c.Rounds), 2, "%s: the chain compacts again and again", c.Strategy)
		assert.Positive(t, c.Rate())
		for i, r := range c.Rounds {
			assert.Equal(t, i+1, r.K)
			assert.GreaterOrEqual(t, r.Before, rep.Limit, "%s round %d: it compacts at the limit", c.Strategy, r.K)
			assert.Less(t, r.Floor, r.Before, "%s round %d: compacting frees tokens", c.Strategy, r.K)
			assert.False(t, r.Stuck, "%s round %d: the fixture fits under the limit", c.Strategy, r.K)
			assert.Equal(t, r.Summary, r.CallInput > 0, "%s round %d: a call input only with a summary call", c.Strategy, r.K)
			if i == len(c.Rounds)-1 {
				assert.Equal(t, int64(-1), r.Interval, "the last round has no next one")
			} else {
				assert.Positive(t, r.Interval)
			}
			require.NotNil(t, r.Facts, "rounds up to %d are measured", evalrun.ChainRounds)
			assert.Equal(t, eval.Count{Found: 1, Total: 1}, r.Facts.FirstUser, "%s round %d: the first user message stays whole", c.Strategy, r.K)
			assert.LessOrEqual(t, r.CacheMiss, r.Floor)
		}
	}

	codex, ledger, auto := chains["codex (summary)"], chains["summary + ledger"], chains["uah automatic (stub)"]
	for i := range min(len(ledger.Rounds), len(codex.Rounds)) {
		for _, k := range []eval.Kind{eval.KindChanged, eval.KindFailing, eval.KindRead, eval.KindSkills} {
			assert.Equal(t, 1.0, ledger.Rounds[i].Facts.Recall[k].Share(), "round %d: the ledger keeps every %s", i+1, k)
		}
		assert.Greater(t, ledger.Rounds[i].Floor, codex.Rounds[i].Floor, "round %d: the ledger costs tokens", i+1)
		assert.Positive(t, ledger.Rounds[i].CacheMiss, "round %d: a new summary breaks the cache after it", i+1)
	}
	assert.Less(t, codex.Rounds[0].Facts.Recall[eval.KindChanged].Share(), 1.0, "the stub summary alone keeps no facts")
	assert.Positive(t, auto.Rounds[0].Facts.UserKept.Total)
	deleted := chains["uah automatic (delete)"]
	assert.LessOrEqual(t, deleted.Rounds[0].Floor, auto.Rounds[0].Floor, "deleting a call and its output frees at least what its stub does")

	masked := chains["mask (last 3 calls)"]
	assert.False(t, masked.Rounds[0].Summary, "masking alone frees enough at first")
	assert.Less(t, masked.Rounds[0].Floor, rep.Limit)
	for _, r := range masked.Rounds {
		if !r.Summary {
			assert.Zero(t, r.CallInput, "masking calls no model")
		}
	}
	assert.GreaterOrEqual(t, len(masked.Rounds), len(ledger.Rounds), "masking frees less, so it compacts at least as often")
}

// TestCaptureWithin_FirstUserMessageIsTheUsers checks that the first user
// message the chain measures is what the user typed, not a message the
// harness put before it.
func TestCaptureWithin_FirstUserMessageIsTheUsers(t *testing.T) {
	_, ids, err := evalrun.Sessions(fixtureDir)
	require.NoError(t, err)
	history, err := evalrun.CaptureWithin(context.Background(), t.TempDir(), fixtureDir, ids[0], evalrun.Point{Seq: math.MaxUint64, At: time.Now()}, time.Minute)
	require.NoError(t, err)
	for _, item := range history[1:] {
		if compaction.IsUserMessage(item) {
			m, _ := item.Data.(llm.Message)
			assert.Equal(t, "fix the build; keep the public API as it is", m.Text)

			return
		}
	}
	t.Fatal("no user message")
}

func TestWriteChain_PrintsNumbersOnly(t *testing.T) {
	rep, err := evalrun.RunChain(context.Background(), fixtureDir, evalrun.ChainOptions{
		Scratch: t.TempDir(), Strategies: evalrun.OnlyChained(evalrun.ChainStrategies(), []string{"summary + ledger", "mask (last 5 calls)"}), Window: chainWindow,
	})
	require.NoError(t, err)
	var b strings.Builder
	evalrun.WriteChain(&b, rep)
	out := b.String()
	assert.Contains(t, out, "| summary + ledger | 1 |")
	assert.Contains(t, out, "## mask (last 5 calls), per round")
	assert.Contains(t, out, "| 3 | 1 |", "round 3 is reported")
	for _, secret := range []string{"helper", "TestHelper", "main.go", "fix the build"} {
		assert.NotContains(t, out, secret, "the tables carry no session content")
	}
}

// TestRunChain_Hybrid replays the fixture with S4: the running estimate
// matches the rewritten request (Verify), the first user message stays
// every round, the summary log covers the raw history with no gap, and the
// state keeps every changed file and failing command, however many rounds.
func TestRunChain_Hybrid(t *testing.T) {
	rep, err := evalrun.RunChain(context.Background(), fixtureDir, evalrun.ChainOptions{
		Scratch: t.TempDir(), Strategies: evalrun.OnlyChained(evalrun.ChainStrategies(), []string{evalrun.UahHybrid}), Window: chainWindow, Verify: true,
	})
	require.NoError(t, err)
	require.Len(t, rep.Runs, 1)
	c := rep.Runs[0]
	require.GreaterOrEqual(t, len(c.Rounds), 2)
	for _, r := range c.Rounds {
		require.NotNil(t, r.Facts)
		assert.Equal(t, eval.Count{Found: 1, Total: 1}, r.Facts.FirstUser, "round %d", r.K)
		assert.True(t, r.Summary, "round %d: a summary call", r.K)
		for _, k := range []eval.Kind{eval.KindChanged, eval.KindFailing} {
			assert.Equal(t, 1.0, r.Facts.Recall[k].Share(), "round %d: the state keeps every %s", r.K, k)
		}
		log := r.Record.Log
		require.NotEmpty(t, log)
		assert.Zero(t, log[0].From)
		for i := 1; i < len(log); i++ {
			assert.Equal(t, log[i-1].To, log[i].From, "round %d: no gap in the log", r.K)
		}
		assert.Equal(t, r.Record.Covered, log[len(log)-1].To, "round %d: the log reaches the covered items' end", r.K)
	}
}
