package models_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/models/modelstest"
)

func TestProfileFor_MatchesTheFamily(t *testing.T) {
	for model, family := range map[string]string{
		"gpt-6.2-astra":            "gpt-6.2",
		"gpt-6.2-astra-2026-11-01": "gpt-6.2", // a dated ID
		"openai/gpt-6.2-astra":     "gpt-6.2", // one simple namespace
		"gpt-6.3-astra":            "gpt-6.3",
		"gpt-6.1-sol":              "gpt-6.1-",
		"gpt-6-astra":              "gpt-6-",
		"gpt-6-sol":                "gpt-6-",
		"gpt-6-luna":               "gpt-6-",
		"gpt-5.6-sol":              "gpt-5.6",
		"gpt-5.6-terra":            "gpt-5.6",
		"gpt-5.5":                  "gpt-5",
		"gpt-5.1-codex-max":        "gpt-5",
		"gpt-5":                    "gpt-5",
		// Newer OpenAI models are treated as the newest measured one.
		"gpt-6.4-astra":            "gpt-",
		"gpt-6.10-sol":             "gpt-",
		"gpt-7-sol":                "gpt-",
		"GPT-6.2-Astra":            "gpt-6.2", // case is ignored
		"gpt-daybreak-blue-latest": "gpt-daybreak",
		"gpt-daybreak-red-latest":  "gpt-daybreak",
		// Older and open-weight GPT models are not the "gpt-" fallback.
		"gpt-4o":              "gpt-4",
		"gpt-4.1-mini":        "gpt-4",
		"gpt-oss:20b":         "gpt-oss",
		"openai/gpt-oss-120b": "gpt-oss",
		// Models that no row names get the default.
		"codex-auto-review":             "",
		"anthropic/claude-opus-5-5":     "",
		"qwen3-coder:480b":              "",
		"":                              "",
		"accounts/fireworks/models/gpt": "", // two namespaces are not stripped
	} {
		assert.Equal(t, family, models.ProfileFor(model).Family, model)
	}
}

func TestProfileFor_SaysWhereEditsInPlaceLoseReasoning(t *testing.T) {
	// E1: on gpt-6.2 an edit in place drops the later reasoning; the
	// models before it are not known to.
	assert.False(t, models.ProfileFor("gpt-6.2-astra").EditsInPlace)
	assert.False(t, models.ProfileFor("gpt-6.3-astra").EditsInPlace, "a later model is treated as gpt-6.2")
	assert.True(t, models.ProfileFor("gpt-6.1-sol").EditsInPlace)
	assert.True(t, models.ProfileFor("gpt-6-astra").EditsInPlace)
	assert.True(t, models.ProfileFor("some-local-model").EditsInPlace, "the default keeps today's behavior")

	// Q4: before GPT-5.6 the server drops earlier turns' reasoning.
	assert.False(t, models.ProfileFor("gpt-5.5").ReplaysReasoning)
	assert.True(t, models.ProfileFor("gpt-5.6-sol").ReplaysReasoning)
	assert.True(t, models.ProfileFor("gpt-6.2-astra").ReplaysReasoning)
}

// The B1 and B3 fixes (fix/compaction-bugs) answered these from the model
// ID before the profile: deletes only and 32 bytes a reasoning token from
// gpt-6.2 on, else edits in place and Codex's estimate. The profile gives
// the same answers, so their functions can read it.
func TestProfileFor_AnswersAsTheCompactionSeamsDid(t *testing.T) {
	for _, model := range []string{"gpt-6.2-astra", "openai/gpt-6.2-astra", "GPT-6.2-astra", "gpt-6.3-astra", "gpt-6.10-sol", "gpt-7-sol"} {
		p := models.ProfileFor(model)
		assert.False(t, p.EditsInPlace, model)
		assert.InDelta(t, 32.0, p.ReasoningBytesPerToken, 0, model)
	}
	for _, model := range []string{"", "gpt-6-astra", "gpt-6.1-sol", "gpt-5.6-sol", "gpt-5.5", "gpt-4o", "gpt-oss:20b", "gpt-daybreak-red-latest", "codex-auto-review", "claude-opus-5-5"} {
		p := models.ProfileFor(model)
		assert.True(t, p.EditsInPlace, model)
		assert.Zero(t, p.ReasoningBytesPerToken, model)
	}
}

func TestProfileFor_UnknownModelGetsTheDocumentedDefault(t *testing.T) {
	p := models.ProfileFor("some-local-model")
	assert.Equal(t, models.DefaultProfile(), p)
	assert.Equal(t, models.Profile{BytesPerToken: 4, EditsInPlace: true, ReplaysReasoning: true}, p)
	assert.Zero(t, p.Window, "ProfileFor has no catalog")
}

func TestProfiles_TableIsWellFormed(t *testing.T) {
	rows := models.Profiles()
	seen := map[string]bool{}
	defaults := 0
	for i, p := range rows {
		assert.False(t, seen[p.Family], "family %q has two rows", p.Family)
		seen[p.Family] = true
		if p.Family == "" {
			defaults++
		}
		if i > 0 {
			assert.Less(t, rows[i-1].Family, p.Family, "rows are sorted by family")
		}
		assert.Positive(t, p.BytesPerToken, p.Family)
		assert.GreaterOrEqual(t, p.ReasoningBytesPerToken, 0.0, "%q: 0 is Codex's estimate", p.Family)
		assert.Zero(t, p.Window, "%q: the window comes from the catalog, not the table", p.Family)
	}
	assert.Equal(t, 1, defaults, "one default row")
}

func TestProfiles_EveryBundledModelHasAProfile(t *testing.T) {
	for _, m := range models.Bundled(models.ProviderCodex).Models {
		p := models.BundledProfile(m.ID)
		assert.True(t, p.WindowKnown, m.ID)
		assert.Equal(t, m.ContextWindow, p.Window, m.ID)
		if strings.HasPrefix(m.ID, "gpt-") {
			assert.NotEmpty(t, p.Family, "%s: an OpenAI model gets an OpenAI row", m.ID)
		}
	}
}

func TestProfile_WindowComesFromTheCatalog(t *testing.T) {
	m := modelstest.Manager(t, models.ProviderCodex, modelstest.Source{Models: []models.Model{{ID: "gpt-6.2-astra", ContextWindow: 400_000}}})
	m.Catalog(t.Context(), models.ProviderCodex, models.Online)

	p := m.Profile("gpt-6.2-astra")
	assert.Equal(t, "gpt-6.2", p.Family)
	assert.Equal(t, int64(400_000), p.Window)
	assert.True(t, p.WindowKnown)

	unknown := models.BundledProfile("some-local-model")
	assert.Equal(t, int64(models.DefaultWindow), unknown.Window)
	assert.False(t, unknown.WindowKnown)
}

func TestProfile_TokensForBytes(t *testing.T) {
	p := models.DefaultProfile()
	require.Equal(t, int64(4), p.BytesPerToken)
	for n, want := range map[int64]int64{-1: 0, 0: 0, 1: 1, 4: 1, 5: 2, 400: 100} {
		assert.Equal(t, want, p.TokensForBytes(n), n)
	}
}
