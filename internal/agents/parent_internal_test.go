package agents

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
)

func TestAttachKeepsParentSettingsWithoutHoldingTurnInput(t *testing.T) {
	t.Parallel()
	m := New(Config{MaxDepth: 1})
	m.tmpl.SessionsDir = t.TempDir()
	req := core.Request{
		Provider: "openai", BaseURL: "http://example.invalid", Model: "first", Effort: "high",
		SystemPrompt: "instructions", Workspace: "../workspace", AllowDotenv: true, AllowStateInWorkspace: true, MaxAttempts: 3,
		Prompt: "prompt", Messages: []core.UserInput{{Text: "first turn"}},
	}
	p := engine.AgentParent{SessionID: "root", Request: req, Grants: sandbox.NewGrants(t.TempDir(), nil)}
	require.NotEmpty(t, m.Attach(p))
	assert.Empty(t, m.parents["root"].Request.Prompt)
	assert.Nil(t, m.parents["root"].Request.Messages)
	assert.Equal(t, "prompt", p.Request.Prompt)
	assert.Equal(t, "first turn", p.Request.Messages[0].Text)
	opts := m.ChildOptions("root")
	assert.Equal(t, (session.Settings{}).WithRequest(req), opts.Settings)
	assert.Same(t, p.Grants, opts.Grants)

	// A later turn replaces the parent's live settings, even at the depth limit.
	m.parentIDs["child"] = "root"
	p.SessionID = "child"
	require.NotEmpty(t, m.Attach(p))
	live := engine.LiveSettings{Model: "next", Effort: "low"}
	p.Settings = func() engine.LiveSettings { return live }
	p.Request.Messages = []core.UserInput{{Text: "follow-up"}}
	require.NotEmpty(t, m.Attach(p))
	assert.Nil(t, m.parents["child"].Request.Messages)
	live.Model = "updated"
	c := newChild("nested", "child", "", "Ada")
	defer c.cancel()
	opts = m.childOptions(m.parents["child"], c, Role{}, record{}, &session.Saved{Provider: "other", Model: "unsupported"})
	assert.True(t, opts.Resumed)
	assert.Equal(t, "updated", opts.Settings.Model)
	assert.Equal(t, "low", opts.Settings.Effort)
	assert.Equal(t, req.Provider, opts.Settings.Provider)
	assert.Equal(t, req.SystemPrompt, opts.Settings.SystemPrompt)
	assert.Equal(t, req.Workspace, m.agentInput(hooks.SubagentStart, c).Cwd)
}
