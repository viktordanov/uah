package bubble_test

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uah/internal/agents"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/bubble"
	"github.com/viktordanov/uah/internal/tui/term"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// longTask makes the child's transcript taller than the window, to scroll.
var longTask = func() string {
	var b strings.Builder
	for i := range 60 {
		b.WriteString(`\nstep ` + strconv.Itoa(i))
	}

	return b.String()
}()

var agentID = regexp.MustCompile(`"agent_id":"(subagent-[0-9a-f-]{36})"`)

// childQuestionDeps opens interactive sessions whose main agent spawns a
// child, CHILD-Q, and waits for it, with [questions] subagents on; the
// child asks the migration question once gate closes, then answers.
func childQuestionDeps(t *testing.T, gate <-chan struct{}) (bubble.Deps, *fakellm.Server) {
	t.Helper()
	env := harnesstest.NewEnv(t)
	llm := fakellm.New(t,
		fakellm.Reply{Calls: []fakellm.Call{{Name: "spawn_agent", Args: `{"message":"CHILD-Q decide` + longTask + `"}`}}},
		fakellm.Reply{From: func(req fakellm.Request) fakellm.Reply {
			id := agentID.FindStringSubmatch(strings.Join(req.ToolOutputs, "\n"))[1]

			return fakellm.Reply{Calls: []fakellm.Call{{Name: "wait_agent", Args: `{"targets":["` + id + `"]}`}}}
		}},
		fakellm.Reply{Text: "The child is done."},
	)
	llm.Route("CHILD-Q",
		fakellm.Reply{Gate: gate, Calls: []fakellm.Call{{Name: engine.QuestionToolName, Args: migrationCall}}},
		fakellm.Reply{Text: "carried on"},
	)
	getenv := func(key string) string {
		switch key {
		case "OPENAI_API_KEY":
			return "test-key"
		case "SHELL":
			return "/bin/sh"
		}

		return env.Getenv(key)
	}
	mgr := agents.New(agents.Config{MaxDepth: 1, Questions: true})
	t.Cleanup(func() { _ = mgr.Close() }) // the child writes its files until it closes
	eng := embedded.New(embedded.Config{StateDir: env.StateDir, Provider: "openai", Getenv: getenv, AskUser: true, Subagents: mgr})
	settings := session.Settings{Provider: "openai", Model: "gpt-test", Effort: "high", Workspace: env.Workspace, BaseURL: llm.URL}

	return bubble.Deps{
		Open: func(ctx context.Context, id string) (*session.Session, []session.LoadedRun, error) {
			opts := session.Options{ID: id, Settings: settings, Interactive: true, SessionsDir: env.StateDir + "/sessions", Source: session.SourceTUI}
			mgr.Bind(eng, opts)
			s, err := session.Open(ctx, eng, opts)
			if err == nil {
				t.Cleanup(func() { _ = s.Close() }) // before the state directory goes
			}

			return s, nil, err
		},
		Sessions: func() ([]session.Info, error) { return nil, nil },
	}, llm
}

func isChildRequest(r fakellm.Request) bool {
	return slices.ContainsFunc(r.UserTexts, func(u string) bool { return strings.HasPrefix(u, "CHILD-Q") })
}

// TestTUI_ASubagentAsks: a child's question shows in the main view with
// the child's name, without moving the user: the draft waits aside. ctrl+o
// opens the child's transcript with the question above the composer, and
// ctrl+o returns. esc skips: the child gets "the user skipped the
// question" and carries on, the main agent's run is not interrupted, and
// the draft comes back.
func TestTUI_ASubagentAsks(t *testing.T) {
	gate := make(chan struct{})
	deps, llm := childQuestionDeps(t, gate)
	d := start(t, deps)
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release) // a failed step must not leave the child's request held
	d.typeText("delegate")
	d.key(term.KeyEnter, 0)
	d.until("the child's request", func() bool {
		return slices.ContainsFunc(llm.Requests(), isChildRequest)
	})
	d.typeText("my next message")
	release()

	d.waitFor("? Migration · 1 of 2 · agent Ada")
	assert.Empty(t, d.draft(), "the picker has the composer; the draft waits aside")
	assert.Contains(t, d.view(), "ctrl+o view · esc skip")

	d.key('o', term.ModCtrl)
	d.waitFor("AGENT VIEW · Ada")
	assert.Contains(t, d.view(), "ctrl+o back to main")
	assert.Regexp(t, `Waiting for your answer to Ada \(\d+s • esc to skip\)`, d.view(), "the status line says esc skips")
	assert.Contains(t, d.view(), "Which way should the migration take?", "the question stays")
	d.until("the child's transcript", func() bool { return strings.Contains(d.view(), "step 59") })
	assert.NotRegexp(t, `step 2\s`, d.view())
	for range 6 {
		d.send(term.KeyPressMsg{Code: term.KeyPgUp})
	}
	assert.Contains(t, d.view(), "step 2", "pgup scrolls the child's transcript while the picker shows")
	assert.Contains(t, d.view(), "Which way should the migration take?")

	d.key('o', term.ModCtrl)
	d.until("the main view", func() bool { return !strings.Contains(d.view(), "ctrl+o back to main") })
	assert.Contains(t, d.view(), "Which way should the migration take?")

	d.key(term.KeyEscape, 0)
	d.waitFor("Ada asked: Migration, Rollout → skipped")
	d.waitFor("The child is done.")
	assert.Equal(t, "my next message", d.draft(), "the draft is back")

	var child []string
	for _, r := range llm.Requests() {
		if isChildRequest(r) {
			child = append(child, r.ToolOutputs...)
		}
	}
	assert.Contains(t, child, engine.QuestionSkipped)
	assert.NotContains(t, strings.Join(llm.Requests()[len(llm.Requests())-1].ToolOutputs, "\n"), "interrupted", "the main agent's run went on")
}
