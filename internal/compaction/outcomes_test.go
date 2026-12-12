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

		// A wait carrying a successful rerun can overtake the original
		// failure's notification. Both results must survive elision.
		early, late := success, failure
		early.Started, early.Sequence, early.Resolves, early.FromChild = 2, 2, failure.JobID, true
		late.Started, late.Sequence, late.FromChild = 4, 4, true
		reversed := req
		reversed.Receipts = []compaction.Receipt{{Outcome: early, Call: 2, Result: 3}, {Outcome: late, Call: 4, Result: 5}, req.Receipts[2]}
		rec, err = compaction.Automatic{}.Compact(t.Context(), reversed, env)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"c2", "c3"}, rec.Hidden())
	}
}

func TestIndependentFailuresSurviveLinkedReruns(t *testing.T) {
	t.Parallel()
	fail := func(id string, at uint64) compaction.Outcome {
		return compaction.Outcome{CallID: id, JobID: id, Started: at - 1, Sequence: at, Directory: "/work", Command: "build", Exit: new(1), Tail: id}
	}
	parent, child := fail("parent", 2), fail("child", 4)
	rerun := compaction.Outcome{CallID: "retry", JobID: "retry", Started: 5, Sequence: 6, Directory: "/work", Command: "build", Exit: new(0), Resolves: child.JobID}
	for _, test := range []struct {
		name, target, kept string
	}{
		{"late child resolves itself", "child", "parent"},
		{"child resolves an inherited job", "parent", "child"},
	} {
		t.Run(test.name, func(t *testing.T) {
			pass := rerun
			pass.Resolves = test.target
			outcomes := []compaction.Outcome{parent, child, child, pass, pass}
			facts := compaction.ExtractFacts(nil, outcomes...)
			require.Len(t, facts.Failing, 1)
			assert.Equal(t, test.kept, facts.Failing[0].Tail)
			out := compaction.Handoff(outcomes, 0)
			require.Len(t, out, 1)
			assert.Equal(t, test.kept, out[0].JobID)
			assert.Equal(t, []compaction.Outcome{pass}, compaction.Handoff(outcomes, 3))
		})
	}
	assert.Len(t, compaction.ExtractFacts(nil, parent, child).Failing, 2)
	assert.Empty(t, compaction.Handoff([]compaction.Outcome{parent, child, rerun}, 1), "only a new child job was resolved")

	// The confirmed rerun began after the first failure but before
	// the second. Its own later failure must not hide that resolution.
	rerun.Started, rerun.Resolves = 3, ""
	newer := fail("newer", 8)
	outcomes := []compaction.Outcome{parent, child, rerun, newer}
	unresolved := compaction.ExtractFacts(nil, outcomes...).Failing
	require.Len(t, unresolved, 2)
	assert.Equal(t, "child", unresolved[0].Tail)
	assert.Equal(t, "newer", unresolved[1].Tail)
	rerun.Resolves = parent.JobID
	assert.Equal(t, []compaction.Outcome{child, rerun, newer}, compaction.Handoff(outcomes, 1))
}

func TestHandoffResolvesOnlyVerifiedJobs(t *testing.T) {
	t.Parallel()
	a := compaction.Outcome{CallID: "a", JobID: "a", Started: 1, Sequence: 2, Directory: "/work", Command: "build", Exit: new(1), Tail: "first"}
	b, c := a, a
	b.CallID, b.JobID, b.Started, b.Sequence, b.Tail = "b", "b", 3, 4, "second"
	c.CallID, c.JobID, c.Started, c.Sequence, c.Tail = "c", "c", 5, 6, "third"
	rerun := compaction.Outcome{CallID: "pass", JobID: "pass", Started: 7, Sequence: 8, Directory: "/work", Command: "build", Exit: new(0)}
	all := []compaction.Outcome{a, b, c, rerun}
	assert.Empty(t, compaction.ExtractFacts(nil, all...).Failing)
	out := compaction.Handoff(all, 2)
	require.Len(t, out, 1)
	assert.Equal(t, "a", out[0].Resolves)
	assert.Equal(t, []string{"b"}, out[0].AlsoResolves)
	assert.Empty(t, rerun.Resolves)
	// The parent knows about another job with the same command,
	// independent of the child's successful run.
	got := compaction.ExtractFacts(nil, a, b, c, out[0]).Failing
	require.Len(t, got, 1)
	assert.Equal(t, "third", got[0].Tail)
	// A second handoff can forward a strict subset of the links.
	one := compaction.Handoff([]compaction.Outcome{b, a, out[0]}, 1)
	require.Len(t, one, 1)
	assert.Equal(t, "b", one[0].Resolves)
	assert.Empty(t, one[0].AlsoResolves)
	out[0].Directory = "/other"
	assert.Len(t, compaction.ExtractFacts(nil, a, b, out[0]).Failing, 2)
}

func TestLinkedRerunBeforeFailure(t *testing.T) {
	t.Parallel()
	fail := compaction.Outcome{CallID: "f", JobID: "f", Directory: "/work", Command: "build", Exit: new(1), Started: 9, Sequence: 9, FromChild: true}
	also := fail
	also.JobID = "also"
	pass := compaction.Outcome{CallID: "p", JobID: "p", Directory: "/work", Command: "build", Exit: new(0), Started: 4, Sequence: 4, FromChild: true, Resolves: "f", AlsoResolves: []string{"also"}}
	other := fail
	other.JobID, other.Tail = "other", "independent"
	for _, outcomes := range [][]compaction.Outcome{
		{pass, pass, fail, also, other, fail},
		{also, pass, other, fail, pass},
		{fail, also, pass, other},
	} {
		facts := compaction.ExtractFacts(nil, outcomes...)
		require.Len(t, facts.Failing, 1)
		require.Equal(t, other.Tail, facts.Failing[0].Tail)
		require.Equal(t, []compaction.Outcome{other}, compaction.Handoff(outcomes, 0))
	}
	// A later generation that finally receives an already-resolved
	// failure must not hand that stale failure up to another parent.
	require.Empty(t, compaction.Handoff([]compaction.Outcome{pass, fail, also}, 1))
	mixed := compaction.Handoff([]compaction.Outcome{also, pass, fail}, 1)
	require.Len(t, mixed, 1)
	require.Equal(t, also.JobID, mixed[0].Resolves)
	require.Empty(t, mixed[0].AlsoResolves)
	for _, mutate := range []func(*compaction.Outcome){
		func(o *compaction.Outcome) { o.Directory = "/elsewhere" },
		func(o *compaction.Outcome) { o.Directory = "" },
		func(o *compaction.Outcome) { o.Command += " " },
		func(o *compaction.Outcome) { o.Resolves = "unrelated" },
		func(o *compaction.Outcome) { o.Resolves = "" },
		func(o *compaction.Outcome) { o.Exit = nil },
		func(o *compaction.Outcome) { o.Started = 5 },
	} {
		unrelated := pass
		mutate(&unrelated)
		require.Len(t, compaction.ExtractFacts(nil, unrelated, fail).Failing, 1)
	}
}

func TestExtractFacts_PatchTargets(t *testing.T) {
	parent := compaction.Outcome{CallID: "p", JobID: "p", Directory: "/work", Edits: []compaction.FileChange{{Path: "x.go", Created: true, Added: 2}}}
	child := compaction.Outcome{CallID: "c", JobID: "c", Directory: "/work", FromChild: true, Edits: []compaction.FileChange{{Path: "./x.go", Deleted: true, Removed: 2}}}
	got := compaction.ExtractFacts(nil, parent, child).Changed
	require.Equal(t, []compaction.FileChange{{Path: "/work/x.go", Added: 2, Removed: 2}}, got)
	child.Directory = "/another"
	child.Edits[0].Path = "x.go"
	got = compaction.ExtractFacts(nil, parent, child).Changed
	require.Len(t, got, 2)
	require.True(t, got[0].Created)
	require.NotEqual(t, got[0].Path, got[1].Path)
	child.Edits[0].Path = "/work/x.go"
	got = compaction.ExtractFacts(nil, parent, child).Changed
	require.Len(t, got, 1)
	require.False(t, got[0].Created)
}
