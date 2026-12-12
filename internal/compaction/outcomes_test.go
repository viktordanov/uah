package compaction_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

func TestExtractFacts_RequiresTerminalEvidence(t *testing.T) {
	items := history(
		bash("a", "printf 'Exit code: 7' > written.go", "Exit code: 7"),
		bash("b", "cat missing.go", "Unknown error"),
		applyPatch("c", updatePatch, "Success."),
		[]llm.Item{toolCall("d", "ViewImage", map[string]any{"path": "bad.png"}), result("d", "err")},
	)
	f := compaction.ExtractFacts(items)
	assert.Empty(t, f.Failing)
	assert.Empty(t, f.Changed)
	assert.Empty(t, f.Read)
	assert.Equal(t, []string{"written.go", "missing.go", "bad.png"}, f.Mentioned)

	patch := compaction.Outcome{CallID: "c", JobID: "job", Sequence: 9, Edits: []compaction.FileChange{{Path: "actual.go", Added: 2, Removed: 1}}}
	f = compaction.ExtractFacts(items, patch, patch)
	assert.Equal(t, patch.Edits, f.Changed, "an observed operation counts once, with its applied diff")
}

func TestExtractFacts_OnlyVerifiedRerunResolvesFailure(t *testing.T) {
	failure := compaction.Outcome{CallID: "a", JobID: "job1", Started: 1, Sequence: 6, Command: "go test", Directory: "/a", Exit: new(1)}
	pass := compaction.Outcome{CallID: "a", JobID: "job2", Started: 7, Sequence: 8, Command: "go test", Directory: "/a", Exit: new(0)}
	for _, modify := range []func(*compaction.Outcome){
		func(o *compaction.Outcome) { o.Directory = "/b" },
		func(o *compaction.Outcome) { o.Directory = "" },
		func(o *compaction.Outcome) { o.Command = "go test " },
		func(o *compaction.Outcome) { o.Started = 4 },
		func(o *compaction.Outcome) { o.Exit = nil },
		func(o *compaction.Outcome) { o.JobID = failure.JobID },
		func(o *compaction.Outcome) { o.CallID = "" },
	} {
		other := pass
		modify(&other)
		facts := compaction.ExtractFacts(nil, failure, other)
		require.Len(t, facts.Failing, 1, "%+v", other)
		assert.Equal(t, "/a", facts.Failing[0].Directory)
	}
	assert.Empty(t, compaction.ExtractFacts(nil, failure, pass).Failing)
	resolved := pass
	resolved.Resolves = failure.JobID
	assert.Equal(t, []compaction.Outcome{resolved}, compaction.Handoff([]compaction.Outcome{failure, pass}, 1))
	assert.Empty(t, compaction.ExtractFacts(nil, failure, resolved).Failing)
	later := failure
	later.JobID = "independent"
	later.Sequence = 9
	resolved.Started, resolved.Sequence = 10, 10
	assert.Len(t, compaction.ExtractFacts(nil, failure, later, resolved).Failing, 1, "a late child notification cannot resolve another job")
	assert.Empty(t, compaction.Handoff([]compaction.Outcome{failure, pass}, 0))
	assert.Empty(t, compaction.Handoff([]compaction.Outcome{failure}, 1), "a fork's history stays in the parent once")
}

func TestCoverable_LateResultBesidePendingSkill(t *testing.T) {
	base := []llm.Item{msg(llm.RoleSystem, "s"), msg(llm.RoleUser, "before"), call("c")}
	skill := msg(llm.RoleDeveloper, "<skill>\n<name>new</name>\nbody\n</skill>")
	user := msg(llm.RoleUser, "$new")
	late := result("c", "late output")
	for _, tail := range [][]llm.Item{{skill, user, late}, {skill, late, user}, {user, late}, {late}} {
		input := history(base, tail)
		want := 2
		if len(tail) == 1 {
			want = 3
		}
		assert.Equal(t, want, compaction.Coverable(input))
	}
}

func TestAutomatic_KeepResolvingRerun(t *testing.T) {
	t.Parallel()
	input := append([]llm.Item{msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "task")}, calls(14, func(int) int { return 500 })...)
	input = append(input, msg(llm.RoleUser, "more"))
	failure := compaction.Outcome{CallID: "c0", JobID: "job0", Started: 1, Sequence: 2, Directory: "/work", Command: "build", Exit: new(1)}
	success := compaction.Outcome{CallID: "c1", JobID: "job1", Started: 3, Sequence: 4, Directory: "/work", Command: "build", Exit: new(0)}
	unrelated := success
	unrelated.JobID, unrelated.CallID, unrelated.Directory = "job2", "c2", "/other"
	req := compaction.Request{Input: input, Trigger: compaction.TriggerAuto, Start: time.Now(), Receipts: []compaction.Receipt{
		{Outcome: failure, Call: 2, Result: 3},
		{Outcome: success, Call: 4, Result: 5},
		{Outcome: unrelated, Call: 6, Result: 7},
	}}
	env := compaction.Env{Window: 100_000, Limit: 50_000, Model: "gpt-6.2-astra", Settings: compaction.Settings{Elision: compaction.DefaultElision}}
	for _, shape := range []compaction.ElideShape{compaction.ShapeStub, compaction.ShapeDelete} {
		env.Settings.Elision.Shape = shape
		rec, err := compaction.Automatic{}.Compact(t.Context(), req, env)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"c2", "c3"}, rec.Hidden())
		after, err := compaction.Apply(input, rec)
		require.NoError(t, err)
		assert.Equal(t, input[:6], after[:6])
	}
}
