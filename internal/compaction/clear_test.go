package compaction_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/contextbuilder"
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

func TestClear_ReplayDeadline(t *testing.T) {
	sys := msg(llm.RoleSystem, "sys")
	slow, fast := call("slow"), call("fast")
	waiting := compaction.MarkProgress(result("slow", contextbuilder.ToolCallRunningPayload))
	progress := compaction.MarkProgress(result("slow", "Still running after 5 seconds. The call continues in the background, and its result arrives in a later turn.\nOutput so far:\nprivate"))
	finished := result("fast", "done")
	steer, answer := msg(llm.RoleUser, "progress"), msg(llm.RoleAssistant, "waiting")
	fresh := msg(llm.RoleUser, "fresh")
	for _, tc := range []struct {
		name         string
		live, replay []llm.Item
	}{
		{"steer", []llm.Item{sys, slow, waiting, steer, answer, progress}, []llm.Item{sys, slow, waiting, steer, answer}},
		{"rewound steer", []llm.Item{sys, slow, waiting}, []llm.Item{sys, slow}},
		{"parallel", []llm.Item{sys, slow, fast, finished, progress}, []llm.Item{sys, slow, fast, waiting, finished}},
		{"completed", []llm.Item{sys, slow, waiting, steer, answer, progress, result("slow", "private")}, []llm.Item{sys, slow, waiting, steer, answer, result("slow", "rerendered")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, err := compaction.NewClear(tc.live, time.Now())
			require.NoError(t, err)
			if tc.name != "completed" {
				rec.ClearedResults = []string{"slow"}
			}
			_, ok := rec.RestoreClear(tc.live)
			require.False(t, ok, "leave a matching live cut alone")
			resumed := tc.replay
			if tc.name != "completed" {
				resumed = append(resumed, result("slow", "late"))
			}
			resumed = append(resumed, fresh, slow, result("slow", "new result"))
			restored, ok := rec.RestoreClear(resumed)
			require.True(t, ok)
			require.Equal(t, len(tc.replay)-1, restored.Floor)
			got, err := compaction.Apply(resumed, restored)
			require.NoError(t, err)
			require.Equal(t, []llm.Item{sys, fresh, slow, result("slow", "new result")}, got)
			resumed[1] = call("other")
			_, ok = rec.RestoreClear(resumed)
			require.False(t, ok, "do not accept a different call")
		})
	}
}

func TestClear_LateResultAcrossAnotherSummary(t *testing.T) {
	history := []llm.Item{msg(llm.RoleSystem, "sys"), call("old"), msg(llm.RoleUser, "fresh")}
	clear, err := compaction.NewClear(history, time.Now())
	require.NoError(t, err)
	clear.ClearedResults = []string{"old"}
	history = append(history, msg(llm.RoleAssistant, "done"))
	rec, err := (compaction.Automatic{}).Compact(t.Context(), compaction.Request{
		Input: history, Trigger: compaction.TriggerManual, Latest: &clear,
	}, compaction.Env{Window: 100_000, Summarize: func(context.Context, []llm.Item) (compaction.Summary, error) {
		return compaction.Summary{Text: "summary"}, nil
	}})
	require.NoError(t, err)
	tail := []llm.Item{result("old", "private"), result("other", "ordinary"), call("old"), result("old", "fresh")}
	got := compaction.ProjectTail(tail, rec)
	require.Len(t, got, 3)
	assert.Contains(t, texts(got)[0], "ordinary")
	assert.Equal(t, tail[2:], got[1:])
}

func TestClear_DeadlineAtUnchangedSummaryFloor(t *testing.T) {
	sys, old := msg(llm.RoleSystem, "sys"), call("same")
	waiting := compaction.MarkProgress(result("same", contextbuilder.ToolCallRunningPayload))
	progress := compaction.MarkProgress(result("same", "Still running after 5 seconds. The call continues in the background, and its result arrives in a later turn."))
	history := []llm.Item{sys, old, waiting, msg(llm.RoleUser, "steer"), msg(llm.RoleAssistant, "waiting"), progress}
	clear, err := compaction.NewClear(history, time.Now())
	require.NoError(t, err)
	clear.ClearedResults = []string{"same"}
	rec, err := (compaction.Automatic{}).Compact(t.Context(), compaction.Request{
		Input: append(history, msg(llm.RoleAssistant, "answer")), Latest: &clear, Trigger: compaction.TriggerManual,
	}, compaction.Env{
		Window: 100_000, Settings: compaction.Settings{KeepCalls: compaction.DefaultKeepCalls},
		Summarize: func(context.Context, []llm.Item) (compaction.Summary, error) {
			return compaction.Summary{Text: "summary"}, nil
		},
	})
	require.NoError(t, err)
	require.Equal(t, clear.Floor, rec.Covered)
	fresh := result("same", "fresh")
	replay := append(history[:len(history)-1], result("same", "private"), old, fresh)
	restored, ok := rec.RestoreClear(replay)
	require.True(t, ok)
	view, err := compaction.Apply(replay, restored)
	require.NoError(t, err)
	require.Equal(t, []llm.Item{sys, old, fresh}, view)
}

func TestClear_DuplicatesInRetainedTail(t *testing.T) {
	input := []llm.Item{msg(llm.RoleSystem, "sys"), call("same")}
	clear, err := compaction.NewClear(input, time.Now())
	require.NoError(t, err)
	clear.ClearedResults = []string{"same"}
	clear.SupersededCalls = map[string]map[int]bool{"same": {2: true}}
	input = append(input, call("same"), result("same", "refused"), msg(llm.RoleUser, "next"))
	input = append(input, call("same"), call("same"), result("same", "refused"), result("same", "private"))
	input = append(input, call("same"), result("same", "fresh"), msg(llm.RoleUser, "pending"))
	rec, err := (compaction.Automatic{}).Compact(t.Context(), compaction.Request{
		Input: input, Trigger: compaction.TriggerManual, Latest: &clear,
	}, compaction.Env{Window: 100_000, Settings: compaction.Settings{KeepCalls: 3}, Summarize: func(context.Context, []llm.Item) (compaction.Summary, error) {
		return compaction.Summary{Text: "summary"}, nil
	}})
	require.NoError(t, err)
	require.Greater(t, rec.Covered, clear.Covered)
	tail := compaction.ProjectTail(input[1+rec.Covered:], rec)
	assert.Equal(t, input[len(input)-3:], tail[len(tail)-3:])
	assert.NotContains(t, fmt.Sprint(tail), "private")
}

func TestClear_OverlappingReuseCannotRevealDesktopResult(t *testing.T) {
	history := []llm.Item{msg(llm.RoleSystem, "sys"), call("same")}
	clear, err := compaction.NewClear(history, time.Now())
	require.NoError(t, err)
	clear.ClearedResults = []string{"same"}
	for _, order := range [][]llm.Item{
		{result("same", "private"), result("same", "refused")},
		{result("same", "refused"), result("same", "private")},
	} {
		tail := append([]llm.Item{call("same")}, order...)
		view, err := compaction.Apply(append(history, tail...), clear)
		require.NoError(t, err)
		assert.NotContains(t, fmt.Sprint(view), "private")
		assert.NotContains(t, fmt.Sprint(compaction.ProjectTail(tail, clear)), "private")
		fresh := []llm.Item{call("same"), result("same", "fresh")}
		got := compaction.ProjectTail(append(tail, fresh...), clear)
		assert.Equal(t, fresh, got[len(got)-2:], "both overlapping calls have finished")
	}
}

func TestClear_ReusedRunningCallGetsSafePlaceholder(t *testing.T) {
	rec := compaction.Record{ClearedResults: []string{"same"}}
	progress := compaction.MarkProgress(result("same", "Still running after 5s. The call continues in the background, and its result arrives in a later turn.\nprivate"))
	placeholder := compaction.MarkProgress(result("same", contextbuilder.ToolCallRunningPayload))
	tail := []llm.Item{progress, call("same"), progress, placeholder}
	require.Equal(t, []llm.Item{call("same"), placeholder}, compaction.ProjectTail(tail, rec))
	for _, order := range [][]llm.Item{
		{result("same", "private"), result("same", "local")},
		{result("same", "local"), result("same", "private")},
	} {
		done := append(tail, order...)
		done = append(done, call("same"), result("same", "fresh"))
		view := compaction.ProjectTail(done, rec)
		require.NotContains(t, fmt.Sprint(view), "private")
		require.Equal(t, done[len(done)-2:], view[len(view)-2:])
	}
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

func TestClear_PendingInstructionsStaySupersededAfterElision(t *testing.T) {
	t.Parallel()
	history := []llm.Item{msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "before"), msg(llm.RoleAssistant, "done")}
	clear, err := (compaction.Automatic{}).Compact(t.Context(), compaction.Request{
		Input: history, Trigger: compaction.TriggerClear, ResetContext: "response:before",
	}, compaction.Env{})
	require.NoError(t, err)
	obsolete := msg(llm.RoleDeveloper, contextprep.Update(contextprep.DirectoryPrefix+"api", "obsolete policy"))
	steer := msg(llm.RoleUser, "read api/item.go")
	fresh := msg(llm.RoleDeveloper, contextprep.Open+"\nnew baseline\n"+contextprep.Close)
	later := append(history, obsolete, steer, fresh)
	later = append(later, calls(14, func(int) int { return 500 })...)
	later = append(later, msg(llm.RoleUser, "continue"))
	check := func(view []llm.Item) {
		t.Helper()
		require.NotContains(t, view, obsolete)
		require.Contains(t, view, steer)
		require.Contains(t, view, fresh)
	}
	before, err := compaction.Apply(later, clear)
	require.NoError(t, err)
	check(before)
	for _, shape := range []compaction.ElideShape{compaction.ShapeStub, compaction.ShapeDelete} {
		env := compaction.Env{Window: 100_000, Limit: 50_000, Settings: compaction.Settings{Elision: compaction.DefaultElision}}
		env.Settings.Elision.Shape = shape
		req := compaction.Request{Input: later, Latest: &clear, Trigger: compaction.TriggerAuto, Start: time.Now()}
		r, err := (compaction.Automatic{}).Compact(t.Context(), req, env)
		require.NoError(t, err)
		require.Equal(t, compaction.StrategyElide, r.Stats.Strategy)
		require.Equal(t, compaction.TriggerAuto, r.Trigger)
		require.Equal(t, clear.Covered, r.Covered)
		view, err := compaction.Apply(later, r)
		require.NoError(t, err)
		check(view)
		require.Equal(t, view[1:], compaction.ProjectTail(later[1+r.Covered:], r))
		req.Latest, req.Trigger = &r, compaction.TriggerManual
		env.Summarize = func(_ context.Context, view []llm.Item) (compaction.Summary, error) {
			check(view)
			return compaction.Summary{Text: "summary"}, nil
		}
		summary, err := (compaction.Automatic{}).Compact(t.Context(), req, env)
		require.NoError(t, err)
		after, err := compaction.Apply(later, summary)
		require.NoError(t, err)
		check(after)
	}
}
