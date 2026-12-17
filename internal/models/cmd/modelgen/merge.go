package main

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/viktordanov/uah/internal/models"
)

type expectation struct {
	ID        string `json:"id"`
	From      string `json:"from"`
	Window    int64  `json:"window"`
	Updates   bool   `json:"updates"`
	Search    bool   `json:"search,omitempty"`
	Patch     string `json:"patch"`
	Verbosity string `json:"verbosity"`
}

func expected(m models.Model, from string) expectation {
	row := expectation{
		ID: m.ID, From: from, Window: m.ContextWindow,
		Updates: m.EffortUpdates, Patch: m.ApplyPatchTool,
		Search: m.SearchTool != nil && *m.SearchTool,
	}
	if m.SupportsVerbosity {
		row.Verbosity = m.DefaultVerbosity
	}

	return row
}

type metadata struct {
	Provider string         `json:"provider"`
	Models   []models.Model `json:"models"`
}

// combine prefers the approved provider export, then the pinned tag, then
// the previous bundle. The account list can never remove an offline model.
func combine(log io.Writer, tag, export, old []byte) ([]models.Model, []expectation, error) {
	var live metadata
	if err := strict(export, &live); err != nil {
		return nil, nil, fmt.Errorf("metadata-only provider export: %w", err)
	}
	if live.Provider != models.ProviderCodex || len(live.Models) == 0 {
		return nil, nil, errors.New("expected non-empty openai-codex metadata")
	}
	stable, err := models.ParseCodexExport(tag)
	if err != nil {
		return nil, nil, fmt.Errorf("stable: %w", err)
	}
	prior, err := models.ParseCodexExport(old)
	if err != nil {
		return nil, nil, fmt.Errorf("bundle: %w", err)
	}
	// A provider export from before this field was recorded cannot
	// override the stable flag. Match exact IDs only, and keep an
	// explicit provider false.
	search := make(map[string]*bool, len(stable))
	for _, m := range stable {
		search[m.ID] = m.SearchTool
	}
	for i := range live.Models {
		if m := &live.Models[i]; m.SearchTool == nil {
			m.SearchTool = search[m.ID]
		}
	}
	models.SortModels(live.Models)

	return selectModels(log, live.Models, stable, prior)
}

// selectModels records the actual source of the first complete row. A
// login may list only the ID of an existing model.
func selectModels(log io.Writer, provider, stable, prior []models.Model) ([]models.Model, []expectation, error) {
	sources := []struct {
		name string
		list []models.Model
	}{
		{"provider", provider}, {"stable", stable}, {"retained", prior},
	}
	have := make(map[string]bool)
	var out []models.Model
	var fixture []expectation
	for _, src := range sources {
		seen := map[string]bool{}
		for _, m := range src.list {
			if m.ID == "" || strings.TrimSpace(m.ID) != m.ID || seen[m.ID] || m.ContextWindow < 0 {
				return nil, nil, fmt.Errorf("%s: duplicate or invalid metadata for %q", src.name, m.ID)
			}
			seen[m.ID] = true
			if have[m.ID] {
				continue
			}
			if m.ContextWindow == 0 {
				fmt.Fprintf(log, "no %s window: %s\n", src.name, m.ID)
				continue
			}
			have[m.ID] = true
			m.Priority = len(out) + 1
			out = append(out, m)
			fixture = append(fixture, expected(m, src.name))
			fmt.Fprintf(log, "%s %s\n", src.name, m.ID)
		}
	}
	for _, src := range sources {
		for _, m := range src.list {
			if !have[m.ID] {
				return nil, nil, fmt.Errorf("no context window for %s", m.ID)
			}
		}
	}
	changes(log, prior, stable, provider, out, fixture)

	return out, fixture, nil
}

// changes lists facts for human review, never the contents of a prompt.
func changes(log io.Writer, prior, stable, provider, out []models.Model, fixture []expectation) {
	sources := make(map[string]string)
	for _, f := range fixture {
		sources[f.ID] = f.From
	}
	inProvider := make(map[string]bool)
	for _, m := range provider {
		inProvider[m.ID] = true
	}
	inTag := make(map[string]bool)
	for _, m := range stable {
		inTag[m.ID] = true
	}
	old := make(map[string]models.Model)
	for _, m := range prior {
		old[m.ID] = m
		if !inTag[m.ID] {
			fmt.Fprintf(log, "absent from stable: %s (%s)\n", m.ID, sources[m.ID])
		}
		if !inProvider[m.ID] {
			fmt.Fprintf(log, "absent from provider: %s (%s)\n", m.ID, sources[m.ID])
		}
	}
	for _, m := range out {
		was, ok := old[m.ID]
		if !ok {
			fmt.Fprintf(log, "added %s\n", m.ID)
			if m.MinClientVersion != "" {
				fmt.Fprintf(log, "%s minimum client %s\n", m.ID, m.MinClientVersion)
			}
		} else if was.MinClientVersion != m.MinClientVersion {
			fmt.Fprintf(log, "%s minimum client %s -> %s\n", m.ID, was.MinClientVersion, m.MinClientVersion)
		}
		if ok && !maps.Equal(was.ReasoningHelp, m.ReasoningHelp) {
			fmt.Fprintf(log, "%s effort descriptions changed\n", m.ID)
		}
		if !slices.Equal(was.ReasoningLevels, m.ReasoningLevels) || was.DefaultEffort != m.DefaultEffort {
			fmt.Fprintf(log, "%s efforts %v (%s) -> %v (%s)\n", m.ID, was.ReasoningLevels, was.DefaultEffort, m.ReasoningLevels, m.DefaultEffort)
		}
		if was.ApplyPatchTool != m.ApplyPatchTool || !reflect.DeepEqual(was.Persistent, m.Persistent) {
			fmt.Fprintf(log, "review %s tool or persistent-mode policy\n", m.ID)
		}
	}
}

// schemaDiff compares even fields ignored by the runtime, including
// fields inside nested objects and arrays. Only the names are printed.
func schemaDiff(log io.Writer, tag []byte, fields []string) bool {
	var root any
	if err := jsonv2.Unmarshal(tag, &root); err != nil {
		return true
	}
	got := map[string]bool{}
	paths(root, "", got)
	changed := false
	for _, k := range slices.Sorted(maps.Keys(got)) {
		if !slices.Contains(fields, k) {
			fmt.Fprintln(log, "unknown field", k)
			changed = true
		}
	}
	for _, k := range fields {
		if !got[k] {
			fmt.Fprintln(log, "removed field", k)
			changed = true
		}
	}

	return changed
}

func paths(x any, prefix string, out map[string]bool) {
	switch v := x.(type) {
	case map[string]any:
		for k, child := range v {
			out[prefix+k] = true
			paths(child, prefix+k+".", out)
		}
	case []any:
		for _, child := range v {
			paths(child, prefix, out)
		}
	}
}
