package contextusage_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextusage"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/models"
)

func msg(role llm.Role, text string) llm.Item {
	return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
}

func TestAnalyze(t *testing.T) {
	system := "You work in turns.\n\nThe following skills provide specialized instructions for specific tasks.\n" +
		"<available_skills><skill><name>release</name><description>Cut a release</description><location>/s/release/SKILL.md</location></skill></available_skills>\n\n" +
		instructions.HostPrompt("You are an AI agent.\n# Project instructions\nA base prompt's own heading.",
			"## /repo/AGENTS.md\n\nUse tabs.\n## A heading inside the file\nMore.\n\n## /repo/svc/AGENTS.md\n\nService rules.\n",
			instructions.Environment{Cwd: "/repo", Shell: "zsh", CurrentDate: "2026-09-29", Timezone: "Europe/Berlin"}.String())
	req := llm.Request{
		Model: llm.Model{ID: "gpt-test"},
		Input: []llm.Item{
			msg(llm.RoleSystem, system),
			msg(llm.RoleUser, "fix the parser please"),
			{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "c1", Name: "Bash", Arguments: `{"command":"go test ./..."}`}},
			{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "c1", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "ok  pkg 0.1s"}}}},
			msg(llm.RoleAssistant, "Done."),
		},
		Tools: []llm.Tool{{Name: "Bash", Description: "Run a command"}, {Name: "mcp__docs__search", Description: "Search the docs"}},
	}

	u := contextusage.Measure(req).Analyze(0, 272000, compaction.Settings{Percent: 90}, []string{"/repo/AGENTS.md", "/repo/svc/AGENTS.md"})

	assert.True(t, u.Estimated)
	assert.Equal(t, int64(27200), u.Buffer, "90% leaves a tenth of the window for compaction")
	names := map[string]contextusage.Category{}
	for _, c := range u.Categories {
		names[c.Name] = c
	}
	require.Contains(t, names, contextusage.Instructions)
	files := names[contextusage.Instructions].Items
	require.Len(t, files, 2, "a heading inside a file does not split it, nor one in the base prompt start the files")
	assert.ElementsMatch(t, []string{"/repo/AGENTS.md", "/repo/svc/AGENTS.md"}, []string{files[0].Name, files[1].Name})
	for _, f := range files {
		assert.Less(t, f.Tokens, int64(20), "%s: the environment block after the last file is not part of it", f.Name)
	}
	assert.Equal(t, "release", names[contextusage.Skills].Items[0].Name)
	assert.Equal(t, "mcp__docs__search", names[contextusage.MCPTools].Items[0].Name)
	assert.Equal(t, "Bash", names[contextusage.Tools].Items[0].Name)
	for _, c := range []string{contextusage.SystemPrompt, contextusage.UserMessages, contextusage.Assistant, contextusage.ToolResults} {
		assert.Positive(t, names[c].Tokens, c)
	}

	scaled := contextusage.Measure(req).Analyze(10000, 272000, compaction.Settings{}, nil)
	assert.False(t, scaled.Estimated)
	var sum int64
	for _, c := range scaled.Categories {
		sum += c.Tokens
	}
	assert.InDelta(t, 10000, sum, 10, "categories add up to the reported tokens")
	assert.Equal(t, int64(272000-10000), scaled.Free())
}

// TestAnalyze_Developer counts a developer message, uah's prepared
// context, as the system prompt, not as the user's.
func TestAnalyze_Developer(t *testing.T) {
	req := llm.Request{Model: llm.Model{ID: "gpt-test"}, Input: []llm.Item{
		msg(llm.RoleSystem, "Base."),
		msg(llm.RoleDeveloper, "<context_preparation>\n"+strings.Repeat("x", 400)+"\n</context_preparation>"),
		msg(llm.RoleUser, "hi"),
	}}
	with := contextusage.Measure(req).Analyze(0, 272000, compaction.Settings{}, nil)
	req.Input = append(req.Input[:1], req.Input[2:]...)
	without := contextusage.Measure(req).Analyze(0, 272000, compaction.Settings{}, nil)

	tokens := func(u contextusage.Usage, name string) int64 {
		for _, c := range u.Categories {
			if c.Name == name {
				return c.Tokens
			}
		}

		return 0
	}
	assert.Greater(t, tokens(with, contextusage.SystemPrompt), tokens(without, contextusage.SystemPrompt)+90)
	assert.Equal(t, tokens(without, contextusage.UserMessages), tokens(with, contextusage.UserMessages))
}

func TestSnapshot_PricesItemsIndividually(t *testing.T) {
	req := llm.Request{
		Model: llm.Model{ID: "gpt-test"},
		Input: []llm.Item{
			msg(llm.RoleUser, "a"), msg(llm.RoleUser, "b"),
			{Type: llm.ItemToolCall, Data: llm.ToolCall{Name: "cat", Arguments: "🥝"}},
			{Type: llm.ItemToolResult, Data: llm.ToolResult{Output: []llm.ToolResultOutput{
				{Kind: llm.ToolResultText, Value: "1"}, {Kind: llm.ToolResultImage, Value: "23456789"},
			}}},
			{Type: llm.ItemReasoning, Data: llm.Reasoning{Summary: []string{"123", "45"}, Raw: []byte("{}")}},
		},
		Tools: []llm.Tool{{Name: "call", Description: "run", Parameters: map[string]any{},
			Grammar: &llm.ToolGrammar{Definition: "abc"}}},
	}
	meter := contextusage.Measure(req)
	clear(req.Input) // no retained item slice
	got := meter.Analyze(0, 1000, compaction.Settings{}, nil)
	tokens := models.ProfileFor(req.Model.ID).TokensForBytes
	assert.Equal(t, []contextusage.Category{
		{Name: contextusage.Tools, Tokens: tokens(12), Items: []contextusage.Item{{Name: "call", Tokens: tokens(12)}}},
		{Name: contextusage.UserMessages, Tokens: 2 * tokens(1)},
		{Name: contextusage.Assistant, Tokens: tokens(7)},
		{Name: contextusage.ToolResults, Tokens: tokens(7) + tokens(9)},
	}, got.Categories)
}

func TestSnapshot_RewindChecksBoundaries(t *testing.T) {
	req := llm.Request{Input: []llm.Item{
		msg(llm.RoleUser, "repeat"), msg(llm.RoleDeveloper, "rule"), {},
		msg(llm.RoleDeveloper, "one"), msg(llm.RoleDeveloper, "two"),
		msg(llm.RoleUser, "repeat"), msg(llm.RoleAssistant, "done"), msg(llm.RoleUser, ""),
	}}
	meter := contextusage.Measure(req)
	for _, bad := range []struct {
		n     int
		first string
		rules []string
	}{
		{0, "", nil},
		{4, "repeat", nil},
		{2, "edited", nil},
		{2, "repeat", []string{"two", "one"}},
		{2, "repeat", []string{"rule", "one", "two"}},
		{1, "", []string{"done"}},
	} {
		_, ok := meter.Before(bad.n, bad.first, bad.rules)
		assert.False(t, ok, "%+v", bad)
	}
	prefix, ok := meter.Before(2, "repeat", []string{"one", "two"})
	require.True(t, ok)
	assert.Equal(t, contextusage.Measure(llm.Request{Input: req.Input[:3]}), prefix)
	again, ok := prefix.Before(1, "repeat", nil)
	require.True(t, ok)
	assert.Equal(t, contextusage.Measure(llm.Request{}), again)
	_, ok = meter.Before(1, "", nil)
	assert.True(t, ok, "the original meter is unchanged")
}
