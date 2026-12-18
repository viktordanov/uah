package render_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/patch"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
)

func TestMixedGroupOrderBetweenUpdates(t *testing.T) {
	s := base()
	draw := func() string { return plainScreen(galleryScreen(s, render.Amber)) }
	names := []string{
		"SkillUse", "mcp__ctx__grep", "computer_use", "list_mcp_resources",
		"computer_use", "computer_use", "mcp__ctx__cat", "computer_use",
		"mcp__ctx__grep", "computer_use", "computer_use",
	}
	for i, name := range names {
		id := fmt.Sprint(i)
		s = apply(s, core.TurnStarted{Turn: i + 1}, core.ToolCalled{At: t0, CallID: id, Name: name, Label: "step " + id},
			core.ToolStarted{At: t0, CallID: id})
	}
	for i := len(names) - 1; i >= 0; i-- {
		s = apply(s, core.ToolFinished{CallID: fmt.Sprint(i), OK: true})
	}
	s = apply(s, engine.ToolOutput{CallID: "1", Result: "found the file"})
	const first = "1 skill · 4 MCP calls · 6 Computer Use calls"
	require.Contains(t, draw(), "▸ "+first, "order by first call despite reverse completions")
	s = apply(s, engine.TextDelta{ItemID: "next", Text: "Next I’ll run the tests."})
	for _, c := range []call{
		{id: "a", name: "computer_use", args: "open window", ok: true},
		bash("b", "go test ./...", true, "exit 0", 0, ""),
		{id: "c", name: "mcp__ctx__cat", args: "{}", ok: true},
		{id: "d", name: "SkillUse", args: "testing", ok: true},
	} {
		s = apply(s, c.events()...)
	}
	const second = "▸ 1 Computer Use call · 1 command · 1 MCP call · 1 skill"
	closed := draw()
	require.Contains(t, closed, first)
	require.Contains(t, closed, "Next I’ll")
	require.Contains(t, closed, second)
	assert.Less(t, strings.Index(closed, first), strings.Index(closed, "Next I’ll"))
	assert.Less(t, strings.Index(closed, "Next I’ll"), strings.Index(closed, second))
	assert.NotContains(t, closed, "found the file")
	s = apply(s, state.ToggleToolGroup{Key: "call:0"})
	open := draw()
	assert.Contains(t, open, "▾ "+first)
	assert.Contains(t, open, second)
	assert.Contains(t, open, "found the file")
	assert.Contains(t, open, "list_mcp_resources")
	assert.Less(t, strings.Index(open, "found the file"), strings.Index(open, "step 2"))
	assert.NotContains(t, open, "go test")
	s = apply(s, state.ToggleDetails{})
	full := draw()
	assert.NotContains(t, full, first)
	assert.Contains(t, full, "go test")
	assert.Contains(t, full, "step 10")
}

func TestMixedGroupExpandsIndividualSkills(t *testing.T) {
	s := base()
	for _, c := range []call{
		{id: "a", name: "SkillUse", args: "planning", ok: true},
		{id: "b", name: "SkillUse", args: "testing", ok: true},
		{id: "c", name: "mcp__ctx__cat", args: "{}", ok: true},
	} {
		s = apply(s, c.events()...)
	}
	cache := render.NewCache(render.Amber)
	draw := func() string {
		out, _ := render.Screen(s, cache, render.Frame{Width: 80, Height: 25, Composer: "λ ", ComposerHeight: 1})
		return plainScreen(out)
	}
	require.Contains(t, draw(), "▸ 2 skills · 1 MCP call")
	s = apply(s, state.ToggleToolGroup{Key: "call:a"})
	open := draw()
	require.Equal(t, 2, strings.Count(open, "SKILL"))
	assert.Equal(t, 1, strings.Count(open, "planning"))
	assert.Equal(t, 1, strings.Count(open, "testing"))
	s.NoToolGroups = true
	off := draw()
	assert.Contains(t, off, "planning, testing")
	assert.NotContains(t, off, "2 skills")
	s.NoToolGroups = false
	assert.Equal(t, open, draw())
}

func TestMixedGroupFailureAndLiveCounts(t *testing.T) {
	s := apply(base(), bash("a", "rg missing", false, "exit 1", 0, "").events()...)
	s = apply(s, call{id: "b", name: "mcp__ctx__grep", args: "{}", ok: true}.events()...)
	cache := render.NewCache(render.Amber)
	draw := func(w int) string {
		out, _ := render.Screen(s, cache, render.Frame{Width: w, Height: 25, Composer: "λ ", ComposerHeight: 1})
		return plainScreen(out)
	}
	assert.Contains(t, draw(100), "▸ 1 command · 1 MCP call")
	assert.NotContains(t, draw(100), "failed", "a search without matches is routine")
	s = apply(s, engine.ToolOutput{CallID: "a", Error: "path unavailable"})
	for _, id := range []string{"c", "d"} {
		s = apply(s, core.ToolCalled{At: t0, CallID: id, Name: "Bash", Label: "go test ./... " + id},
			core.ToolStarted{At: t0, CallID: id})
	}
	wide := draw(100)
	assert.Contains(t, wide, "▸ 1 command · 1 MCP call 1 · ")
	assert.Contains(t, wide, "go test ./... c +1")
	narrow := draw(38)
	assert.Contains(t, narrow, "2 calls 1 · ")
	assert.Contains(t, narrow, "go test")
	assert.Contains(t, narrow, "+1")
	s = apply(s, state.ToggleToolGroup{Key: "call:a"})
	open := draw(100)
	assert.Contains(t, open, "▾ 1 command · 1 MCP call 1 · 2 running")
	assert.Contains(t, open, "path unavailable")
	assert.Equal(t, 2, strings.Count(open, "go test"))
}

func TestGroupShowsApprovalsWhenOpen(t *testing.T) {
	s := base()
	for _, c := range []call{
		bash("a", "git status", true, "exit 0", 0, ""),
		bash("b", "curl -s example.test", true, "exit 0", 0, ""),
		bash("c", "git diff", true, "exit 0", 0, ""),
	} {
		s = apply(s, c.events()...)
	}
	s = apply(s, engine.AutoReviewed{At: t0, Command: "curl -s example.test", Outcome: "allow", Risk: "low", Reason: "read-only fetch"})
	draw := func() string { return plainScreen(galleryScreen(s, render.Amber)) }
	closed := draw()
	assert.Contains(t, closed, "▸ Ran 3 commands")
	assert.NotContains(t, closed, "auto-approved")
	s = apply(s, state.ToggleToolGroup{Key: "call:a"})
	open := draw()
	require.Contains(t, open, "auto-approved · low risk · read-only fetch")
	assert.Less(t, strings.Index(open, "curl"), strings.Index(open, "auto-approved"))
	assert.Less(t, strings.Index(open, "auto-approved"), strings.Index(open, "git diff"))
}

// A decision shows on the header while every call of the group still runs.
func TestGroupShowsDecisionsWhileEveryCallRuns(t *testing.T) {
	s := base()
	for _, id := range []string{"a", "b"} {
		s = apply(s, core.ToolCalled{At: t0, CallID: id, Name: "Bash", Label: "go test ./... " + id},
			core.ToolStarted{At: t0, CallID: id})
	}
	s = apply(s, engine.AutoReviewed{At: t0, Command: "go test ./... b", Outcome: "deny", Risk: "high", Reason: "no"})
	cache := render.NewCache(render.Amber)
	out, _ := render.Screen(s, cache, render.Frame{Width: 100, Height: 25, Composer: "λ ", ComposerHeight: 1})
	closed := plainScreen(out)
	assert.Contains(t, closed, "▸ 1 · ")
	assert.Contains(t, closed, "go test ./... a +1")
	s = apply(s, state.ToggleToolGroup{Key: "call:a"})
	out, _ = render.Screen(s, cache, render.Frame{Width: 100, Height: 25, Composer: "λ ", ComposerHeight: 1})
	assert.Contains(t, plainScreen(out), "▾ Running 2 commands 1")
}

// A lone edit's header shows the decision its row holds, and a narrow open
// header drops the approvals before the running count.
func TestGroupDecisionsOnEditsAndNarrowHeaders(t *testing.T) {
	s := apply(base(), core.ToolCalled{At: t0, CallID: "p", Name: "apply_patch", Label: "apply_patch"},
		session.ApprovalRequested{At: t0, ID: "a", Command: "apply_patch /work/b/a.txt"},
		session.ApprovalResolved{At: t0, ID: "a", Decision: approval.ApproveGrant},
		engine.PatchApplied{CallID: "p", Files: []patch.FileDiff{{Op: "add", Path: "a.txt", Added: 1}}},
		core.ToolFinished{At: t0, CallID: "p", Name: "apply_patch", OK: true, Detail: "completed"})
	cache := render.NewCache(render.Amber)
	out, _ := render.Screen(s, cache, render.Frame{Width: 100, Height: 25, Composer: "λ ", ComposerHeight: 1})
	assert.Contains(t, plainScreen(out), "· 1 approved")

	s = apply(base(), bash("a", "git status", true, "exit 0", 0, "").events()...)
	s = apply(s, call{id: "b", name: "mcp__ctx__grep", args: "{}", ok: true}.events()...)
	s = apply(s, engine.AutoReviewed{At: t0, Command: "git status", Outcome: "allow", Risk: "low", Reason: "read-only"})
	for _, id := range []string{"c", "d"} {
		s = apply(s, core.ToolCalled{At: t0, CallID: id, Name: "Bash", Label: "go test ./... " + id},
			core.ToolStarted{At: t0, CallID: id})
	}
	s = apply(s, state.ToggleToolGroup{Key: "call:a"})
	out, _ = render.Screen(s, cache, render.Frame{Width: 42, Height: 25, Composer: "λ ", ComposerHeight: 1})
	narrow := plainScreen(out)
	assert.Contains(t, narrow, "▾ 1 command · 1 MCP call · 2 running")
	assert.NotContains(t, narrow, "1 approved")
}
