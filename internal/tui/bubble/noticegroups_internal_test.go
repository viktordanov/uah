package bubble

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

func TestClickContextUpdates(t *testing.T) {
	m := New(t.Context(), Deps{Mouse: true})
	pageUpdate(&m, term.WindowSizeMsg{Width: 80, Height: 20})
	for i, topic := range []string{contextprep.WorkspaceTopic, contextprep.SandboxTopic, contextprep.DirectoryPrefix + "/api", contextprep.DirectoryPrefix + "/web"} {
		m.st, _ = state.Reduce(m.st, core.DeveloperMessage{ID: fmt.Sprintf("%s%d", contextprep.MessageIDPrefix, i), Text: contextprep.Update(topic, "hidden rules")})
		_ = m.View() // separate frames must not end the batch
	}
	screen := func() string { return ansi.Strip(m.View().Content) }
	require.Contains(t, screen(), "4 context updates · workspace, permissions, instructions ×2")
	assert.NotContains(t, screen(), "/api")
	x, y := groupCell(t, &m, "▸ 4 context updates")
	g, ok := m.cache.ToolGroupAt(&m.st, x, y)
	require.True(t, ok)
	groupClickAt(&m, x, y)
	_, open := groupCell(t, &m, "▾ 4 context updates")
	_, last := groupCell(t, &m, "instructions under /web")
	headerKeeps(t, y, g.Below, open, last)
	assert.Equal(t, 4, strings.Count(screen(), " KB"))
	assert.NotContains(t, screen(), "hidden rules")
	pageUpdate(&m, term.KeyPressMsg{Code: 't', Mod: term.ModCtrl})
	assert.NotContains(t, screen(), "4 context updates")
	assert.Contains(t, screen(), "instructions under /api")
	assert.NotContains(t, screen(), "hidden rules")
	pageUpdate(&m, term.KeyPressMsg{Code: 't', Mod: term.ModCtrl})
	x, y = groupCell(t, &m, "▾ 4 context updates")
	groupClickAt(&m, x, y)
	pageUpdate(&m, term.WindowSizeMsg{Width: 48, Height: 20})
	assert.Contains(t, screen(), "4 context updates · permissions included")
	assert.NotContains(t, screen(), "/api")
}

func TestResumeGrantSummary(t *testing.T) {
	for _, tc := range []struct {
		order, summary, preview, narrow string
	}{
		{"-------", "! ▸ Worktree write grants · 7 not restored", "ledger-204-branch-01, ledger-204-branch-02 +5", "! ▸ 7 grants not restored"},
		{"++++++++-+-", "! ▸ Worktree write grants · 2 not restored · 9 kept", "ledger-204-branch-09, ledger-204-branch-11", "! ▸ 2 grants not restored · 9 kept"},
		{"++", "▸ 2 worktree write grants kept", "", "▸ 2 worktree write grants kept"},
	} {
		t.Run(tc.order, func(t *testing.T) {
			m := New(t.Context(), Deps{Mouse: true})
			pageUpdate(&m, term.WindowSizeMsg{Width: 80, Height: 30})
			screen := func() string { return ansi.Strip(m.View().Content) }
			path := func(i int) string { return fmt.Sprintf("/demo/worktrees/ledger-204-branch-%02d", i+1) }
			for i, ch := range tc.order {
				level := session.LevelInfo
				if ch == '-' {
					level = session.LevelWarning
				}
				m.st, _ = state.Reduce(m.st, session.Notice{Level: level, Restore: &session.GrantRestore{Index: i, Path: path(i)}})
				_ = m.View()
			}
			require.Contains(t, screen(), tc.summary)
			if tc.preview != "" {
				assert.Contains(t, screen(), tc.preview)
			}
			assert.NotContains(t, screen(), "/demo/")
			pageUpdate(&m, term.WindowSizeMsg{Width: 48, Height: 30})
			assert.Contains(t, screen(), tc.narrow)
			for _, name := range strings.Split(tc.preview, ", ") {
				if name != "" {
					assert.Contains(t, screen(), strings.TrimPrefix(name, "ledger-204-"))
				}
			}
			pageUpdate(&m, term.WindowSizeMsg{Width: 80, Height: 30})
			x, y := groupCell(t, &m, "▸ ")
			pageUpdate(&m, term.MouseClickMsg{X: x, Y: y, Button: term.MouseLeft})
			pageUpdate(&m, term.MouseMotionMsg{X: x + 5, Y: y, Button: term.MouseLeft})
			pageUpdate(&m, term.MouseReleaseMsg{X: x + 5, Y: y, Button: term.MouseLeft})
			require.NotNil(t, m.st.Selection)
			assert.Contains(t, screen(), tc.summary)
			g, ok := m.cache.ToolGroupAt(&m.st, x, y)
			require.True(t, ok)
			groupClickAt(&m, x, y)
			_, open := groupCell(t, &m, "▾ ")
			_, last := groupCell(t, &m, path(len(tc.order)-1))
			headerKeeps(t, y, g.Below, open, last)
			checkPaths := func() {
				t.Helper()
				rest := screen()
				for i, ch := range tc.order {
					before, after, ok := strings.Cut(rest, path(i))
					require.True(t, ok, rest)
					if ch == '-' {
						assert.Contains(t, before, "! worktree write grant not restored")
					} else {
						assert.Contains(t, before, "worktree write grant kept")
					}
					rest = after
				}
				assert.Equal(t, len(tc.order), strings.Count(screen(), "/demo/"))
			}
			checkPaths()
			pageUpdate(&m, term.KeyPressMsg{Code: 't', Mod: term.ModCtrl})
			assert.NotContains(t, screen(), "▾ ")
			checkPaths()
		})
	}
}

func TestContextUpdatesInsideRunFold(t *testing.T) {
	m := New(t.Context(), Deps{Mouse: true})
	r := pagedRun("context", 1)
	for i, topic := range []string{contextprep.InstructionsTopic, contextprep.WorkspaceTopic, contextprep.InstructionsTopic} {
		r.Events = append(r.Events, core.DeveloperMessage{
			ID: fmt.Sprintf("%s%d", contextprep.MessageIDPrefix, i), Text: contextprep.Update(topic, "hidden rules"),
		})
	}
	r.Events = append(r.Events, core.ToolCalled{CallID: "c", Name: "Bash", Label: "pwd"},
		core.ToolFinished{CallID: "c", OK: true}, core.AssistantMessage{Text: "done", Final: true})
	m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: "page", Runs: []session.LoadedRun{r}})
	pageUpdate(&m, term.WindowSizeMsg{Width: 80, Height: 23})
	x, y := groupCell(t, &m, "▸ Worked for")
	assert.NotContains(t, m.View().Content, "context updates")
	groupClickAt(&m, x, y)
	x, y = groupCell(t, &m, "▸ 3 context updates · instructions ×2, workspace")
	groupClickAt(&m, x, y)
	groupCell(t, &m, "▾ 3 context updates")
	assert.Equal(t, 2, strings.Count(ansi.Strip(m.View().Content), "workspace instructions"))
	assert.NotContains(t, m.View().Content, "hidden rules")
}

func TestConfigNoticeSummary(t *testing.T) {
	m := New(t.Context(), Deps{Mouse: true})
	pageUpdate(&m, term.WindowSizeMsg{Width: 96, Height: 25})
	screen := func() string { return ansi.Strip(m.View().Content) }
	send := func(e any) { m.st, _ = state.Reduce(m.st, e) }
	send(state.Submit{Text: "/config"})
	send(state.ConfigLoaded{Path: "/demo/config.toml", Values: map[string]state.ConfigValue{}})
	send(state.ConfigSaved{Key: "tui.mouse", Value: false})
	send(state.ConfigSaved{Key: "web_search", Value: "disabled"})
	send(state.ConfigSaved{Key: "tui.mouse", Value: true})
	send(state.ConfigEsc{})
	const summary = "3 config changes · Mouse ×2, Web search"
	require.Contains(t, screen(), "▸ "+summary)
	assert.NotContains(t, screen(), "/demo/config.toml")
	x, y := groupCell(t, &m, "▸ "+summary)
	groupClickAt(&m, x, y)
	open := screen()
	assert.Contains(t, open, "▾ "+summary)
	assert.Contains(t, open, "to /demo/config.toml")
	assert.Regexp(t, "(?s)saved tui.mouse = false.*saved web_search = disabled.*saved tui.mouse = true", open)
	pageUpdate(&m, term.KeyPressMsg{Code: 't', Mod: term.ModCtrl})
	assert.NotContains(t, screen(), summary)
	assert.Equal(t, 3, strings.Count(screen(), "to /demo/config.toml"))
	pageUpdate(&m, term.KeyPressMsg{Code: 't', Mod: term.ModCtrl})
	x, y = groupCell(t, &m, "▾ "+summary)
	groupClickAt(&m, x, y)
	pageUpdate(&m, term.WindowSizeMsg{Width: 27, Height: 20})
	assert.Contains(t, screen(), "▸ 3 config changes")
	assert.NotContains(t, screen(), "saved tui.mouse")
}

func TestConfigOverlapChecksEachSource(t *testing.T) {
	m := New(t.Context(), Deps{Config: func(context.Context, string) state.ConfigLoaded {
		return state.ConfigLoaded{Values: map[string]state.ConfigValue{
			"web_search": {Source: "project file"}, "tui.mouse": {Source: "config.d/host.toml"},
		}}
	}})
	send := func(e any) []state.Effect {
		var effects []state.Effect
		m.st, effects = state.Reduce(m.st, e)
		return effects
	}
	send(state.Submit{Text: "/config"})
	first := m.st.Config
	send(state.ConfigEsc{})
	send(state.Submit{Text: "/config"})
	// Two receipts are pending when the reloads arrive in reverse order.
	current := send(state.ConfigSaved{Panel: m.st.Config, Key: "web_search", Value: "disabled"})
	late := send(state.ConfigSaved{Panel: first, Key: "tui.mouse", Value: true})
	require.Len(t, current, 1)
	require.Len(t, late, 1)
	send(m.run(late[0])())
	send(m.run(current[0])())
	require.Len(t, m.st.Items, 4)
	assert.Contains(t, m.st.Items[2].Text, "tui.mouse still comes from config.d/host.toml")
	assert.Contains(t, m.st.Items[3].Text, "web_search still comes from project file")
}
