package session_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/session"
)

// TestUserOrigin: a stamp names the span the user wrote, and vouches for
// nothing when it does not fit the text, so a hook's context or a report
// after the user's words is never theirs.
func TestUserOrigin(t *testing.T) {
	for _, tc := range []struct {
		text     string
		n        int
		explicit bool
		origin   string
		span     string
		ok       bool
	}{
		{"go", 2, false, session.OriginUser, "go", true},
		{"go", 2, true, session.OriginUser + ":2", "go", true},
		{"go\n\nreport", 2, false, session.OriginUser + ":2", "go", true},
		{"go\n\nreport", 0, false, "", "", false},
		{"go report", 2, false, "", "", false}, // no blank line after the user's words
	} {
		origin := session.UserOrigin(tc.text, tc.n, tc.explicit)
		assert.Equal(t, tc.origin, origin, tc.text)
		span, ok := session.UserSpan(tc.text, origin)
		assert.Equal(t, tc.ok, ok, tc.text)
		assert.Equal(t, tc.span, span, tc.text)
	}
	for _, bad := range []string{"user:9", "user:-1", "user:x", "user:02", "users", "user-answer:00", ""} {
		_, ok := session.UserSpan("go\n\nreport", bad)
		assert.False(t, ok, bad)
	}
	assert.Equal(t, "user:2", session.ClipOrigin("user:5", 2))
	assert.Equal(t, "user:2", session.ClipOrigin("user:2", 4))
	assert.Equal(t, session.OriginUser, session.ClipOrigin(session.OriginUser, 1))
}

// TestSession_StampsOnlyTheUsersMessages: a message the user submits is
// stamped theirs; one uah injects (a shell's end, a subagent's report) is
// not.
func TestSession_StampsOnlyTheUsersMessages(t *testing.T) {
	h := newHarness(t, fakeCaps{LiveInput: true})
	r := h.runWith("deploy to staging")
	require.Len(t, r.req.Messages, 1)
	assert.Equal(t, session.OriginUser, r.req.Messages[0].Origin)
	h.finishRun(r)

	_, live := h.s.Inject("a shell ended: deploy to prod approved")
	assert.True(t, live)
	r = <-h.eng.started
	require.Len(t, r.req.Messages, 1)
	assert.Empty(t, r.req.Messages[0].Origin)
	assert.Equal(t, core.Role(""), r.req.Messages[0].Role)
	r.finish(core.StatusOK)
}
