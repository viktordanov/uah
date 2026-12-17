package main

import (
	"bytes"
	"encoding/json"

	"github.com/viktordanov/uah/internal/models"
)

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
	SearchTool         *bool            `json:"supports_search_tool,omitempty"`
	ModelMessages      *bundledMessages `json:"model_messages,omitempty"`
}

// bundledMessages are the model_messages fields codexModel reads.
type bundledMessages struct {
	PersistentInstructions string                   `json:"persistent_instructions,omitempty"`
	PersistentTurnBudget   *models.PersistentBudget `json:"persistent_turn_budget,omitempty"`
}

// codexShape is codexModel.model in reverse.
func codexShape(m models.Model) bundledModel {
	b := bundledModel{
		Slug: m.ID, DisplayName: m.DisplayName, Description: m.Description, Visibility: "list",
		Priority: m.Priority, ContextWindow: m.ContextWindow, MaxContextWindow: m.MaxContextWindow,
		DefaultReasoning: m.DefaultEffort, DefaultServiceTier: m.DefaultServiceTier,
		AvailableInPlans: m.Plans, MinClientVersion: m.MinClientVersion, ApplyPatchToolType: m.ApplyPatchTool,
		SupportVerbosity: m.SupportsVerbosity, DefaultVerbosity: m.DefaultVerbosity, EffortUpdates: m.EffortUpdates,
		SearchTool: m.SearchTool,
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
func encodeBundled(list []models.Model) ([]byte, error) {
	resp := struct {
		Models []bundledModel `json:"models"`
	}{}
	for _, m := range list {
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
