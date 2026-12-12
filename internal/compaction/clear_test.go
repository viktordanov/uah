package compaction_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/persistent"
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

func TestClear_PreparationOffKeepsPersistentMode(t *testing.T) {
	mode := persistent.ModeMessage("Keep checking.", false)
	history := []llm.Item{
		msg(llm.RoleSystem, "sys"), msg(llm.RoleDeveloper, mode),
		msg(llm.RoleDeveloper, contextprep.Open+"\nold\n"+contextprep.Close),
		msg(llm.RoleDeveloper, contextprep.Update(contextprep.SandboxTopic, "previous mode")),
		msg(llm.RoleUser, "before"), msg(llm.RoleAssistant, "done"),
		msg(llm.RoleDeveloper, contextprep.Update(contextprep.DirectoryPrefix+"api", "stale")),
		msg(llm.RoleUser, "after"),
	}
	rec, err := (compaction.Automatic{}).Compact(t.Context(), compaction.Request{
		Input: history, Trigger: compaction.TriggerClear, ResetContext: "developer:id",
	}, compaction.Env{})
	require.NoError(t, err)
	got, err := compaction.Apply(history, rec)
	require.NoError(t, err)
	assert.Equal(t, []string{"system: sys", "developer: " + mode, "user: after"}, texts(got))
}

func TestClear_PendingRulesAndSkillStayWithTask(t *testing.T) {
	history := []llm.Item{
		msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "before"), msg(llm.RoleAssistant, "done"),
		msg(llm.RoleDeveloper, contextprep.Open+"\ncurrent\n"+contextprep.Close),
		msg(llm.RoleDeveloper, "<skill>\n<name>deploy</name>\n</skill>"),
		msg(llm.RoleDeveloper, contextprep.Update(contextprep.DirectoryPrefix+"api", "current")),
		msg(llm.RoleUser, "$deploy api/main.go"),
	}
	assert.Equal(t, 3, compaction.Coverable(history))
	rec, err := compaction.NewClear(history, time.Now())
	require.NoError(t, err)
	got, err := compaction.Apply(history, rec)
	require.NoError(t, err)
	assert.Equal(t, history[3:], got[1:])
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
