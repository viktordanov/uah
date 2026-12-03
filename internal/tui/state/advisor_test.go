package state_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

func TestReduce_Advisor(t *testing.T) {
	s, effects := apply(opened(), state.Submit{Text: "/advisor gpt-6.1-sol xhigh"})
	assert.Equal(t, []state.Effect{state.EffAdvisor{Arg: "gpt-6.1-sol xhigh"}}, effects)

	s, _ = apply(s, state.AdvisorShown{Status: "advisor: gpt-6.1-sol at xhigh", OK: true, Arg: "gpt-6.1-sol xhigh"})
	assert.Equal(t, "advisor: gpt-6.1-sol at xhigh", s.Items[len(s.Items)-1].Text, "a change says only what the advisor is now")
	s, _ = apply(s, state.AdvisorShown{Err: errors.New("the tool policy does not allow the advisor")})
	assert.Equal(t, "/advisor: the tool policy does not allow the advisor", s.Items[len(s.Items)-1].Text)
	s, _ = apply(s, state.AdvisorShown{})
	assert.Contains(t, s.Items[len(s.Items)-1].Text, "needs the embedded engine")

	s, _ = apply(s, state.AdvisorShown{Status: "advisor: off for this session", OK: true, Arg: "off", Pending: true})
	assert.Equal(t, "advisor: off for this session; applies when the session opens", s.Items[len(s.Items)-1].Text)
	n := len(s.Items)
	s, _ = apply(s, state.AdvisorShown{Status: "advisor: off for this session", OK: true, Arg: "off", Quiet: true})
	assert.Len(t, s.Items, n, "a held argument applies quietly once the session opens")
	s, _ = apply(s, state.AdvisorShown{Err: errors.New("usage"), Arg: "off", Quiet: true})
	assert.Len(t, s.Items, n+1, "but its error shows")
}

// TestReduce_AdvisorGuide: /advisor alone says how the advisor is used
// while it is on, and how to set one up while there is none.
func TestReduce_AdvisorGuide(t *testing.T) {
	s, _ := apply(opened(), state.AdvisorShown{Status: "advisor: the command claude", OK: true, State: engine.AdvisorState{On: true}})
	text := s.Items[len(s.Items)-1].Text
	assert.True(t, strings.HasPrefix(text, "advisor: the command claude\n"), text)
	for _, want := range []string{"calls it on its own", "before it commits to an approach", "when it is stuck", "before it says it is done", "/advisor ask [question]", "/advisor off"} {
		assert.Contains(t, text, want)
	}
	assert.NotContains(t, text, "/advisor <model>", "not on a provider without the model backend")

	s, _ = apply(s, state.AdvisorShown{Status: "advisor: m1", OK: true, State: engine.AdvisorState{On: true, PickModel: true}})
	assert.Contains(t, s.Items[len(s.Items)-1].Text, "/advisor <model> [effort] picks another model")

	s, _ = apply(s, state.AdvisorShown{Status: "advisor: off (set [advisor] model or command in the config)", OK: true, State: engine.AdvisorState{None: true}})
	text = s.Items[len(s.Items)-1].Text
	assert.True(t, strings.HasPrefix(text, "advisor: none is set up\n"), text)
	assert.Contains(t, text, "On the openai-codex provider, /advisor <model> [effort]")
	assert.Contains(t, text, "uah-customization skill")
}

// TestReduce_AdvisorAsk: /advisor ask makes an ordinary message that
// tells the agent to call the advisor now, with the question as its focus
// and its images; while the agent works it steers, as enter does. The
// session checks the advisor is on and sends it (bubble), so only its
// refusal comes back: none is set up, or what keeps it off.
func TestReduce_AdvisorAsk(t *testing.T) {
	s, effects := apply(opened(), state.Submit{Text: "/advisor ask should parse() be split?"})
	require.Len(t, effects, 1)
	ask, ok := effects[0].(state.EffAdvisor)
	require.True(t, ok, "%#v", effects[0])
	assert.True(t, ask.Ask)
	assert.False(t, ask.Steer, "idle: it starts a run")
	assert.Contains(t, ask.Text, "Call the advisor now")
	assert.Contains(t, ask.Text, "should parse() be split?")
	assert.False(t, strings.HasPrefix(ask.Text, "/"))

	_, effects = apply(opened(), state.Submit{Text: "/advisor ask"})
	require.Len(t, effects, 1)
	assert.Contains(t, effects[0].(state.EffAdvisor).Text, "on where things stand")

	_, effects = apply(opened(), state.Submit{Text: "/advisor ask\tIs this safe?"})
	require.Len(t, effects, 1)
	assert.True(t, effects[0].(state.EffAdvisor).Ask, "any space after ask")
	assert.Contains(t, effects[0].(state.EffAdvisor).Text, "on this: Is this safe?")
	_, effects = apply(opened(), state.Submit{Text: "/advisor askew"})
	assert.Equal(t, []state.Effect{state.EffAdvisor{Arg: "askew"}}, effects, "a model, not ask")

	img, _ := apply(opened(), state.ImageAttached{Image: stored("a")})
	labeled := stored("a")
	labeled.Label = "[Image #1]"
	img, effects = apply(img, state.Submit{Text: "/advisor ask is [Image #1] right?"})
	require.Len(t, effects, 1)
	assert.Equal(t, images.Join("Call the advisor now for a second opinion on this: is [Image #1] right?\nThen go on with its advice in mind.",
		[]images.Image{labeled}), effects[0].(state.EffAdvisor).Text, "the question's image goes with it")
	assert.Empty(t, img.Attached)

	busy := opened()
	busy.Busy = true
	for key, when := range map[string]session.When{state.KeyEnter: session.SendAfterTool, state.KeyCtrlEnter: session.SendNow} {
		after, effects := apply(busy, busy.SendIntent(key, "/advisor ask"))
		require.Len(t, effects, 1, key)
		assert.Equal(t, state.EffAdvisor{Ask: true, Text: effects[0].(state.EffAdvisor).Text, Steer: true, When: when}, effects[0], "steers as %s sends", key)
		_, effects = apply(after, state.Submit{Text: "/advisor ask"})
		assert.False(t, effects[0].(state.EffAdvisor).Steer, "the key's timing does not outlast its command")
	}
	_, effects = apply(busy, busy.SendIntent(state.KeyTab, "/advisor ask"))
	require.Len(t, effects, 1)
	assert.False(t, effects[0].(state.EffAdvisor).Steer, "tab: after the run")

	s, effects = apply(s, state.AdvisorShown{OK: true, State: engine.AdvisorState{None: true}, Ask: true})
	assert.Empty(t, effects)
	assert.Equal(t, "/advisor ask: no advisor is set up; /advisor shows how to set one up", s.Items[len(s.Items)-1].Text)
	s, effects = apply(s, state.AdvisorShown{OK: true, Status: "advisor: off for this session (/advisor on turns it back on)", Ask: true})
	assert.Empty(t, effects)
	assert.Equal(t, "/advisor ask: the advisor is off for this session (/advisor on turns it back on)", s.Items[len(s.Items)-1].Text)
}

// TestMenu_AdvisorBare: enter on /advisor in the menu shows the advisor,
// as /advisor alone does; tab still adds the space for an argument.
func TestMenu_AdvisorBare(t *testing.T) {
	for _, draft := range []string{"/advisor", "/advi"} {
		_, effects := apply(opened(), state.MenuEnter{Draft: draft})
		assert.Equal(t, []state.Effect{state.EffSetDraft{Text: ""}, state.EffAdvisor{}}, effects, draft)
	}

	_, effects := apply(opened(), state.MenuAccept{Draft: "/advi"})
	assert.Equal(t, []state.Effect{state.EffSetDraft{Text: "/advisor "}}, effects)
}

// TestToolOutput_Advisor: the advice lands on its call whole.
func TestToolOutput_Advisor(t *testing.T) {
	s := fold(inWorkspace(),
		called("a", engine.AdvisorToolName, `{}`),
		engine.ToolOutput{At: t0, CallID: "a", Result: "1. Check \x1b[31mit\x1b[0m.\r\n2. Ship\x07 it.\n", Size: 24},
	)
	assert.Equal(t, "1. Check it.\n2. Ship it.", item(t, s, "call:a").Result, "no escape sequences or control characters")

	read := "The advisor is unavailable (the command uah failed with exit status 2: unknown key); go on without it.\n" +
		"config: line 3: unknown key \"advisor\"\nunknown key"
	s = fold(inWorkspace(),
		called("b", engine.AdvisorToolName, `{}`),
		engine.ToolOutput{At: t0, CallID: "b", Error: "the command uah failed with exit status 2:\a unknown\b key", Result: read},
	)
	assert.Equal(t, "the command uah failed with exit status 2: unknown key", item(t, s, "call:b").ErrorLine, "a call that got no advice shows why, with no control characters")
	assert.Equal(t, read, item(t, s, "call:b").Result, "the stderr, for the detailed view")
}
