package bubble_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	uaharness "github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/testing/fixtures"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/bubble"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// advisorEngine is the fake runner with an advisor that /advisor shows
// and changes: on until "off", and the arguments it got, by session.
type advisorEngine struct {
	engine.Engine

	mu   sync.Mutex
	off  bool
	args []string
}

func (e *advisorEngine) Advisor(sessionID, _, arg string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.args = append(e.args, sessionID+":"+arg)
	if arg == "off" {
		e.off = true
	}
	if e.off {
		return "advisor: off for this session (/advisor on turns it back on)", nil
	}

	return "advisor: the command claude, which reads the transcript as text", nil
}

func (e *advisorEngine) AdvisorState(string, string) engine.AdvisorState {
	e.mu.Lock()
	defer e.mu.Unlock()

	return engine.AdvisorState{On: !e.off}
}

func (e *advisorEngine) got() []string {
	e.mu.Lock()
	defer e.mu.Unlock()

	return append([]string(nil), e.args...)
}

// advisorDeps opens sessions on an advisorEngine once release is closed,
// so a test can type while no session is open.
func advisorDeps(t *testing.T) (bubble.Deps, *advisorEngine, chan struct{}) {
	t.Helper()
	env := harnesstest.NewEnv(t)
	t.Setenv("FAKERUNNER_FIXTURE", fixtures.Path("simple.jsonl"))
	t.Setenv("FAKERUNNER_ECHO", "1")
	eng := &advisorEngine{Engine: harnesstest.RunnerEngine(uaharness.Config{
		RunnerPath: harnesstest.FakeRunner(t), StateDir: env.StateDir, KillGrace: 300 * time.Millisecond, Getenv: env.Getenv,
	})}
	settings := session.Settings{Provider: "openai-codex", Model: "gpt-6-sol", Effort: "high", Workspace: env.Workspace}
	release := make(chan struct{})

	return bubble.Deps{
		Open: func(ctx context.Context, id string) (*session.Session, []session.LoadedRun, error) {
			<-release
			s, err := session.Open(ctx, eng, session.Options{ID: id, Resumed: id != "", Settings: settings})

			return s, nil, err
		},
		Sessions: func() ([]session.Info, error) { return session.Sessions(env.StateDir) },
	}, eng, release
}

// TestTUI_Advisor: /advisor shows the session's advisor and how to use
// it; its answer was once dropped on the way back to the screen.
func TestTUI_Advisor(t *testing.T) {
	d, _, release := advisorDeps(t)
	close(release)
	dr := start(t, d)
	dr.until("the session is open", func() bool { return dr.m.(bubble.Model).Exit().SessionID != "" })

	dr.typeText("/advisor")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("advisor: the command claude")
	dr.waitFor("/advisor ask [question] makes the agent call it now.")
}

// TestTUI_AdvisorBeforeSession: before a session opens, /advisor answers
// at once from the configuration, and an argument applies to the session
// once it opens, without a second answer.
func TestTUI_AdvisorBeforeSession(t *testing.T) {
	d, eng, release := advisorDeps(t)
	preview := &advisorEngine{}
	d.Advisor = func(arg string) state.AdvisorShown {
		status, err := preview.Advisor("before", "openai-codex", arg)

		return state.AdvisorShown{Status: status, State: preview.AdvisorState("", ""), OK: true, Err: err}
	}
	dr := start(t, d)

	dr.typeText("/advisor")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("advisor: the command claude")
	assert.Contains(t, dr.view(), "calls it on its own")

	dr.typeText("/advisor off")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("advisor: off for this session (/advisor on turns it back on); applies when the session opens")
	assert.Empty(t, eng.got(), "no session yet")

	close(release)
	dr.until("the session is open", func() bool { return dr.m.(bubble.Model).Exit().SessionID != "" })
	id := dr.m.(bubble.Model).Exit().SessionID
	dr.until("off applied to the session", func() bool { return len(eng.got()) == 1 })
	assert.Equal(t, []string{id + ":off"}, eng.got())
	dr.pump(50 * time.Millisecond)
	// The new session's transcript starts empty, so a second answer would
	// be all it shows.
	assert.NotContains(t, dr.view(), "advisor: off for this session", "the held argument applies quietly")
}

// TestTUI_AdvisorAsk: /advisor ask sends the agent an ordinary message,
// which the transcript shows; while the advisor is off it refuses.
func TestTUI_AdvisorAsk(t *testing.T) {
	d, eng, release := advisorDeps(t)
	close(release)
	dr := start(t, d)
	dr.until("the session is open", func() bool { return dr.m.(bubble.Model).Exit().SessionID != "" })

	dr.typeText("/advisor ask is the plan sound?")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("λ Call the advisor now for a second opinion on this: is the plan sound?")
	dr.waitIdle()

	_, err := eng.Advisor("x", "", "off")
	require.NoError(t, err)
	dr.typeText("/advisor ask")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("/advisor ask: the advisor is off for this session")
}

// TestTUI_AdvisorAskBeforeSession: /advisor ask before a session opens
// waits for it, and the session that opens decides.
func TestTUI_AdvisorAskBeforeSession(t *testing.T) {
	d, _, release := advisorDeps(t)
	d.Advisor = func(string) state.AdvisorShown {
		return state.AdvisorShown{Status: "advisor: off", OK: true} // the preview says off; the session says on
	}
	dr := start(t, d)
	dr.typeText("/advisor ask")
	dr.key(term.KeyEnter, 0)
	dr.pump(50 * time.Millisecond)
	assert.NotContains(t, dr.view(), "/advisor ask:", "no answer before the session opens")

	close(release)
	dr.waitFor("λ Call the advisor now for a second opinion on where things stand")
	dr.waitIdle() // the run writes its record until it ends; TempDir cleanup must come after
}
