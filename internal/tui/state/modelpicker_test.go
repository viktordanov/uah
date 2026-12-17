package state_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/persistent"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

// pickerCatalog is a list with per-model efforts: gpt-6-sol from low to
// ultra (default low), gpt-6-luna without ultra (default medium), and
// gpt-6-mini with a single level.
func pickerCatalog() models.Catalog {
	return models.Catalog{Provider: "openai-codex", Origin: models.OriginLive, Models: []models.Model{
		{
			ID: "gpt-6-sol", ReasoningLevels: []string{"low", "medium", "high", "xhigh", "max", "ultra"}, DefaultEffort: "low",
			ReasoningHelp: map[string]string{"low": "Fast responses with lighter reasoning"},
		},
		{ID: "gpt-6-luna", ReasoningLevels: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
		{ID: "gpt-6-mini", ReasoningLevels: []string{"medium"}, DefaultEffort: "medium"},
		{ID: "gpt-secret", Hidden: true},
	}}
}

func levels(rows []state.EffortRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Level)
	}

	return out
}

func TestSpeedChecksCatalogAndResetsOnModelChange(t *testing.T) {
	c := pickerCatalog()
	c.Models[0].ServiceTiers = []string{"priority", "ultrafast"}
	s, effects := apply(opened(), state.Submit{Text: "/speed ultrafast"})
	require.Equal(t, []state.Effect{state.EffLoadModels{Provider: c.Provider}}, effects)
	s, effects = apply(s, state.ModelsLoaded{Catalog: c})
	require.Len(t, effects, 1)
	selected := effects[0].(state.EffSetSettings).Settings
	require.Equal(t, "ultrafast", selected.ServiceTier)
	require.Equal(t, s.Settings.Effort, selected.Effort)
	s.Settings = selected
	_, effects = apply(s, state.Submit{Text: "/model gpt-6-luna medium"})
	require.Len(t, effects, 1)
	assert.Empty(t, effects[0].(state.EffSetSettings).Settings.ServiceTier)
}

func modelIDs(list []models.Model) []string {
	out := make([]string, 0, len(list))
	for _, m := range list {
		out = append(out, m.ID)
	}

	return out
}

func withModelEffort(model, effort string) session.Settings {
	s := settings()
	s.Model, s.Effort = model, effort

	return s
}

// TestModelPicker_LoadsThenListsTheModels: /model with no list loads it and
// shows the models once it arrives, the current one selected.
func TestModelPicker_LoadsThenListsTheModels(t *testing.T) {
	s, effects := apply(opened(), state.Submit{Text: "/model"})
	assert.Equal(t, []state.Effect{state.EffLoadModels{Provider: "openai-codex"}}, effects)
	require.NotNil(t, s.ModelPicker)
	assert.True(t, s.ModelPicker.Loading)
	s, _ = apply(s, state.ModelPickEnter{}, state.ModelPickMove{Delta: 1})
	assert.True(t, s.ModelPicker.Loading, "keys wait for the list")

	s, _ = apply(s, state.ModelsLoaded{Catalog: pickerCatalog()})
	assert.False(t, s.ModelPicker.Loading)
	assert.Equal(t, []string{"gpt-6-sol", "gpt-6-luna", "gpt-6-mini"}, modelIDs(s.PickerModels()), "hidden models are not listed")
	assert.Equal(t, 0, s.ModelPicker.Index, "the current model")
}

// TestModelPicker_PickModelThenEffort: enter on a model lists its efforts
// with its default selected; enter on one applies both.
func TestModelPicker_PickModelThenEffort(t *testing.T) {
	s, _ := apply(opened(), state.ModelsLoaded{Catalog: pickerCatalog()}, state.Submit{Text: "/model"})
	s, effects := apply(s, state.ModelPickMove{Delta: 1}, state.ModelPickEnter{})
	assert.Empty(t, effects)
	assert.Equal(t, "gpt-6-luna", s.ModelPicker.Model)
	rows := s.PickerEfforts()
	assert.Equal(t, []string{"low", "medium", "high"}, levels(rows), "the model's levels, not every level")
	assert.True(t, rows[1].Default)
	assert.Equal(t, 1, s.ModelPicker.Index, "the default is preselected on another model")

	s, effects = apply(s, state.ModelPickMove{Delta: 1}, state.ModelPickEnter{})
	assert.Equal(t, []state.Effect{state.EffSetSettings{Settings: withModelEffort("gpt-6-luna", "high")}}, effects)
	assert.Nil(t, s.ModelPicker, "the panel closes")
}

// TestModelPicker_CurrentModelSelectsTheCurrentEffort follows Codex: on the
// model in use, the session's effort is selected, not the default.
func TestModelPicker_CurrentModelSelectsTheCurrentEffort(t *testing.T) {
	s, _ := apply(opened(), state.ModelsLoaded{Catalog: pickerCatalog()}, state.Submit{Text: "/model"}, state.ModelPickEnter{})
	rows := s.PickerEfforts()
	require.Len(t, rows, 6)
	assert.Equal(t, "high", rows[s.ModelPicker.Index].Level)
	assert.True(t, rows[2].Current)
	assert.True(t, rows[0].Default)
	assert.Equal(t, "Fast responses with lighter reasoning", rows[0].Help)

	s, effects := apply(s, state.ModelPickEnter{})
	assert.Empty(t, effects, "nothing changed")
	assert.Contains(t, s.Items[len(s.Items)-1].Text, "unchanged")
}

// TestModelPicker_EscGoesBackThenCloses: esc on the efforts goes back to the
// models with the chosen one selected; esc there closes the panel.
func TestModelPicker_EscGoesBackThenCloses(t *testing.T) {
	s, _ := apply(opened(), state.ModelsLoaded{Catalog: pickerCatalog()}, state.Submit{Text: "/model"},
		state.ModelPickMove{Delta: 1}, state.ModelPickEnter{})
	s, effects := apply(s, state.ModelPickEsc{})
	assert.Empty(t, effects)
	require.NotNil(t, s.ModelPicker)
	assert.Empty(t, s.ModelPicker.Model)
	assert.Equal(t, 1, s.ModelPicker.Index, "gpt-6-luna stays selected")

	s, effects = apply(s, state.ModelPickEsc{})
	assert.Empty(t, effects)
	assert.Nil(t, s.ModelPicker)
	assert.Equal(t, settings(), s.Settings, "nothing applied")
}

// TestModelPicker_MoveWraps moves through the rows and around.
func TestModelPicker_MoveWraps(t *testing.T) {
	s, _ := apply(opened(), state.ModelsLoaded{Catalog: pickerCatalog()}, state.Submit{Text: "/model"}, state.ModelPickMove{Delta: -1})
	assert.Equal(t, 2, s.ModelPicker.Index)
}

// TestModelPicker_SingleLevelAppliesAtOnce: a model with one level needs
// no second step, as in Codex.
func TestModelPicker_SingleLevelAppliesAtOnce(t *testing.T) {
	s, _ := apply(opened(), state.ModelsLoaded{Catalog: pickerCatalog()}, state.Submit{Text: "/model"}, state.ModelPickMove{Delta: 2})
	s, effects := apply(s, state.ModelPickEnter{})
	assert.Equal(t, []state.Effect{state.EffSetSettings{Settings: withModelEffort("gpt-6-mini", "medium")}}, effects)
	assert.Nil(t, s.ModelPicker)
}

// TestModelPicker_TypedModel: /model <id> opens at the model's efforts,
// /model <id> <effort> applies both, and an unknown model or effort is
// refused without the panel.
func TestModelPicker_TypedModel(t *testing.T) {
	loaded := func() state.State {
		s, _ := apply(opened(), state.ModelsLoaded{Catalog: pickerCatalog()})

		return s
	}

	s, effects := apply(loaded(), state.Submit{Text: "/model gpt-6-luna"})
	assert.Empty(t, effects)
	require.NotNil(t, s.ModelPicker)
	assert.Equal(t, "gpt-6-luna", s.ModelPicker.Model)
	assert.Equal(t, "medium", s.PickerEfforts()[s.ModelPicker.Index].Level)

	s, effects = apply(loaded(), state.Submit{Text: "/model gpt-6-luna low"})
	assert.Equal(t, []state.Effect{state.EffSetSettings{Settings: withModelEffort("gpt-6-luna", "low")}}, effects)
	assert.Nil(t, s.ModelPicker)

	s, effects = apply(loaded(), state.Submit{Text: "/model gpt-6-luna ultra"})
	assert.Empty(t, effects)
	assert.Equal(t, "gpt-6-luna does not accept effort ultra (low, medium, high)", s.Items[len(s.Items)-1].Text)

	s, effects = apply(loaded(), state.Submit{Text: "/model gpt-6-lune"})
	assert.Empty(t, effects)
	assert.Nil(t, s.ModelPicker)
	assert.Contains(t, s.Items[len(s.Items)-1].Text, "gpt-6-lune is not available on openai-codex; did you mean gpt-6-luna")
}

// TestModelPicker_NoModels: a provider that lists nothing says so and
// points at /model <id>.
func TestModelPicker_NoModels(t *testing.T) {
	s, _ := apply(opened(), state.Submit{Text: "/model"}, state.ModelsLoaded{Catalog: models.Catalog{Provider: "openai-codex", Origin: models.OriginNone}})
	assert.Nil(t, s.ModelPicker)
	assert.Equal(t, "openai-codex lists no models; use /model <id> [effort]", s.Items[len(s.Items)-1].Text)
}

// TestModelPicker_EnterOnTheMenuOpensIt: enter on /model in the command
// menu opens the picker, while tab still leaves room for an argument.
func TestModelPicker_EnterOnTheMenuOpensIt(t *testing.T) {
	loaded := func() state.State {
		s, _ := apply(opened(), state.ModelsLoaded{Catalog: pickerCatalog()})

		return s
	}
	s, effects := apply(loaded(), state.MenuEnter{Draft: "/mod"})
	assert.Equal(t, []state.Effect{state.EffSetDraft{Text: ""}}, effects)
	require.NotNil(t, s.ModelPicker)

	_, effects = apply(loaded(), state.MenuAccept{Draft: "/mod"})
	assert.Equal(t, []state.Effect{state.EffSetDraft{Text: "/model "}}, effects)
	_, effects = apply(loaded(), state.MenuEnter{Draft: "/rev"})
	assert.Equal(t, state.EffSetDraft{Text: "/review "}, effects[0], "other commands still wait for their argument")
}

// TestModelPicker_LeavesOutEffortsUahDoesNotRun: an entry may list
// persistent without the mode's messages, which uah needs to run it. The
// picker does not offer it, and /model with it says so instead of failing
// later.
func TestModelPicker_LeavesOutEffortsUahDoesNotRun(t *testing.T) {
	catalog := models.Catalog{Provider: "openai-codex", Origin: models.OriginLive, Models: []models.Model{{
		ID: "gpt-6.3-astra", DefaultEffort: "medium",
		ReasoningLevels: []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"},
		ReasoningHelp:   map[string]string{"persistent": "Keep working on long-running tasks"},
	}}}
	loaded := func() state.State {
		s, _ := apply(opened(), state.ModelsLoaded{Catalog: catalog})

		return s
	}

	s, effects := apply(loaded(), state.Submit{Text: "/model gpt-6.3-astra"})
	assert.Empty(t, effects)
	assert.Equal(t, session.Efforts, levels(s.PickerEfforts()), "every level but persistent")
	assert.Equal(t, "medium", s.PickerEfforts()[s.ModelPicker.Index].Level, "the default is preselected")

	s, effects = apply(s, state.ModelPickMove{Delta: -2}, state.ModelPickEnter{})
	assert.Equal(t, []state.Effect{state.EffSetSettings{Settings: withModelEffort("gpt-6.3-astra", "ultra")}}, effects, "the last row is ultra")
	assert.Nil(t, s.ModelPicker)

	s, effects = apply(loaded(), state.Submit{Text: "/model gpt-6.3-astra persistent"})
	assert.Empty(t, effects)
	assert.Equal(t, "gpt-6.3-astra does not accept effort persistent (low, medium, high, xhigh, max, ultra)", s.Items[len(s.Items)-1].Text)
}

// TestModelPicker_Persistent: on a model whose entry has the mode, the
// picker offers persistent as a row like the others, with the catalog's
// description, and /effort and /model take it; without the list, /effort
// leaves it to the session.
func TestModelPicker_Persistent(t *testing.T) {
	astra := models.Model{
		ID: "gpt-6.3-astra", DefaultEffort: "medium",
		ReasoningLevels: []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"},
		ReasoningHelp:   map[string]string{"persistent": "Keep working on long-running tasks"},
		Persistent:      &models.Persistent{Instructions: "KEEP GOING"},
	}
	catalog := models.Catalog{Provider: "openai-codex", Origin: models.OriginLive, Models: []models.Model{astra, {ID: "gpt-6-sol", ReasoningLevels: session.Efforts}}}
	loaded := func() state.State {
		s, _ := apply(opened(), state.ModelsLoaded{Catalog: catalog})

		return s
	}

	s, _ := apply(loaded(), state.Submit{Text: "/model gpt-6.3-astra"})
	rows := s.PickerEfforts()
	assert.Equal(t, append(slices.Clone(session.Efforts), "persistent"), levels(rows))
	assert.Equal(t, "Keep working on long-running tasks", rows[len(rows)-1].Help)
	_, effects := apply(s, state.ModelPickMove{Delta: -2}, state.ModelPickEnter{})
	assert.Equal(t, []state.Effect{state.EffSetSettings{Settings: withModelEffort("gpt-6.3-astra", "persistent")}}, effects)

	_, effects = apply(loaded(), state.Submit{Text: "/model gpt-6.3-astra persistent"})
	assert.Equal(t, []state.Effect{state.EffSetSettings{Settings: withModelEffort("gpt-6.3-astra", "persistent")}}, effects)

	on, _ := apply(loaded(), session.SettingsChanged{At: t0, Settings: withModelEffort("gpt-6.3-astra", "high")})
	_, effects = apply(on, state.Submit{Text: "/effort persistent"})
	assert.Equal(t, []state.Effect{state.EffSetSettings{Settings: withModelEffort("gpt-6.3-astra", "persistent")}}, effects)

	_, effects = apply(loaded(), state.Submit{Text: "/effort persistent"})
	assert.Empty(t, effects, "gpt-6-sol has no persistent mode")

	_, effects = apply(opened(), state.Submit{Text: "/effort persistent"})
	assert.Equal(t, []state.Effect{state.EffSetSettings{Settings: withModelEffort("gpt-6-sol", "persistent")}}, effects, "without the list, the session decides")
	_, effects = apply(opened(), state.Submit{Text: "/model gpt-6.3-astra persistent"})
	assert.Equal(t, []state.Effect{state.EffSetSettings{Settings: withModelEffort("gpt-6.3-astra", "persistent")}}, effects, "and so does /model")
}

func TestEffortMenuUsesModelLevels(t *testing.T) {
	s, _ := apply(opened(), state.ModelsLoaded{Catalog: pickerCatalog()})
	s.Settings.Model = "gpt-6-luna"
	assert.Equal(t, []string{"low", "medium", "high"}, labels(s.Suggestions("/effort ")))

	s.Settings.Model = "gpt-6.3-astra"
	assert.Contains(t, labels(s.Suggestions("/effort ")), "persistent", "an older catalog lacks this model")
	s, _ = apply(s, state.ModelsLoaded{Catalog: models.Bundled(s.Settings.Provider)})
	require.Equal(t, session.SessionEfforts, labels(s.Suggestions("/effort ")))
	s, effects := apply(s, state.MenuMove{Draft: "/effort ", Delta: -1}, state.MenuEnter{Draft: "/effort "})
	assert.Equal(t, []state.Effect{state.EffSetDraft{}, state.EffSetSettings{Settings: withModelEffort(s.Settings.Model, "persistent")}}, effects)

	c := pickerCatalog()
	c.Models = append(c.Models, models.Model{ID: s.Settings.Model, ReasoningLevels: []string{"high", "persistent"}})
	s, _ = apply(s, state.ModelsLoaded{Catalog: c})
	assert.Equal(t, []string{"high"}, labels(s.Suggestions("/effort ")), "the mode needs its instructions")
}

func TestEffortMenuWhileCatalogLoads(t *testing.T) {
	s := opened()
	s.Settings.Model = "gpt-6.3-astra"
	s, effects := apply(s, state.MenuEnter{Draft: "/eff"})
	require.Contains(t, effects, state.EffLoadModels{Provider: s.Settings.Provider})
	rows, _ := s.MenuRows("/effort ")
	require.Contains(t, labels(rows), "persistent", "the bundled model describes the seventh choice immediately")
	assert.Nil(t, s.Menu.Models, "a preview must not finish the pending load")
	s, _ = apply(s, state.MenuMove{Draft: "/effort ", Delta: -1})
	rows, index := s.MenuRows("/effort ")
	require.Equal(t, "persistent", rows[index].Label)
	c := models.Catalog{Provider: s.Settings.Provider, Origin: models.OriginLive, Models: []models.Model{
		{ID: s.Settings.Model, ReasoningLevels: []string{"high", "max"}},
	}}
	s, _ = apply(s, state.ModelsLoaded{Catalog: c})
	rows, index = s.MenuRows("/effort ")
	assert.Equal(t, []string{"high", "max"}, labels(rows))
	require.Equal(t, 1, index, "the live list still has a visible selection")
	s, _ = apply(s, state.MenuMove{Draft: "/effort ", Delta: 1})
	_, index = s.MenuRows("/effort ")
	assert.Zero(t, index, "wrap from the last visible row")
}

// TestModelPicker_ModelWithNoEffortUahRuns: an entry that lists only efforts
// uah does not run does not fall back to every level uah knows. The picker,
// /model, /effort, and alt+. refuse it or do nothing, and no row is empty.
func TestModelPicker_ModelWithNoEffortUahRuns(t *testing.T) {
	only := []string{"persistent"}
	catalog := models.Catalog{Provider: "openai-codex", Origin: models.OriginLive, Models: []models.Model{
		{ID: "gpt-6-sol", ReasoningLevels: only, DefaultEffort: "persistent"},
		{ID: "gpt-long", ReasoningLevels: only, DefaultEffort: "persistent"},
	}}
	loaded := func() state.State {
		s, _ := apply(opened(), state.ModelsLoaded{Catalog: catalog})

		return s
	}
	const notice = "gpt-long lists no effort that uah runs (uah runs low, medium, high, xhigh, max, ultra)"

	s, effects := apply(loaded(), state.Submit{Text: "/model"}, state.ModelPickMove{Delta: 1}, state.ModelPickEnter{})
	assert.Empty(t, effects)
	assert.Nil(t, s.ModelPicker, "the picker closes instead of showing no rows")
	assert.Equal(t, notice, s.Items[len(s.Items)-1].Text)

	for _, text := range []string{"/model gpt-long", "/model gpt-long high"} {
		s, effects = apply(loaded(), state.Submit{Text: text})
		assert.Empty(t, effects, text)
		assert.Nil(t, s.ModelPicker, text)
		assert.Equal(t, notice, s.Items[len(s.Items)-1].Text, text)
	}

	s, effects = apply(loaded(), state.Submit{Text: "/effort low"})
	assert.Empty(t, effects)
	assert.Contains(t, s.Items[len(s.Items)-1].Text, "gpt-6-sol lists no effort that uah runs")

	_, effects = apply(loaded(), state.StepEffort{Delta: 1})
	assert.Empty(t, effects, "alt+. has no level to go to")
}

// TestReduce_PersistentNotes: the mode's messages show as short notices,
// not as context uah sent.
func TestReduce_PersistentNotes(t *testing.T) {
	s, _ := apply(opened(),
		core.DeveloperMessage{At: t0, ID: "d1", Text: persistent.ModeMessage("KEEP GOING", false)},
		core.DeveloperMessage{At: t0, ID: "d2", Text: persistent.RemovalMessage()},
	)
	n := len(s.Items)
	assert.Equal(t, "persistent mode on: uah sent the model its instructions (0.0 KB)", s.Items[n-2].Text)
	assert.Equal(t, "persistent mode off", s.Items[n-1].Text)
}

// TestConfig_PersistentOnAModelWithTheMode: /config cycles the effort to
// persistent after ultra when the configured model has the mode, and alt+.
// steps from persistent among the ranked levels.
func TestConfig_PersistentOnAModelWithTheMode(t *testing.T) {
	astra := models.Model{
		ID: "gpt-6.3-astra", DefaultEffort: "medium", ReasoningLevels: append(slices.Clone(session.Efforts), "persistent"),
		Persistent: &models.Persistent{Instructions: "KEEP GOING"},
	}
	catalog := models.Catalog{Provider: "openai-codex", Origin: models.OriginLive, Models: []models.Model{astra}}
	values := map[string]state.ConfigValue{
		"model":  {Value: "gpt-6.3-astra", Source: "user file"},
		"effort": {Value: "ultra", Source: "user file"},
	}
	s, _ := apply(opened(), session.SettingsChanged{At: t0, Settings: withModelEffort("gpt-6.3-astra", "ultra")})
	s, _ = apply(s, state.Submit{Text: "/config"}, state.ConfigLoaded{Path: "/cfg.toml", Values: values}, state.ModelsLoaded{Catalog: catalog})
	for _, row := range s.ConfigRows() {
		if row.Label == "Effort" {
			break
		}
		s, _ = apply(s, state.ConfigMove{Delta: 1})
	}
	_, effects := apply(s, state.ConfigChange{Delta: 1})
	assert.Contains(t, effects, state.Effect(state.EffSaveConfig{Key: "effort", Value: "persistent"}))

	on, _ := apply(opened(), state.ModelsLoaded{Catalog: catalog}, session.SettingsChanged{At: t0, Settings: withModelEffort("gpt-6.3-astra", "persistent")})
	_, effects = apply(on, state.StepEffort{Delta: 1})
	assert.Equal(t, []state.Effect{state.EffSetSettings{Settings: withModelEffort("gpt-6.3-astra", "xhigh")}}, effects, "from high, one up")
}
