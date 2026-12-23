package state_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

func correction(id, topic string) core.DeveloperMessage {
	return core.DeveloperMessage{ID: contextprep.MessageIDPrefix + id, Text: contextprep.Update(topic, "private instructions")}
}

func TestCorrectionBoundaries(t *testing.T) {
	a, b := correction("a", contextprep.SandboxTopic), correction("b", contextprep.SandboxTopic)
	echo := core.UserMessage{ID: "first", Text: "hello"}
	for name, boundary := range map[string]any{
		"echo":          echo,
		"unseen":        core.DeveloperMessage{ID: "quiet", Text: contextprep.Empty},
		"other input":   core.DeveloperMessage{ID: "foreign", Text: a.Text},
		"check":         correction("check", contextprep.InstructionCheckTopic),
		"project check": correction("project", contextprep.ProjectCheckTopic),
		"withdrawal":    core.DeveloperMessage{ID: contextprep.MessageIDPrefix + "withdraw", Text: contextprep.WithdrawRules()},
		"other text":    core.DeveloperMessage{ID: contextprep.MessageIDPrefix + "plain", Text: "private instructions"},
		"skill":         core.DeveloperMessage{ID: "skill", Text: "<skill>private instructions</skill>"},
		"warning":       session.Notice{Level: session.LevelWarning, Message: "failed to save"},
		"agent":         state.AgentEvents{ID: "other"},
		"turn":          core.TurnStarted{Turn: 1},
	} {
		t.Run(name, func(t *testing.T) {
			s := fold(opened(), core.RunStarted{RunID: "run"}, echo, a, boundary, b)
			for _, it := range s.Items {
				if it.Kind == state.KindNotice {
					assert.Nil(t, s.ToolGroup(&it))
					assert.NotContains(t, it.Text, "private instructions")
					assert.Empty(t, it.Raw)
				}
			}
			assert.Contains(t, item(t, s, "msg:"+a.ID).Text, "permissions")
			assert.Contains(t, item(t, s, "msg:"+b.ID).Text, "permissions")
		})
	}
}

func TestCorrectionReplayAndCut(t *testing.T) {
	a, b := correction("a", contextprep.SandboxTopic), correction("b", contextprep.SandboxTopic)
	c := correction("c", contextprep.DirectoryPrefix+"/api\n\x1b\u202efile")
	d := correction("d", contextprep.WorkspaceTopic)
	all := savedRuns(2)
	check := correction("check", contextprep.InstructionCheckTopic)
	prompt := core.UserMessage{ID: "prompt", Text: "inspect api/main.go"}
	earlier := core.UserMessage{ID: "first", Text: "keep me"}
	all.Runs[0].Events = []core.Event{a, b, c, check, earlier, prompt, d}
	tail := state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[1:], OlderRuns: 1}
	s := fold(opened(), tail)
	s.NoToolGroups, s.NoEditGroups = true, true // force a rebuild on prepend
	s = fold(s, state.HistoryPrepended{Runs: all.Runs[:1]})
	head := item(t, s, "msg:"+a.ID)
	group := s.ToolGroup(&head)
	require.NotNil(t, group)
	assert.Equal(t, 3, group.Count)
	assert.Equal(t, []state.ToolCount{{Label: "permissions", Done: 2}, {Label: "instructions", Done: 1}}, group.Counts)
	last := item(t, s, "msg:"+c.ID)
	assert.Contains(t, last.Text, "/api␊␛⟨U+202E⟩file")
	assert.False(t, s.TranscriptVisible(&last))
	after := item(t, s, "msg:"+d.ID)
	assert.Nil(t, s.ToolGroup(&after))
	s = fold(s, engine.Rewound{MessageID: prompt.ID})
	for _, id := range []string{c.ID, check.ID, prompt.ID, d.ID} {
		assert.Negative(t, s.Order("msg:"+id))
	}
	head = item(t, s, head.Key)
	group = s.ToolGroup(&head)
	require.NotNil(t, group)
	assert.Equal(t, 2, group.Count)
	assert.Equal(t, "msg:"+b.ID, group.Last)
	i := s.Order("msg:" + earlier.ID)
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, "keep me", s.Items[i].Text)
	assert.Equal(t, &s.Items[i], s.PromptAt(i))
	assert.Equal(t, []state.ToolCount{{Label: "permissions", Done: 2}}, group.Counts)
	assert.True(t, s.TranscriptVisible(&head))
}

func TestGrantRestoreBoundaries(t *testing.T) {
	check := func(i int) session.Notice {
		return session.Notice{Level: session.LevelWarning, Restore: &session.GrantRestore{Path: "/demo/branch\n\t\x1b\u202e", Index: i}}
	}
	s := fold(opened(), check(0), state.Tick{Now: t0}, check(1), check(0), check(2),
		session.Notice{Level: session.LevelWarning, Message: "sidecar error"},
		check(3), session.Notice{Level: session.LevelInfo, Message: "new grant"}, check(4))
	require.Len(t, s.Items, 8)
	g := s.ToolGroup(&s.Items[0])
	require.NotNil(t, g)
	assert.Equal(t, 2, g.Notices.NotRestored)
	assert.Equal(t, []string{"branch␊␉␛⟨U+202E⟩", "branch␊␉␛⟨U+202E⟩"}, g.Notices.Names)
	for i := 2; i < len(s.Items); i++ {
		assert.Nil(t, s.ToolGroup(&s.Items[i]))
		assert.True(t, s.TranscriptVisible(&s.Items[i]))
	}
	assert.Contains(t, s.Items[2].Text, "/demo/branch␊␉␛⟨U+202E⟩")
	assert.Equal(t, "sidecar error", s.Items[4].Text)
	assert.Equal(t, "new grant", s.Items[6].Text)
}

func TestConfigNoticeBoundaries(t *testing.T) {
	first := state.ConfigSaved{Key: "tui.mouse", Value: true}
	second := state.ConfigSaved{Key: "web_search", Value: "disabled"}
	for name, boundary := range map[string][]any{
		"error":              {state.ConfigSaved{Key: "effort", Err: assert.AnError}},
		"override":           {state.ConfigLoaded{SavedKey: "tui.mouse", Values: map[string]state.ConfigValue{"tui.mouse": {Source: "project file"}}}},
		"separate panel":     {state.ConfigEsc{}, state.Submit{Text: "/config"}},
		"other notice":       {session.Notice{Level: session.LevelInfo, Message: "saved unrelated"}},
		"unrelated settings": {session.SettingsChanged{Settings: settings()}},
	} {
		t.Run(name, func(t *testing.T) {
			s := openConfig(t, opened(), "Mouse")
			s = fold(s, first)
			s = fold(s, boundary...)
			s = fold(s, second)
			for i := range s.Items {
				assert.Nil(t, s.ToolGroup(&s.Items[i]))
			}
		})
	}
}

func TestConfigLiveNoticeCountsOnce(t *testing.T) {
	s := openConfig(t, opened(), "Effort")
	s.NoToolGroups = true
	s, effects := apply(s, state.ConfigChange{Delta: 1})
	change := session.SettingsChanged{Settings: effects[0].(state.EffSetSettings).Settings}
	save := state.ConfigSaved{Key: "effort", Value: "xhigh"}
	s = fold(s, change, save)
	require.Len(t, s.Items, 2)
	assert.Nil(t, s.ToolGroup(&s.Items[0]))
	s = fold(s, state.ConfigSaved{Key: "web_search", Value: "disabled"}, state.ConfigEsc{})
	require.Len(t, s.Items, 3)
	g := s.ToolGroup(&s.Items[0])
	require.NotNil(t, g)
	assert.Equal(t, []state.ToolCount{{Label: "Effort", Done: 1}, {Label: "Web search", Done: 1}}, g.Counts)
	assert.Same(t, g, s.ToolGroup(&s.Items[2]))
	assert.Contains(t, s.Items[0].Text, "next run")
}

func TestConfigNoticeLateReceipt(t *testing.T) {
	s := openConfig(t, opened(), "Mouse")
	first := s.Config
	s = fold(s, state.ConfigSaved{Panel: first, Key: "tui.mouse", Value: true}, state.ConfigEsc{}, state.Submit{Text: "/config"})
	s = fold(s, state.ConfigSaved{Panel: first, Key: "web_search", Value: "disabled"}, state.ConfigSaved{Panel: s.Config, Key: "tui.mouse", Value: false})
	require.Len(t, s.Items, 3)
	g := s.ToolGroup(&s.Items[0])
	require.NotNil(t, g)
	assert.Same(t, g, s.ToolGroup(&s.Items[1]))
	assert.Nil(t, s.ToolGroup(&s.Items[2]))
}

func TestConfigWaitingNoticeStaysVisible(t *testing.T) {
	s := openConfig(t, opened(), "Effort")
	s = fold(s, state.ConfigSaved{Key: "tui.mouse", Value: true})
	s, effects := apply(s, state.ConfigChange{Delta: 1})
	change := session.SettingsChanged{Settings: effects[0].(state.EffSetSettings).Settings, Waiting: []string{"effort"}}
	s = fold(s, change, state.ConfigSaved{Key: "effort", Value: "xhigh"})
	require.Len(t, s.Items, 3)
	assert.Contains(t, s.Items[1].Text, "next run")
	for i := range s.Items {
		assert.Nil(t, s.ToolGroup(&s.Items[i]))
	}
}

func TestConfigNoticeLiveChangeNeedsSuccessfulSave(t *testing.T) {
	for _, tc := range []struct {
		name string
		busy bool
		err  error
	}{{"save failed", false, assert.AnError}, {"turn starting", true, nil}} {
		t.Run(tc.name, func(t *testing.T) {
			s := openConfig(t, opened(), "Effort")
			s = fold(s, state.ConfigSaved{Key: "tui.mouse", Value: true}, state.ConfigSaved{Key: "web_search", Value: "disabled"})
			s.Busy = tc.busy
			s, effects := apply(s, state.ConfigChange{Delta: 1})
			next := effects[0].(state.EffSetSettings).Settings
			change := session.SettingsChanged{Settings: next, Applied: session.AppliedNextRun}
			s = fold(s, change, state.ConfigSaved{Key: "effort", Value: next.Effort, Err: tc.err})
			require.Len(t, s.Items, 4)
			require.NotNil(t, s.ToolGroup(&s.Items[0]))
			assert.Contains(t, s.Items[2].Text, "next run")
			assert.Nil(t, s.ToolGroup(&s.Items[2]))
			assert.Nil(t, s.ToolGroup(&s.Items[3]))
		})
	}
}
