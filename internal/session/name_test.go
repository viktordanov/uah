package session_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/session"
)

// TestSession_NameKeptAndClearedAcrossResume pins /rename's session side:
// the name is cleaned, kept in the sidecar without touching the first
// prompt, reported to a resumed session, shown by Title in a listing, and
// cleared back to the first prompt.
func TestSession_NameKeptAndClearedAcrossResume(t *testing.T) {
	dir := t.TempDir()
	open := func(id string) *harness {
		eng := newFakeEngine(fakeCaps{})
		s, err := session.Open(context.Background(), eng, session.Options{ID: id, Resumed: id != "", Settings: settings(), SessionsDir: dir, Source: session.SourceTUI})
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })

		return &harness{t: t, eng: eng, s: s}
	}
	listed := func(id string) session.Info {
		infos := []session.Info{{ID: id, FirstPrompt: "fix the login bug please"}}
		session.ApplySidecars(dir, infos)

		return infos[0]
	}

	h := open("")
	opened := h.until(isType[session.SessionOpened]).(session.SessionOpened)
	assert.Empty(t, opened.Name, "a new session has no name")

	// Named before its first message: the first message is still recorded.
	name, err := h.s.SetName("  login\tbug \x1b[31m  fix\n")
	require.NoError(t, err)
	assert.Equal(t, "login bug [31m fix", name, "one line, without control characters")
	renamed := h.until(isType[session.Renamed]).(session.Renamed)
	assert.Equal(t, name, renamed.Name)
	h.finishRun(h.runWith("fix the login bug please"))
	sc, _, err := session.ReadSidecar(dir, h.s.ID())
	require.NoError(t, err)
	assert.Equal(t, name, sc.Name)
	assert.Equal(t, "fix the login bug please", sc.FirstPrompt, "the name never replaces the first prompt")
	id := h.s.ID()
	require.NoError(t, h.s.Close())

	h = open(id)
	opened = h.until(isType[session.SessionOpened]).(session.SessionOpened)
	assert.Equal(t, name, opened.Name, "a resume reports the kept name")
	in := listed(id)
	assert.Equal(t, name, in.Name)
	assert.Equal(t, name, in.Title(), "a listing shows the name")

	name, err = h.s.SetName("   ")
	require.NoError(t, err)
	assert.Empty(t, name)
	h.until(func(e core.Event) bool { r, ok := e.(session.Renamed); return ok && r.Name == "" })
	in = listed(id)
	assert.Empty(t, in.Name)
	assert.Equal(t, "fix the login bug please", in.Title(), "cleared, the first prompt is the title again")
	sc, _, err = session.ReadSidecar(dir, id)
	require.NoError(t, err)
	assert.Equal(t, "fix the login bug please", sc.FirstPrompt)
}

func TestCleanName_CapsLength(t *testing.T) {
	long := strings.Repeat("ab ", 60)
	got := session.CleanName(long)
	assert.LessOrEqual(t, len([]rune(got)), session.NameMax)
	assert.Equal(t, strings.TrimSpace(got), got, "no trailing space after the cut")
	assert.Equal(t, "é名", session.CleanName("é名"), "characters, not bytes")
}

// TestSession_NameNeedsASidecar: a session that keeps no files cannot be
// named.
func TestSession_NameNeedsASidecar(t *testing.T) {
	h := newHarness(t, fakeCaps{})
	_, err := h.s.SetName("x")
	require.Error(t, err)
}
