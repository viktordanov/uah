package bubble_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/testing/fixtures"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/store"
	"github.com/viktordanov/uah/internal/tui/bubble"
	"github.com/viktordanov/uah/internal/tui/term"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// Exercise the actual command, update, runner files, index and renderer.
// A single short recent run fits in the terminal without any scrolling.
func TestTUI_PagedResume(t *testing.T) {
	env := harnesstest.NewEnv(t)
	t.Setenv("FAKERUNNER_FIXTURE", fixtures.Path("simple.jsonl"))
	t.Setenv("FAKERUNNER_ECHO", "1")
	const id = "3f2a1b2c-0000-4000-8000-000000000178"
	cfg := harness.Config{RunnerPath: harnesstest.FakeRunner(t), StateDir: env.StateDir, Getenv: env.Getenv}
	settings := session.Settings{Provider: "openai-codex", Model: "gpt-6-sol", Effort: "high", Workspace: env.Workspace}
	runner := harness.New(cfg)
	for i, text := range []string{"oldest-needle", "middle-row", "recent-row"} {
		_, err := runner.Run(t.Context(), core.Request{SessionID: id, Provider: settings.Provider, Model: settings.Model, Effort: settings.Effort, Workspace: settings.Workspace, Messages: []core.UserInput{{ID: fmt.Sprintf("3f2a1b2c-0000-4000-8000-%012d", i+1), Text: text}}}, func(core.Event) {})
		require.NoError(t, err)
	}
	copies := make(chan string, 2)
	deps := bubble.Deps{
		SessionID: id,
		Mouse:     true,
		CopyText:  func(_ context.Context, text string) error { copies <- text; return nil },
		OpenPaged: func(ctx context.Context, id string) (*session.Session, session.HistoryPage, error) {
			s, err := session.Open(ctx, harnesstest.RunnerEngine(cfg), session.Options{ID: id, Resumed: id != "", Settings: settings})
			if err != nil {
				return nil, session.HistoryPage{}, err
			}
			if id == "" {
				return s, session.HistoryPage{}, nil
			}
			page, err := store.Recent(ctx, env.StateDir, id, 1)

			return s, page, err
		},
	}
	for _, action := range []string{"scroll", "drag", "search", "rewind", "clear", "switch", "cancel-search"} {
		t.Run(action, func(t *testing.T) {
			d := start(t, deps)
			d.waitFor("recent-row")
			assert.NotContains(t, d.view(), "middle-row")
			assert.NotContains(t, d.view(), "oldest-needle")
			switch action {
			case "scroll":
				d.key(term.KeyPgUp, 0)
				d.waitFor("oldest-needle")
			case "drag":
				d.send(term.WindowSizeMsg{Width: 100, Height: 25})
				x, y := d.at("recent-row")
				d.press(x+5, y)
				d.move(0, 0)
				d.waitFor("oldest-needle")
				d.until("drag reaches the beginning of the older page", func() bool { return !d.m.(bubble.Model).EdgeScrolling() })
				d.release(0, 0)
				text := d.copied(copies, "copied ")
				assert.Contains(t, text, "oldest-needle")
				assert.Contains(t, text, "middle-row")
				assert.Contains(t, text, "recent")
			case "search":
				d.typeText("/search oldest-needle")
				d.key(term.KeyEnter, 0)
				d.waitFor("1 of 1")
				d.waitFor("λ oldest-needle")
				d.key(term.KeyEscape, 0)
				d.key(term.KeyEscape, 0)
			case "rewind":
				d.typeText("/rewind")
				d.key(term.KeyEnter, 0)
				d.waitFor("▶ Run") // the fixture's own prompt follows the echoed input
				d.key(term.KeyUp, 0)
				d.waitFor("▶ recent-row")
				d.key(term.KeyUp, 0)
				d.waitFor("▶ middle-row")
				d.key(term.KeyEscape, 0)
			case "cancel-search":
				d.typeText("/search oldest-needle")
				read := d.update(term.KeyPressMsg{Code: term.KeyEnter})
				require.NotNil(t, read)
				d.key(term.KeyEscape, 0)
				d.key(term.KeyEscape, 0)
				d.send(read())
				assert.NotContains(t, d.view(), "oldest-needle")
				assert.NotContains(t, d.view(), "Older messages unavailable")
			case "clear", "switch":
				read := d.update(term.KeyPressMsg{Code: term.KeyPgUp})
				require.NotNil(t, read)
				result := read()
				if action == "clear" {
					d.typeText("/clear")
					d.key(term.KeyEnter, 0)
					d.waitFor("Context cleared")
				} else {
					d.typeText("/new")
					d.key(term.KeyEnter, 0)
					d.until("new session", func() bool { current := d.m.(bubble.Model).Exit().SessionID; return current != "" && current != id })
				}
				d.send(result)
				assert.NotContains(t, d.view(), "oldest-needle")
			}
			d.typeText("/quit")
			d.key(term.KeyEnter, 0)
			d.waitQuit()
		})
	}
}
