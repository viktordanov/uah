package bubble_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/bubble"
	"github.com/viktordanov/uah/internal/tui/term"
)

func TestTUI_ReviewPicker(t *testing.T) {
	dep := deps(t, "simple.jsonl")
	dep.Picker, dep.Cwd = true, t.TempDir()
	other := t.TempDir()
	dep.Sessions = func() ([]session.Info, error) {
		return []session.Info{
			{ID: "oldchat", Source: session.SourceTUI, Workspace: dep.Cwd, FirstPrompt: "fix the date"},
			{ID: "review01", Source: session.SourceReview, Workspace: dep.Cwd, FirstPrompt: "changes against 'main'", Held: true},
			{ID: "review02", Source: session.SourceReview, Workspace: other, FirstPrompt: "one commit"},
		}, nil
	}
	d := start(t, dep)
	d.waitFor("fix the date")
	assert.Contains(t, d.view(), "Reviews 1")
	assert.NotContains(t, d.view(), "changes against")
	d.key(term.KeyRight, 0)
	d.waitFor("changes against 'main'")
	assert.NotContains(t, d.view(), "fix the date")
	d.key(term.KeyTab, 0)
	d.waitFor("one commit")
	d.key(term.KeyDown, 0)
	d.key(term.KeyLeft, 0)
	d.waitFor("fix the date")
	d.key(term.KeyRight, 0)
	d.typeText("COMMIT")
	d.until("a single review", func() bool {
		return strings.Contains(d.view(), "one commit") && !strings.Contains(d.view(), "review01")
	})
	d.key(term.KeyEnter, 0)
	d.until("the selected parent opens", func() bool { return d.m.(bubble.Model).Exit().SessionID == "review02" })
	d.key('c', term.ModCtrl)
	d.waitQuit()
}
