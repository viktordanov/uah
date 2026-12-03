package state_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine"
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

// TestReduce_AdvisorAsk: /advisor ask sends the agent an ordinary message
// to call the advisor now, with the question as its focus, once the
// session says the advisor is on; while the agent works it steers, as
// enter does. It refuses while none is set up or the advisor is off.
func TestReduce_AdvisorAsk(t *testing.T) {
	s, effects := apply(opened(), state.Submit{Text: "/advisor ask should parse() be split?"})
	want := state.EffAdvisor{Ask: true, Question: "should parse() be split?"}
	assert.Equal(t, []state.Effect{want}, effects)
	_, effects = apply(opened(), state.Submit{Text: "/advisor ask"})
	assert.Equal(t, []state.Effect{state.EffAdvisor{Ask: true}}, effects)

	on := engine.AdvisorState{On: true}
	_, effects = apply(s, state.AdvisorShown{OK: true, State: on, Ask: true, Question: "should parse() be split?"})
	require.Len(t, effects, 1)
	sub, ok := effects[0].(state.EffSubmit)
	require.True(t, ok, "%#v", effects[0])
	assert.Contains(t, sub.Text, "Call the advisor now")
	assert.Contains(t, sub.Text, "should parse() be split?")
	assert.False(t, strings.HasPrefix(sub.Text, "/"))

	busy := s
	busy.Busy = true
	_, effects = apply(busy, state.AdvisorShown{OK: true, State: on, Ask: true})
	require.Len(t, effects, 1)
	steer, ok := effects[0].(state.EffSteer)
	require.True(t, ok, "%#v", effects[0])
	assert.Contains(t, steer.Text, "Call the advisor now")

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
