package render_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
)

// TestNewSettingNotice: a setting new since the last run stands apart from
// the gray notices: a blank line on each side, its name after a ✦ in the
// accent, then what it does indented under the name.
func TestNewSettingNotice(t *testing.T) {
	s := apply(base(),
		session.Notice{At: t0, Level: session.LevelInfo, Message: "an info"},
		session.Notice{At: t0, Level: session.LevelNewSetting, Message: "New setting [transcript]: group_edits\n" +
			"The compact view groups edits.\nChange it in /config, where it is marked new.\nOr ask the agent: \"How?\""},
		session.Notice{At: t0, Level: session.LevelInfo, Message: "another info"},
	)
	out := galleryScreen(s, render.Amber)
	lines := strings.Split(plainScreen(out), "\n")
	head := index(t, lines, 0, "✦ New setting [transcript]: group_edits")
	assert.Equal(t, "  ✦ New setting [transcript]: group_edits", lines[head])
	assert.Equal(t, "    The compact view groups edits.", lines[head+1])
	assert.Equal(t, "    Change it in /config, where it is marked new.", lines[head+2])
	assert.Equal(t, "    Or ask the agent: \"How?\"", lines[head+3])
	assert.Empty(t, lines[head-1], "a blank line above")
	assert.Empty(t, lines[head+4], "and below")
	for l := range strings.SplitSeq(out, "\n") {
		if strings.Contains(l, "New setting [transcript]") {
			assert.Contains(t, l, fg(render.Amber.Accent), "the name is in the accent")
		}
		if strings.Contains(l, "The compact view groups edits.") {
			assert.Contains(t, l, fg(render.Amber.Notice), "what it does is gray")
		}
	}

	wide := apply(base(), session.Notice{At: t0, Level: session.LevelNewSetting, Message: "New setting [x]\n" + strings.Repeat("word ", 60)})
	for l := range strings.SplitSeq(plainScreen(galleryScreen(wide, render.Amber)), "\n") {
		if strings.HasPrefix(l, "    word") {
			assert.LessOrEqual(t, len(l), 96, "the note wraps narrower than the terminal")
		}
	}
}

// TestConfigPanelKeepsItsHeight: the panel is as tall while its values
// load as after, and on a row without help as on the one with the longest,
// and a new setting is marked.
func TestConfigPanelKeepsItsHeight(t *testing.T) {
	s := apply(base(), state.Submit{Text: "/config"})
	require.NotNil(t, s.Config)
	panel := func() []string {
		lines := strings.Split(plainScreen(galleryScreen(s, render.Amber)), "\n")
		top := index(t, lines, 0, " Settings")
		end := index(t, lines, top, "↑↓ choose")

		return lines[top : end+1]
	}
	loading := panel()
	assert.Contains(t, loading[0], "loading…")
	assert.Contains(t, strings.Join(loading, "\n"), "Group file edits", "the rows show while they load")

	s = apply(s, state.ConfigLoaded{Path: "/home/me/.uah/config.toml", Values: map[string]state.ConfigValue{
		"transcript.group_edits": {Value: "true", Source: "default"},
	}, New: []string{"transcript.group_edits"}})
	loaded := panel()
	assert.Len(t, loaded, len(loading), "loading moves nothing")
	text := strings.Join(loaded, "\n")
	assert.Regexp(t, `✦ Group file edits +on +default new`, text)
	raw := galleryScreen(s, render.Amber)
	for l := range strings.SplitSeq(raw, "\n") {
		if strings.Contains(l, "Group file edits") {
			assert.Contains(t, l, fg(render.Amber.Accent)+"mGroup file edits", "a new setting's name is in the accent")
		}
		if strings.Contains(l, "Group advisor calls") {
			assert.NotContains(t, l, fg(render.Amber.Accent)+"mGroup advisor calls", "a seen setting's name is not")
		}
	}
	assert.NotContains(t, text, "✦ Group tool calls", "only new settings are marked")
	for range len(s.ConfigRows()) {
		s = apply(s, state.ConfigMove{Delta: 1})
		assert.Len(t, panel(), len(loading), "row %d", s.Config.Index)
	}
}
