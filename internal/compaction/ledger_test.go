package compaction_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// toolCall is a call to a tool with arguments given as a map.
func toolCall(id, name string, args map[string]any) llm.Item {
	b, _ := json.Marshal(args)

	return llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: id, Name: name, Arguments: string(b)}}
}

func bash(id, command, output string) []llm.Item {
	return []llm.Item{toolCall(id, "Bash", map[string]any{"command": command}), result(id, output)}
}

func applyPatch(id, text, output string) []llm.Item {
	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: id, Name: "apply_patch", Arguments: text, Custom: true}}

	return []llm.Item{call, result(id, output)}
}

func history(parts ...[]llm.Item) []llm.Item {
	var out []llm.Item
	for _, p := range parts {
		out = append(out, p...)
	}

	return out
}

const updatePatch = "*** Begin Patch\n*** Update File: internal/a.go\n@@ func A()\n keep\n-old one\n-old two\n+new one\n*** Add File: docs/b.md\n+line 1\n+line 2\n*** Delete File: gone.txt\n*** End Patch"

func TestHistoricalFacts(t *testing.T) {
	items := history(
		bash("c1", "cat internal/a.go docs/readme.md", "package a"),
		bash("c2", "go test ./...", "--- FAIL: TestA\nStderr:\nexit status 1\npanic: boom\nExit code: 1"),
		bash("c3", "go vet ./...", "Stderr:\nvet: bad\nExit code: 2"),
		bash("c2b", "go vet ./...", "ok"),
		applyPatch("c4", updatePatch, "Success. Updated the following files:\nM internal/a.go"),
		applyPatch("c5", "*** Begin Patch\n*** Add File: never.go\n+x\n*** End Patch", "apply_patch verification failed: exists"),
		[]llm.Item{toolCall("c6", "SkillUse", map[string]any{"name": "go-testing-patterns"}), result("c6", "# Skill body")},
		[]llm.Item{toolCall("c7", "spawn_agent", map[string]any{"message": "x"}), result("c7", `{"agent_id":"subagent-1","nickname":"Ada"}`)},
		[]llm.Item{toolCall("c8", "spawn_agent", map[string]any{"message": "y"}), result("c8", `{"agent_id":"subagent-2","nickname":"Bo"}`)},
		[]llm.Item{toolCall("c9", "close_agent", map[string]any{"target": "subagent-2"}), result("c9", `{"previous_status":"completed"}`)},
		[]llm.Item{toolCall("c10", "ViewImage", map[string]any{"path": "shots/ui.png"}), result("c10", "")},
	)
	f := compaction.HistoricalFacts(items)
	assert.Equal(t, []compaction.FileChange{
		{Path: "internal/a.go", Added: 1, Removed: 2},
		{Path: "docs/b.md", Added: 2, Created: true},
		{Path: "gone.txt", Deleted: true},
	}, f.Changed, "only patches that applied count; context lines are not changes")
	require.Len(t, f.Failing, 1, "go vet passed on its last run")
	assert.Equal(t, compaction.FailedCommand{Command: "go test ./...", Exit: 1, Tail: "exit status 1\npanic: boom"}, f.Failing[0])
	assert.Equal(t, []string{"docs/readme.md", "shots/ui.png"}, f.Read, "changed files are listed once, as changed")
	assert.Equal(t, []string{"go-testing-patterns"}, f.Skills)
	assert.Equal(t, []string{"subagent-1 (Ada)"}, f.Agents)
}

// TestHistoricalFacts_RecordedFunctionPatch: a call recorded when apply_patch
// was a function tool has the patch in "input", and its changes count as a
// raw patch's do.
func TestHistoricalFacts_RecordedFunctionPatch(t *testing.T) {
	call := toolCall("c1", "apply_patch", map[string]any{"input": updatePatch})
	f := compaction.HistoricalFacts([]llm.Item{call, result("c1", "Success. Updated the following files:\nM internal/a.go")})
	assert.Equal(t, []compaction.FileChange{
		{Path: "internal/a.go", Added: 1, Removed: 2},
		{Path: "docs/b.md", Added: 2, Created: true},
		{Path: "gone.txt", Deleted: true},
	}, f.Changed)
}

func TestPathsIn(t *testing.T) {
	assert.Equal(t, []string{"a.go", "b/c.go", "main.rs"}, compaction.PathsIn("cat a.go b/c.go main.rs"))
	assert.Equal(t, []string{"internal/x/y.go"}, compaction.PathsIn(`sed -n '1,40p' internal/x/y.go`))
	assert.Empty(t, compaction.PathsIn("ls -la"))
}

func TestHistoricalLedger(t *testing.T) {
	items := history(
		bash("c1", "cat internal/a.go docs/readme.md", "package a"),
		bash("c2", "go test ./...", "Stderr:\npanic: boom\nExit code: 1"),
		applyPatch("c4", updatePatch, "Success. Updated the following files:\nM internal/a.go"),
		[]llm.Item{toolCall("c6", "SkillUse", map[string]any{"name": "go-testing-patterns"}), result("c6", "# Skill")},
	)
	got := compaction.HistoricalLedger(items, "keep the failing test names", 0)
	assert.Equal(t, "<uah_state_ledger>\nFacts uah read from the tool calls this summary replaces:\n"+
		"Changed files (apply_patch): internal/a.go (+1 −2); docs/b.md (new, +2); gone.txt (deleted)\n"+
		"Failing commands (their last run failed): `go test ./...` exit 1: panic: boom\n"+
		"Files read: docs/readme.md\n"+
		"Skills loaded (SkillUse again for the body): go-testing-patterns\n"+
		"Compaction focus: keep the failing test names\n"+
		"</uah_state_ledger>", got)
	assert.Empty(t, compaction.Ledger(history(bash("c1", "echo hi", "hi")), ""), "no facts, no ledger")
}

func TestLedger_StaysUnderItsCap(t *testing.T) {
	var parts [][]llm.Item
	var outcomes []compaction.Outcome
	for i := range 400 {
		id := fmt.Sprint(i)
		outcomes = append(outcomes, compaction.Outcome{
			CallID: id, JobID: id, Sequence: uint64(i + 1), Command: fmt.Sprintf("go test ./pkg%d/...", i), Directory: "/project", Exit: new(1), Tail: strings.Repeat("e", 900),
			Edits: []compaction.FileChange{{Path: fmt.Sprintf("new%d/%s.go", i, strings.Repeat("n", 50)), Added: 1, Created: true}},
			Read:  fmt.Sprintf("fixtures/%d/image.png", i), Skill: "skill" + id, AgentID: "worker-" + id, Nickname: "Test",
		})
		parts = append(parts,
			bash(fmt.Sprintf("r%d", i), fmt.Sprintf("cat pkg%d/file%d.go", i, i), "x"),
			bash(fmt.Sprintf("f%d", i), fmt.Sprintf("go test ./pkg%d/...", i), "Stderr:\n"+strings.Repeat("e", 900)+"\nExit code: 1"),
			applyPatch(fmt.Sprintf("p%d", i), fmt.Sprintf("*** Begin Patch\n*** Add File: new%d/%s.go\n+x\n*** End Patch", i, strings.Repeat("n", 50)), "Success."),
		)
	}
	items := history(parts...)
	focus := strings.Repeat("focus ", 100)
	got := compaction.LedgerWithin(items, focus, 0, outcomes...)
	assert.LessOrEqual(t, compaction.ApproxTokens(got), compaction.LedgerMaxTokens, "including the frame")
	assert.Contains(t, got, "go test ./pkg399/...")
	assert.Contains(t, got, "new399/")
	assert.Contains(t, got, "file399.go", "the newest entries stay")
	const higher = 2 * compaction.LedgerMaxTokens
	large := compaction.LedgerWithin(items, focus, higher, outcomes...)
	assert.Greater(t, compaction.ApproxTokens(large), compaction.LedgerMaxTokens, "respect an explicit larger budget")
	assert.LessOrEqual(t, compaction.ApproxTokens(large), higher)
	assert.Greater(t, strings.Count(large, "go test"), strings.Count(got, "go test"))
	huge := compaction.LedgerWithin(items, focus, math.MaxInt, outcomes...)
	assert.Contains(t, huge, "go test ./pkg0/...", "scaling a valid token count must not overflow")
	assert.Contains(t, got, "earlier not listed")
}

func TestApply_SendsTheLedgerAfterTheSummary(t *testing.T) {
	input := []llm.Item{msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "fix it"), call("c1"), result("c1", "out"), msg(llm.RoleUser, "next")}
	rec, err := compaction.NewRecord(input, "SUMMARY", compaction.TriggerManual, "", time.Time{})
	require.NoError(t, err)
	rec.Ledger = "<uah_state_ledger>\nx\n</uah_state_ledger>"
	out, err := compaction.Apply(input, rec)
	require.NoError(t, err)
	assert.Equal(t, []string{"system: sys", "user: fix it", "user: " + compaction.SummaryPrefix + "\nSUMMARY\n\n<uah_state_ledger>\nx\n</uah_state_ledger>", "user: next"}, texts(out))
}

// TestLedgerWithin_ScalesEachSection: a larger cap keeps more of each
// list, and stays under it.
func TestLedgerWithin_ScalesEachSection(t *testing.T) {
	var parts [][]llm.Item
	var outcomes []compaction.Outcome
	for i := range 200 {
		id := fmt.Sprint(i)
		outcomes = append(outcomes, compaction.Outcome{CallID: id, JobID: id, Command: fmt.Sprintf("go test ./pkg%d/...", i), Exit: new(1), Tail: "FAIL"})
		parts = append(parts, bash(fmt.Sprintf("c%d", i), fmt.Sprintf("go test ./pkg%d/...", i), "FAIL\nExit code: 1"))
	}
	items := history(parts...)
	ledger := func(tokens int) string { return compaction.LedgerWithin(items, "", tokens, outcomes...) }
	small, large := ledger(850), ledger(4*850)
	assert.Greater(t, strings.Count(large, "go test"), 3*strings.Count(small, "go test"))
	assert.LessOrEqual(t, compaction.ApproxTokens(large), 4*850+30, "the cap and the frame")
	assert.Equal(t, ledger(0), ledger(compaction.LedgerMaxTokens), "0 is the default cap")
	assert.Equal(t, compaction.Ledger(items, ""), compaction.LedgerWithin(items, "", 0))
}

// TestLedgerWithin_TinyCap: at the smallest positive cap each section's
// budget is under the "…" marker (0 or 1 byte), and the ledger still
// renders every nonempty section instead of slicing out of range.
func TestLedgerWithin_TinyCap(t *testing.T) {
	items := history(
		applyPatch("p1", updatePatch, "Success."),
		bash("f1", "go test ./...", "Stderr:\npanic: boom\nExit code: 1"),
		bash("r1", "cat docs/readme.md", "x"),
		[]llm.Item{toolCall("s1", "SkillUse", map[string]any{"name": "go-testing-patterns"}), result("s1", "body")},
	)
	var got string
	require.NotPanics(t, func() {
		got = compaction.LedgerWithin(items, "keep the failing test names", 1, compaction.Outcome{
			CallID: "c", JobID: "j", Command: "build", Exit: new(1), Read: "docs/readme.md", Skill: "go-testing-patterns",
			Edits: []compaction.FileChange{{Path: "main.go"}},
		})
	})
	for _, section := range []string{"Changed files", "Failing commands", "Files read", "Skills loaded", "Compaction focus"} {
		assert.Contains(t, got, section)
	}
	assert.Contains(t, got, "…")
}

func TestLedgerWithin_ShortFailureFitsSmallLimit(t *testing.T) {
	got := compaction.LedgerWithin(nil, "", 128, compaction.Outcome{
		JobID: "job", CallID: "call", Command: "go test", Exit: new(2),
	})
	assert.Contains(t, got, "go test")
	assert.Contains(t, got, "exit 2")
	assert.LessOrEqual(t, compaction.ApproxTokens(got), 128)
}

func TestLedger_SkillsFollowTranscriptOrder(t *testing.T) {
	t.Parallel()
	mention := func(name string) llm.Item {
		return msg(llm.RoleDeveloper, "<skill>\n<name>"+name+"</name>\nbody\n</skill>")
	}
	load := func(id string) llm.Item {
		return toolCall(id, "SkillUse", map[string]any{"name": "requested"})
	}
	older := compaction.Outcome{CallID: "c", JobID: "old", Skill: "old-skill"}
	newer := compaction.Outcome{CallID: "c", JobID: "new", Skill: "new-skill"}
	items := []llm.Item{load("c"), result("c", "skill"), mention("mention-1"), msg(llm.RoleUser, "first")}
	assert.Equal(t, []string{"old-skill", "mention-1"}, compaction.ExtractFacts(items, older, older).Skills)
	assert.Equal(t, []string{"old-skill", "mention-1"}, compaction.ExtractFacts(append([]llm.Item{mention("mention-1")}, items...), older).Skills)

	initial := []llm.Item{msg(llm.RoleSystem, "sys"), mention("cleared"), msg(llm.RoleAssistant, "old answer")}
	clearRec, err := compaction.NewClear(initial, time.Now())
	require.NoError(t, err)
	input := append(initial, items...)
	input = append(input, load("c"), result("c", "skill"), mention("mention-2"), msg(llm.RoleUser, "second"), msg(llm.RoleAssistant, "done"))
	req := compaction.Request{Input: input, Latest: &clearRec, Trigger: compaction.TriggerManual, Start: time.Now(),
		Receipts: []compaction.Receipt{{Outcome: older, Call: 3, Result: 4}, {Outcome: newer, Call: 7, Result: 8}}}
	env := compaction.Env{Window: 100000, Summarize: func(context.Context, []llm.Item) (compaction.Summary, error) {
		return compaction.Summary{Text: "summary"}, nil
	}}
	rec, err := compaction.Automatic{}.Compact(t.Context(), req, env)
	require.NoError(t, err)
	assert.Contains(t, rec.Ledger, "old-skill; mention-1; new-skill; mention-2")
	assert.NotContains(t, rec.Ledger, "cleared")
	env.Settings.LedgerTokens = 72
	rec, err = compaction.Automatic{}.Compact(t.Context(), req, env)
	require.NoError(t, err)
	assert.Contains(t, rec.Ledger, "(3 earlier not listed) mention-2")
	assert.NotContains(t, rec.Ledger, "new-skill")
}

func TestLedger_ReceiptScope(t *testing.T) {
	t.Parallel()
	fail := compaction.Outcome{JobID: "build", CallID: "c", Exit: new(1), Directory: "/old", Command: "make"}
	edit := compaction.Outcome{JobID: "edit", CallID: "p", Directory: "/old", Edits: []compaction.FileChange{{Path: "gone.go", Added: 4}}}
	wait := func(id string) llm.Item {
		return toolCall(id, "wait_agent", map[string]any{"targets": []string{"child"}})
	}
	for _, delivered := range []bool{false, true} {
		initial := []llm.Item{msg(llm.RoleSystem, "sys"), wait("first"), result("first", "child"), msg(llm.RoleAssistant, "old")}
		clearRec, err := compaction.NewClear(initial, time.Now())
		require.NoError(t, err)
		input := append(initial, wait("retry"), result("retry", "child"), msg(llm.RoleAssistant, "done"))
		req := compaction.Request{Input: input, Latest: &clearRec, Trigger: compaction.TriggerManual, Start: time.Now()}
		for _, o := range []compaction.Outcome{fail, edit} {
			o.FromChild = true
			if delivered {
				req.Receipts = append(req.Receipts, compaction.Receipt{Outcome: o, Call: 1, Result: 2})
			}
			req.Receipts = append(req.Receipts, compaction.Receipt{Outcome: o, Call: 4, Result: 5})
		}
		req.Receipts = append(req.Receipts, compaction.Receipt{
			Outcome: compaction.Outcome{CallID: "p", JobID: "fresh", FromChild: true, Edits: []compaction.FileChange{{Path: "fresh.go", Added: 1}}},
			Call:    4, Result: 5,
		})
		ledger := receiptLedger(t, req)
		assert.Contains(t, ledger, "fresh.go")
		if delivered {
			assert.NotContains(t, ledger, "gone.go")
			assert.NotContains(t, ledger, "make")
		} else {
			assert.Contains(t, ledger, "gone.go")
			assert.Contains(t, ledger, "make")
		}
	}
}

func TestLedger_ImageAliasByCall(t *testing.T) {
	t.Parallel()
	image := func() llm.Item {
		return toolCall("i", "ViewImage", map[string]any{"path": "assets/logo.png"})
	}
	read := compaction.Outcome{CallID: "i", JobID: "read", Read: "/work/assets/logo.png", ReadAs: "assets/logo.png"}
	for _, earlier := range []bool{false, true} {
		initial := []llm.Item{msg(llm.RoleSystem, "sys"), msg(llm.RoleAssistant, "old")}
		clearRec, err := compaction.NewClear(initial, time.Now())
		require.NoError(t, err)
		input := initial
		if earlier {
			input = append(input, image(), result("i", "failed"))
		}
		i := len(input)
		input = append(input, image(), result("i", "verified"), msg(llm.RoleAssistant, "done"))
		ledger := receiptLedger(t, compaction.Request{Input: input, Latest: &clearRec, Trigger: compaction.TriggerManual, Start: time.Now(),
			Receipts: []compaction.Receipt{{Outcome: read, Call: i, Result: i + 1}}})
		assert.Contains(t, ledger, "Files read: /work/assets/logo.png")
		if earlier {
			assert.Contains(t, ledger, "Files mentioned: assets/logo.png")
		} else {
			assert.NotContains(t, ledger, "Files mentioned")
		}
	}
	items := append(bash("b", "cat assets/logo.png", ""), image())
	assert.Equal(t, []string{"assets/logo.png"}, compaction.ExtractFacts(items, read).Mentioned)
	assert.Equal(t, []string{"assets/logo.png"}, compaction.ExtractFacts([]llm.Item{image(), image()}, read).Mentioned)
}

func receiptLedger(t *testing.T, req compaction.Request) string {
	t.Helper()
	env := compaction.Env{Window: 100000, Summarize: func(context.Context, []llm.Item) (compaction.Summary, error) {
		return compaction.Summary{Text: "summary"}, nil
	}}
	rec, err := compaction.Automatic{}.Compact(t.Context(), req, env)
	require.NoError(t, err)
	return rec.Ledger
}
