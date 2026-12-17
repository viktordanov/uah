package app_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/persistent"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// openPersistent opens a session on gpt-6.3-astra, whose bundled catalog
// entry lists effort persistent, at effort.
func openPersistent(t *testing.T, effort string, replies ...fakellm.Reply) *goalRun {
	t.Helper()
	_, in := setupEnv(t)
	t.Setenv("OPENAI_API_KEY", "test-key")
	llm := fakellm.New(t, replies...)
	in.Provider, in.Model, in.Effort, in.BaseURL, in.Interactive = "openai", "gpt-6.3-astra", effort, llm.URL, true
	g := &goalRun{t: t, in: in, llm: llm}
	g.open("")

	return g
}

func (g *goalRun) say(text string) []core.Event {
	g.t.Helper()
	_, err := g.s.Submit(text)
	require.NoError(g.t, err)

	return g.idle()
}

// kinds are the persistent-mode messages among a request's developer
// messages, in order.
func kinds(r fakellm.Request) []persistent.Kind {
	var out []persistent.Kind
	for _, text := range r.DeveloperTexts {
		if k, _ := persistent.Parse(text); k != persistent.KindNone {
			out = append(out, k)
		}
	}

	return out
}

func last[T any](items []T) T { return items[len(items)-1] }

// settingsIn are the session's settings as the last SessionOpened or
// SettingsChanged among events says.
func settingsIn(t *testing.T, events []core.Event) session.Settings {
	t.Helper()
	var s *session.Settings
	for _, e := range events {
		switch v := e.(type) {
		case session.SessionOpened:
			s = &v.Settings
		case session.SettingsChanged:
			s = &v.Settings
		}
	}
	require.NotNil(t, s)

	return *s
}

// TestPersistent_Session: at effort persistent the request's effort is
// "disabled", the first run tells the model the mode's instructions and
// its budget with a deadline 24 hours away, and each later run its own
// budget only; turning the effort to high turns the mode off with Codex's
// notices, and back on sends the instructions again. Every request extends
// the one before it: the messages go in order, never in place.
func TestPersistent_Session(t *testing.T) {
	g := openPersistent(t, session.EffortPersistent,
		fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "four"},
	)
	before := time.Now()
	s := settingsIn(t, g.say("first"))
	g.say("second")
	s.Effort = "high"
	_, err := g.s.SetSettings(s)
	require.NoError(t, err)
	g.say("third")
	s.Effort = session.EffortPersistent
	_, err = g.s.SetSettings(s)
	require.NoError(t, err)
	g.say("fourth")

	reqs := g.llm.Requests()
	require.Len(t, reqs, 4)
	assert.Equal(t, "disabled", reqs[0].Effort)
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget}, kinds(reqs[0]))
	mode := reqs[0].DeveloperTexts[len(reqs[0].DeveloperTexts)-2]
	assert.True(t, strings.HasPrefix(mode, "<persistent_mode>\n## Overview\n\nYou are now in persistent mode"), mode)
	assert.NotContains(t, mode, "update_up_next", "adapted to uah's tools")
	budget := last(reqs[0].DeveloperTexts)
	deadline := persistent.FormatDeadline(before.Add(24 * time.Hour))
	assert.True(t, strings.HasPrefix(budget, "<developer_instructions># Instructions\n\nBe extremely persistent."), budget)
	assert.Contains(t, budget, "</developer_instructions>\n\nThe task deadline is "+deadline[:15], "24 hours from the run's start")

	assert.Equal(t, "disabled", reqs[1].Effort)
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget, persistent.KindBudget}, kinds(reqs[1]), "a run's own budget; the instructions hold")

	assert.Equal(t, "high", reqs[2].Effort)
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget, persistent.KindBudget, persistent.KindRemoved, persistent.KindBudgetOff}, kinds(reqs[2]))

	assert.Equal(t, "disabled", reqs[3].Effort)
	assert.Equal(t, persistent.KindMode, kinds(reqs[3])[5], "on again")
	assert.Equal(t, persistent.KindBudget, kinds(reqs[3])[6])

	for i := 1; i < len(reqs); i++ {
		prev, next := conversation(reqs[i-1]), conversation(reqs[i])
		require.GreaterOrEqual(t, len(next), len(prev))
		for j, item := range prev {
			assert.JSONEq(t, string(item), string(next[j]), "request %d extends request %d at item %d", i, i-1, j)
		}
	}
}

// conversation is the request's input less the effort updates, which
// effort persistent, like ultra, strips (internal/engine/embedded,
// adaptive.go).
func conversation(r fakellm.Request) []json.RawMessage {
	return slices.DeleteFunc(slices.Clone(r.Input), func(item json.RawMessage) bool {
		return strings.Contains(string(item), `"type":"configuration_update"`)
	})
}

// TestPersistent_Resume: a resumed session knows the instructions are in
// its history, so its next run sends only the run's budget.
func TestPersistent_Resume(t *testing.T) {
	g := openPersistent(t, session.EffortPersistent, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"})
	g.say("first")
	id := g.s.ID()
	require.NoError(t, g.s.Close())
	g.in.Effort = ""
	g.open(id)
	assert.Equal(t, session.EffortPersistent, settingsIn(t, g.say("second")).Effort, "the resumed session's effort")

	reqs := g.llm.Requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget, persistent.KindBudget}, kinds(reqs[1]))
}

// TestPersistent_Compaction: a compaction keeps the instructions and the
// budget, so the request after it still runs in the mode, as Codex renders
// them in a fresh context. The model's own compaction goes at "disabled";
// uah's summary, when the backend does not compact, at the session's
// compaction effort.
func TestPersistent_Compaction(t *testing.T) {
	for _, tc := range []struct {
		name    string
		compact []fakellm.Reply
		marker  string
	}{
		{name: "remote", compact: []fakellm.Reply{{Compaction: "ENCRYPTED"}}, marker: `"encrypted_content":"ENCRYPTED"`},
		{name: "local", compact: []fakellm.Reply{{Text: "no compaction item"}, {Text: "the summary"}}, marker: "the summary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replies := slices.Concat([]fakellm.Reply{{Text: "one"}}, tc.compact, []fakellm.Reply{{Text: "two"}})
			g := openPersistent(t, session.EffortPersistent, replies...)
			g.say("first")
			require.NoError(t, g.s.Compact())
			g.say("second")

			reqs := g.llm.Requests()
			require.Len(t, reqs, len(replies))
			assert.Equal(t, "disabled", reqs[1].Effort, "the compaction_trigger request")
			after := last(reqs)
			assert.Equal(t, "disabled", after.Effort)
			assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget}, kinds(after), "kept once each: the instructions and the latest budget")
			assert.True(t, slices.ContainsFunc(after.Input, func(item json.RawMessage) bool { return strings.Contains(string(item), tc.marker) }), "compacted")
		})
	}
}

// TestPersistent_ModelWithoutTheMode: a model whose entry does not list
// persistent runs at its default, with a notice, and gets no message.
func TestPersistent_ModelWithoutTheMode(t *testing.T) {
	_, in := setupEnv(t)
	t.Setenv("OPENAI_API_KEY", "test-key")
	llm := fakellm.New(t, fakellm.Reply{Text: "one"})
	in.Provider, in.Model, in.Effort, in.BaseURL, in.Interactive = "openai", "gpt-6.2-astra", session.EffortPersistent, llm.URL, true
	g := &goalRun{t: t, in: in, llm: llm}
	g.open("")
	events := g.say("first")

	assert.Equal(t, "low", settingsIn(t, events).Effort, "gpt-6.2-astra's default")
	assert.True(t, slices.ContainsFunc(events, func(e core.Event) bool {
		n, ok := e.(session.Notice)

		return ok && n.Message == "gpt-6.2-astra does not list effort persistent: it runs at low, its default"
	}))
	reqs := llm.Requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "low", reqs[0].Effort)
	assert.Empty(t, kinds(reqs[0]))
}

// TestPersistent_LiveChange: turning the effort to high during a run
// sends the run Codex's notices, and its next request goes at high.
func TestPersistent_LiveChange(t *testing.T) {
	hold := make(chan struct{})
	g := openPersistent(t, session.EffortPersistent,
		fakellm.Reply{Commands: []string{"echo one"}, Hold: hold}, fakellm.Reply{Text: "done"},
	)
	var s session.Settings
	for e := range g.s.Events() {
		if o, ok := e.(session.SessionOpened); ok {
			s = o.Settings

			break
		}
	}
	_, err := g.s.Submit("work")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(g.llm.Requests()) == 1 }, 10*time.Second, 5*time.Millisecond, "the first request is out")
	s.Effort = "high"
	applied, err := g.s.SetSettings(s)
	require.NoError(t, err)
	assert.Equal(t, session.AppliedLive, applied)
	close(hold)
	g.idle()

	reqs := g.llm.Requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, "disabled", reqs[0].Effort)
	assert.Equal(t, "high", reqs[1].Effort)
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget, persistent.KindRemoved, persistent.KindBudgetOff}, kinds(reqs[1]))
}

// TestPersistent_Clear: /clear keeps the mode's messages, as it keeps the
// prepared context, so the run after it still runs in the mode.
func TestPersistent_Clear(t *testing.T) {
	g := openPersistent(t, session.EffortPersistent, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"})
	g.say("first")
	require.NoError(t, g.s.Clear())
	g.say("second")

	reqs := g.llm.Requests()
	require.Len(t, reqs, 2)
	after := reqs[1]
	assert.Equal(t, "disabled", after.Effort)
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget}, kinds(after))
	assert.Equal(t, []string{"second"}, after.UserTexts, "cleared")
}

// TestPersistent_Children: a child of a root in persistent mode runs at its
// model's default with no message of the mode; a fork, whose copied
// history holds the root's messages, turns them off.
func TestPersistent_Children(t *testing.T) {
	for _, fork := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "fork"}[fork], func(t *testing.T) {
			args := `{"message":"CHILD-P check the build"}`
			if fork {
				args = `{"message":"CHILD-P check the build","fork_context":true}`
			}
			_, in := setupEnv(t)
			t.Setenv("OPENAI_API_KEY", "test-key")
			llm := fakellm.New(t,
				fakellm.Reply{Calls: []fakellm.Call{{Name: "spawn_agent", Args: args}}},
				fakellm.Reply{From: func(req fakellm.Request) fakellm.Reply {
					id := strings.Split(strings.Split(req.ToolOutputs[0], `"agent_id":"`)[1], `"`)[0]

					return fakellm.Reply{Calls: []fakellm.Call{{Name: "wait_agent", Args: `{"targets":["` + id + `"]}`}}}
				}},
				fakellm.Reply{Text: "done"},
			)
			llm.Route("CHILD-P", fakellm.Reply{Text: "the build is fine"})
			in.Provider, in.Model, in.Effort, in.BaseURL, in.Interactive = "openai", "gpt-6.3-astra", session.EffortPersistent, llm.URL, true
			g := &goalRun{t: t, in: in, llm: llm}
			g.open("")
			g.say("delegate")

			var child *fakellm.Request
			for _, r := range llm.Requests() {
				if slices.ContainsFunc(r.UserTexts, func(u string) bool { return strings.HasPrefix(u, "CHILD-P") }) {
					child = &r

					break
				}
			}
			require.NotNil(t, child)
			if !fork {
				assert.Equal(t, "medium", child.Effort, "gpt-6.3-astra's default")
				assert.Empty(t, kinds(*child))

				return
			}
			// A fork keeps the parent's base effort on the request, so it shares
			// the parent's cache, and sets its own with an effort update.
			assert.NotEqual(t, "disabled", child.Effort)
			assert.Equal(t, []string{"medium"}, child.EffortUpdates, "gpt-6.3-astra's default")
			got := kinds(*child)
			require.GreaterOrEqual(t, len(got), 2)
			assert.Equal(t, []persistent.Kind{persistent.KindRemoved, persistent.KindBudgetOff}, got[len(got)-2:], "the copied messages turned off")
		})
	}
}
