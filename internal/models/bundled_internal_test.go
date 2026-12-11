package models

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// refreshEnv names a models cache file (<state-dir>/models/openai-codex.json)
// to merge into bundled.json; see the README's "Refresh the bundled catalog".
const refreshEnv = "UAH_REFRESH_BUNDLED"

// TestRefreshBundled rewrites bundled.json from a cached provider list when
// UAH_REFRESH_BUNDLED names one, and is skipped otherwise. Each cached model
// replaces the bundled entry with its ID or is added, with the cached
// priority; a bundled model the list lacks is kept, after the cached ones.
// Only model metadata is written: not the cache's identity, ETag, or time.
func TestRefreshBundled(t *testing.T) {
	path := os.Getenv(refreshEnv)
	if path == "" {
		t.Skip("set " + refreshEnv + " to a models cache file to refresh bundled.json")
	}
	data, err := os.ReadFile(path) //nolint:gosec // the developer names the file
	require.NoError(t, err)
	var e entry
	require.NoError(t, json.Unmarshal(data, &e))
	require.Equal(t, cacheVersion, e.Version, "a cache file of this uah version")
	require.Equal(t, ProviderCodex, e.Provider, "the bundled catalog is Codex's")
	require.NotEmpty(t, e.Models)

	out, err := encodeBundled(mergeBundled(bundledOnce(), e.Models))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile("bundled.json", out, 0o600))
	t.Logf("bundled.json now holds %d models from %s, fetched %s", len(e.Models), path, e.FetchedAt.Format("2006-01-02"))
}

// mergeBundled is the cached list, then the bundled models it lacks, in
// their order, with priorities after the cached ones.
func mergeBundled(bundled, cached []Model) []Model {
	out := slices.Clone(cached)
	last := 0
	for _, m := range cached {
		last = max(last, m.Priority)
	}
	for _, m := range bundled {
		if slices.ContainsFunc(cached, func(c Model) bool { return c.ID == m.ID }) {
			continue
		}
		last++
		m.Priority = last
		out = append(out, m)
	}
	sortModels(out)

	return out
}

// bundledLevel, bundledTier, and bundledModel are the fields of Codex's
// ModelInfo that codexModel reads, for writing bundled.json.
type bundledLevel struct {
	Effort      string `json:"effort"`
	Description string `json:"description,omitempty"`
}

type bundledTier struct {
	ID string `json:"id"`
}

type bundledModel struct {
	Slug               string           `json:"slug"`
	DisplayName        string           `json:"display_name,omitempty"`
	Description        string           `json:"description,omitempty"`
	Visibility         string           `json:"visibility"`
	Priority           int              `json:"priority,omitempty"`
	ContextWindow      int64            `json:"context_window,omitempty"`
	MaxContextWindow   int64            `json:"max_context_window,omitempty"`
	DefaultReasoning   string           `json:"default_reasoning_level,omitempty"`
	SupportedLevels    []bundledLevel   `json:"supported_reasoning_levels,omitempty"`
	ServiceTiers       []bundledTier    `json:"service_tiers,omitempty"`
	DefaultServiceTier string           `json:"default_service_tier,omitempty"`
	AvailableInPlans   []string         `json:"available_in_plans,omitempty"`
	MinClientVersion   string           `json:"minimal_client_version,omitempty"`
	ApplyPatchToolType string           `json:"apply_patch_tool_type,omitempty"`
	SupportVerbosity   bool             `json:"support_verbosity,omitempty"`
	DefaultVerbosity   string           `json:"default_verbosity,omitempty"`
	EffortUpdates      bool             `json:"supports_reasoning_effort_updates,omitempty"`
	ModelMessages      *bundledMessages `json:"model_messages,omitempty"`
}

// bundledMessages are the model_messages fields codexModel reads.
type bundledMessages struct {
	PersistentInstructions string            `json:"persistent_instructions,omitempty"`
	PersistentTurnBudget   *PersistentBudget `json:"persistent_turn_budget,omitempty"`
}

// codexShape is codexModel.model in reverse.
func codexShape(m Model) bundledModel {
	b := bundledModel{
		Slug: m.ID, DisplayName: m.DisplayName, Description: m.Description, Visibility: "list",
		Priority: m.Priority, ContextWindow: m.ContextWindow, MaxContextWindow: m.MaxContextWindow,
		DefaultReasoning: m.DefaultEffort, DefaultServiceTier: m.DefaultServiceTier,
		AvailableInPlans: m.Plans, MinClientVersion: m.MinClientVersion, ApplyPatchToolType: m.ApplyPatchTool,
		SupportVerbosity: m.SupportsVerbosity, DefaultVerbosity: m.DefaultVerbosity, EffortUpdates: m.EffortUpdates,
	}
	if m.Hidden {
		b.Visibility = "hide"
	}
	for _, l := range m.ReasoningLevels {
		b.SupportedLevels = append(b.SupportedLevels, bundledLevel{Effort: l, Description: m.ReasoningHelp[l]})
	}
	for _, t := range m.ServiceTiers {
		b.ServiceTiers = append(b.ServiceTiers, bundledTier{ID: t})
	}
	if p := m.Persistent; p != nil {
		b.ModelMessages = &bundledMessages{PersistentInstructions: p.Instructions, PersistentTurnBudget: p.Budget}
	}

	return b
}

// encodeBundled writes models as Codex's ModelsResponse.
func encodeBundled(models []Model) ([]byte, error) {
	resp := struct {
		Models []bundledModel `json:"models"`
	}{}
	for _, m := range models {
		resp.Models = append(resp.Models, codexShape(m))
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(resp); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// TestEncodeBundled_RoundTrips: the refresh writes what the parser reads
// back unchanged, so a refreshed file keeps every field uah uses.
func TestEncodeBundled_RoundTrips(t *testing.T) {
	data, err := encodeBundled(bundledOnce())
	require.NoError(t, err)
	got, err := parseCodex(data)
	require.NoError(t, err)
	require.Equal(t, bundledOnce(), got)
}

// TestMergeBundled_KeepsModelsTheListLacks: a cached model replaces its
// bundled entry, and a bundled one the list lacks follows the list.
func TestMergeBundled_KeepsModelsTheListLacks(t *testing.T) {
	bundled := []Model{{ID: "old", Priority: 1}, {ID: "both", Priority: 2, Description: "stale"}}
	cached := []Model{{ID: "new", Priority: 1}, {ID: "both", Priority: 2, Description: "live"}}
	got := mergeBundled(bundled, cached)
	require.Equal(t, []Model{{ID: "new", Priority: 1}, {ID: "both", Priority: 2, Description: "live"}, {ID: "old", Priority: 3}}, got)
}
