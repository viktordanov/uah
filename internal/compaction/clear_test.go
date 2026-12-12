package compaction_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

func TestClear_DropsEverythingBeforeIt(t *testing.T) {
	history := []llm.Item{msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "first"), call("a"), result("a", "x"), msg(llm.RoleUser, "new")}
	rec, err := compaction.NewClear(history, time.Now())
	require.NoError(t, err)
	assert.Equal(t, compaction.TriggerClear, rec.Trigger)
	assert.Equal(t, rec.Covered, rec.Floor)
	got, err := compaction.Apply(history, rec)
	require.NoError(t, err)
	assert.Equal(t, []string{"system: sys", "user: new"}, texts(got), "no user message and no summary from before the clear")
}

func TestClear_ALaterCompactionKeepsOnlyMessagesAfterIt(t *testing.T) {
	history := []llm.Item{msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "before"), msg(llm.RoleAssistant, "ok")}
	clear, err := compaction.NewClear(history, time.Now())
	require.NoError(t, err)
	later := append(history, msg(llm.RoleUser, "after"), call("b"), result("b", "y"))
	rec, err := compaction.NewRecord(later, "s", compaction.TriggerManual, "m", time.Now())
	require.NoError(t, err)
	rec.Floor = clear.Floor
	got, err := compaction.Apply(later, rec)
	require.NoError(t, err)
	assert.Equal(t, []string{"system: sys", "user: after", "user: " + compaction.SummaryPrefix + "\ns"}, texts(got))
}

func TestClear_ProjectedHistory(t *testing.T) {
	history := []llm.Item{msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "covered"), msg(llm.RoleUser, "pending")}
	old, err := compaction.NewRecordCovering(history, 1, "summary", compaction.TriggerManual, "m", time.Now())
	require.NoError(t, err)
	req := compaction.Request{Input: history, Latest: &old, Trigger: compaction.TriggerClear}
	rec, err := (compaction.Automatic{}).Compact(t.Context(), req, compaction.Env{})
	require.NoError(t, err)
	require.Equal(t, 1, rec.Floor)
	got, err := compaction.Apply(history, rec)
	require.NoError(t, err)
	require.Equal(t, []string{"system: sys", "user: pending"}, texts(got))
	old.Hash, old.Shape = "wrong", "wrong"
	_, err = (compaction.Automatic{}).Compact(t.Context(), req, compaction.Env{})
	require.ErrorIs(t, err, compaction.ErrNothingToCompact)
}

func TestClear_RepeatProjectedHistory(t *testing.T) {
	history := []llm.Item{msg(llm.RoleSystem, "sys"), msg(llm.RoleDeveloper, "prepared"), msg(llm.RoleUser, "inherited"), msg(llm.RoleUser, "pending")}
	prior, err := compaction.NewRecordCovering(history, 2, "summary", compaction.TriggerManual, "m", time.Now())
	require.NoError(t, err)
	// An interruption before the response leaves no assistant boundary.
	for range 2 {
		req := compaction.Request{Input: history, Latest: &prior, Trigger: compaction.TriggerClear}
		prior, err = (compaction.Automatic{}).Compact(t.Context(), req, compaction.Env{})
		require.NoError(t, err)
		require.Equal(t, 2, prior.Floor)
		view, err := compaction.Apply(history, prior)
		require.NoError(t, err)
		require.NotContains(t, texts(view), "user: inherited")
		require.Contains(t, texts(view), "user: pending")
	}
}
