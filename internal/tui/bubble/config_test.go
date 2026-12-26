package bubble_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/app"
	"github.com/viktordanov/uah/internal/tui/bubble"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// configDeps back /config with a real user file, as `uah` does.
func configDeps(t *testing.T, d *withUserFile) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("UAH_HOME", dir)
	in := app.Inputs{
		ConfigPath: filepath.Join(dir, "config.toml"), StateDir: t.TempDir(), Workspace: t.TempDir(),
		MaxDisk: "5G",
	}
	d.path = in.ConfigPath
	d.Config = func(ctx context.Context, _ string) state.ConfigLoaded {
		rep, err := app.Inspect(ctx, in)
		if err != nil {
			return state.ConfigLoaded{Err: err}
		}
		values := map[string]state.ConfigValue{}
		for _, s := range rep.Settings {
			values[s.Key] = state.ConfigValue{Value: s.Text(), Source: s.SourceText()}
		}

		return state.ConfigLoaded{Path: rep.UserFile.Path, Values: values}
	}
	d.SaveConfig = func(key string, value any) error { return app.SaveSetting(context.Background(), in, key, value) }
}

func TestTUI_ConfigSavesToTheUserFile(t *testing.T) {
	d := &withUserFile{Deps: deps(t, "simple.jsonl")}
	configDeps(t, d)
	require.NoError(t, os.MkdirAll(filepath.Dir(d.path), 0o700))
	require.NoError(t, os.WriteFile(d.path, []byte("# my settings\neffort = \"high\" # keep\n"), 0o600))
	d.Mouse = true
	dr := start(t, d.Deps)
	dr.send(term.WindowSizeMsg{Width: 100, Height: 40}) // the panel and the save's line above it
	dr.typeText("hi")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("• hello")
	dr.waitIdle() // the run's end would come between the two changes

	dr.typeText("/config")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("saved to") // the rows show while their values load
	assert.Regexp(t, `› Auto-compact +on at 90% +default`, dr.view())
	assert.Regexp(t, `Effort +high +user file`, dr.view())

	dr.key(term.KeyUp, 0) // wraps to File links
	dr.key(term.KeyUp, 0) // Mouse
	dr.key(term.KeySpace, 0)
	dr.waitFor("saved tui.mouse = false") // on by default
	assert.False(t, dr.m.View().Mouse, "the mouse is off at once")

	dr.key(term.KeyDown, 0)
	dr.key(term.KeyDown, 0)
	dr.key(term.KeyDown, 0) // the token limit
	dr.key(term.KeyEnter, 0)
	dr.typeText("50000")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("▸ 2 config changes · Mouse, Auto-compact token limit")
	dr.waitFor("50000")

	data, err := os.ReadFile(d.path)
	require.NoError(t, err)
	assert.Equal(t, "# my settings\neffort = \"high\" # keep\nmodel_auto_compact_token_limit = 50000\n\n[tui]\nmouse = false\n", string(data))

	dr.key(term.KeyEscape, 0)
	assert.NotContains(t, dr.view(), "enter or space change", "esc closes the panel")
}

// Change each preference through /config with the real config reader
// and writer. Rows from an already-finished turn must update immediately.
func TestTUI_ConfigTranscript(t *testing.T) {
	d := &withUserFile{Deps: deps(t, "simple.jsonl")}
	configDeps(t, d)
	require.NoError(t, os.MkdirAll(filepath.Dir(d.path), 0o700))
	require.NoError(t, os.WriteFile(d.path, []byte("[transcript]\nfold_runs = true # off by default\n"), 0o600))
	dr := start(t, d.Deps)
	dr.send(term.WindowSizeMsg{Width: 100, Height: 40}) // the panel and the save's line above it
	dr.typeText("hi")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("• hello")
	dr.waitIdle()
	dr.waitFor("▸ Worked for 0s · 2 commands")
	dr.typeText("/config")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("saved to")
	for range 8 {
		dr.key(term.KeyUp, 0)
	}
	dr.waitFor("› Group tool calls")
	dr.key(term.KeySpace, 0)
	dr.waitFor("saved transcript.group_tool_calls = false")
	for _, row := range []string{"Group file edits", "Group advisor calls", "Group agent actions", "Fold finished runs"} {
		dr.key(term.KeyDown, 0)
		dr.waitFor("› " + row)
	}
	dr.key(term.KeySpace, 0)
	dr.waitFor("▸ 2 config changes · Group tool calls, Fold finished runs")
	dr.key(term.KeyDown, 0)
	dr.waitFor("› Pin prompt")
	dr.key(term.KeySpace, 0)
	dr.waitFor("▸ 3 config changes · Group tool calls, Fold finished runs, Pin prompt")
	dr.key(term.KeyEscape, 0)
	dr.waitFor("READ           a.txt")
	assert.NotContains(t, dr.view(), "Ran 2 commands")
	assert.NotContains(t, dr.view(), "Worked for")
	data, err := os.ReadFile(d.path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "[transcript]")
	assert.Contains(t, string(data), "group_tool_calls = false")
	assert.Contains(t, string(data), "fold_runs = false")
	assert.Contains(t, string(data), "pin_prompt = false")
}

func TestTUI_ConfigUndoesAChangeThatBreaksTheStart(t *testing.T) {
	d := &withUserFile{Deps: deps(t, "simple.jsonl")}
	configDeps(t, d)
	require.NoError(t, os.MkdirAll(filepath.Dir(d.path), 0o700))
	before := []byte("provider = \"ollama\"\n")
	require.NoError(t, os.WriteFile(d.path, before, 0o600))

	err := d.SaveConfig("fast", true)
	require.ErrorContains(t, err, "not saved: --fast needs the openai or openai-codex provider")
	data, rerr := os.ReadFile(d.path)
	require.NoError(t, rerr)
	assert.Equal(t, before, data)
}

// withUserFile is the TUI's deps and the user file /config saves to.
type withUserFile struct {
	bubble.Deps

	path string
}
