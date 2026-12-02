package evalrun_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/compaction/evalrun"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// TestRun_ReproducesRecordedCompactions records a session on a model that
// takes effort updates, compacting twice with the last calls kept, and
// holds the capture to the history each compaction covered: the
// configuration updates stay in it, and each record is checked at its own
// Covered, not at Coverable.
func TestRun_ReproducesRecordedCompactions(t *testing.T) {
	dir := recordTwoCompactions(t)
	id := sessionID(t, dir)
	records, _, err := compaction.OpenLog(dir, id).Records()
	require.NoError(t, err)
	require.Len(t, records, 2)

	points, err := evalrun.Points(dir, id)
	require.NoError(t, err)
	var recorded []evalrun.Point
	for _, p := range points {
		if p.Record != nil {
			recorded = append(recorded, p)
		}
	}
	require.Len(t, recorded, 2)
	for i, p := range recorded {
		before, err := evalrun.Capture(context.Background(), t.TempDir(), dir, id, p)
		require.NoError(t, err)
		rec := records[i]
		assert.Equal(t, rec.Covered, p.Record.Covered, "the point carries its own record")
		assert.Less(t, rec.Covered, compaction.Coverable(before), "the kept calls are not covered")
		assert.True(t, hasUpdate(before[1:1+rec.Covered]), "the covered history keeps its configuration update")
	}

	rep, err := evalrun.Run(context.Background(), dir, evalrun.Options{Scratch: t.TempDir()})
	require.NoError(t, err)
	assert.Equal(t, 2, rep.Recorded)
	assert.Equal(t, 2, rep.Reproduced)
	assert.Equal(t, 2, rep.Exact)

	// A record the capture does not reproduce stays unreproduced, though
	// the earlier record covers a prefix of the same history.
	records[1].Shape, records[1].Hash = "other", "other"
	require.NoError(t, os.Remove(compaction.OpenLog(dir, id).Path()))
	for _, r := range records {
		require.NoError(t, compaction.OpenLog(dir, id).Append(r))
	}
	rep, err = evalrun.Run(context.Background(), dir, evalrun.Options{Scratch: t.TempDir()})
	require.NoError(t, err)
	assert.Equal(t, 2, rep.Recorded)
	assert.Equal(t, 1, rep.Reproduced)
}

func hasUpdate(items []llm.Item) bool {
	for _, it := range items {
		if it.Type == llm.ItemConfigurationUpdate {
			return true
		}
	}

	return false
}

func sessionID(t *testing.T, dir string) string {
	t.Helper()
	_, ids, err := evalrun.Sessions(dir)
	require.NoError(t, err)
	require.Len(t, ids, 1)

	return ids[0]
}

// recordTwoCompactions records a session with fakellm: two turns of calls,
// each followed by a /compact that keeps the last two calls, and a third
// message. It returns the directory that holds its files.
func recordTwoCompactions(t *testing.T) string {
	t.Helper()
	model := ""
	for _, m := range models.Bundled(models.ProviderOpenAI).Models {
		if m.EffortUpdates {
			model = m.ID

			break
		}
	}
	require.NotEmpty(t, model, "a bundled model that takes effort updates")
	env := harnesstest.NewEnv(t)
	work := func(name string) []fakellm.Reply {
		return []fakellm.Reply{bashReply("echo " + name + " 1"), bashReply("echo " + name + " 2"), bashReply("echo " + name + " 3"), {Text: name + " done"}}
	}
	var replies []fakellm.Reply
	replies = append(replies, work("first")...)
	replies = append(replies, fakellm.Reply{Text: "summary one"})
	replies = append(replies, work("second")...)
	replies = append(replies, fakellm.Reply{Text: "summary two"}, fakellm.Reply{Text: "third done"})
	fake := fakellm.New(t, replies...)
	getenv := func(k string) string {
		switch k {
		case "OPENAI_API_KEY":
			return "test-key"
		case "SHELL":
			return "/bin/sh"
		}

		return env.Getenv(k)
	}
	offline := func(string, string, func(string) string) (models.Source, error) { return nil, errors.New("offline") }
	eng := embedded.New(embedded.Config{
		StateDir: env.StateDir, Provider: models.ProviderOpenAI, Getenv: getenv, EffortUpdates: true,
		Models: models.New(models.Options{NewSource: offline}), Compaction: compaction.Settings{KeepCalls: 2},
	})
	s, err := session.Open(context.Background(), eng, session.Options{Settings: session.Settings{
		Provider: models.ProviderOpenAI, Model: model, Effort: "high", Workspace: env.Workspace, BaseURL: fake.URL,
	}})
	require.NoError(t, err)
	defer s.Close()
	say(t, s, "do the first part")
	require.NoError(t, s.Compact())
	say(t, s, "do the second part")
	require.NoError(t, s.Compact())
	say(t, s, "do the third part")

	return filepath.Join(env.StateDir, "sessions")
}
