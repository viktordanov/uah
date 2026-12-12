package main

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Only review metadata uah already consumes. Never dump a provider export,
// instructions or opaque model fields into a catalog diff.
func checkFields(fields []string) error {
	if len(fields) == 0 {
		return errors.New("select at least one catalog field")
	}
	seen := map[string]bool{}
	for _, field := range fields {
		if seen[field] {
			return fmt.Errorf("duplicate field %q", field)
		}
		switch field {
		case "context_window", "max_context_window", "default_reasoning_level", effortField,
			"minimal_client_version", "supports_reasoning_effort_updates", tiersField, "support_verbosity",
			"default_verbosity", "apply_patch_tool_type", "visibility", "display_name", "priority", plansField:
			seen[field] = true
		default:
			return fmt.Errorf("unapproved catalog selector %q", field)
		}
	}

	return nil
}

type object = map[string]any

type catalog struct {
	models map[string]object
	fields map[string]bool // union across slugs, to allow optional metadata
}

// Keep an unknown key distinct from a nested path or a new output row.
func fieldName(name string) string {
	if !identifier.MatchString(name) || strings.Contains(name, ".") {
		return strconv.QuoteToASCII(name)
	}

	return name
}

func parseCatalog(b []byte) (catalog, error) {
	c := catalog{models: map[string]object{}, fields: map[string]bool{}}
	var root object
	if err := jsonv2.Unmarshal(b, &root); err != nil {
		return c, fmt.Errorf("decode catalog: %w", err)
	}
	for k := range root {
		c.fields[fieldName(k)] = true
	}
	models, ok := root["models"].([]any)
	if !ok || len(models) == 0 {
		return c, errors.New("expected a nonempty models array")
	}
	for _, v := range models {
		m, _ := v.(object)
		slug, _ := m["slug"].(string)
		if !identifier.MatchString(slug) || c.models[slug] != nil {
			return c, fmt.Errorf("invalid or duplicate model slug %q", slug)
		}
		c.models[slug] = m
		c.noteFields(m)
	}

	return c, nil
}

func (c catalog) noteFields(m object) {
	for k, v := range m {
		prefix := "models[]." + fieldName(k)
		c.fields[prefix] = true
		switch k {
		case "model_messages":
			messages, _ := v.(object)
			for name := range messages {
				c.fields[prefix+"."+fieldName(name)] = true
			}
		case effortField, tiersField:
			list, _ := v.([]any)
			for _, x := range list {
				entry, _ := x.(object)
				for name := range entry {
					c.fields[prefix+"[]."+fieldName(name)] = true
				}
			}
		}
	}
}

func template(data []byte, slug string) ([]byte, error) {
	c, err := parseCatalog(data)
	if err != nil {
		return nil, err
	}
	messages, _ := c.models[slug]["model_messages"].(object)
	text, _ := messages["instructions_template"].(string)
	if strings.TrimSpace(text) == "" || strings.ContainsRune(text, 0) {
		return nil, fmt.Errorf("missing instructions_template for %s", slug)
	}

	return []byte(text), nil
}

func (a asset) catalog(e *entry, base, candidate, local []byte) error {
	before, err := parseCatalog(base)
	if err != nil {
		return fmt.Errorf("base: %w", err)
	}
	after, err := parseCatalog(candidate)
	if err != nil {
		return fmt.Errorf("candidate: %w", err)
	}
	here, err := parseCatalog(local)
	if err != nil {
		return fmt.Errorf("local: %w", err)
	}
	e.Selector = "models[].{" + strings.Join(a.Fields, ",") + "}"
	for _, name := range slices.Sorted(maps.Keys(after.fields)) {
		if !before.fields[name] {
			e.block("unknown_field", name)
		}
	}
	for _, key := range a.Fields {
		if !before.fields["models[]."+key] || !after.fields["models[]."+key] {
			e.block("missing_selector", "models[]."+key)
		}
	}
	for _, slug := range slices.Sorted(maps.Keys(before.models)) {
		a.compareModel(e, slug, before.models[slug], after.models[slug], here.models[slug])
	}
	for _, slug := range slices.Sorted(maps.Keys(after.models)) {
		if before.models[slug] == nil {
			for _, k := range a.Fields {
				if value(after.models[slug], k) == invalid || value(here.models[slug], k) == invalid {
					e.block("invalid_selector", "Unexpected value in "+slug+"."+k)
				}
			}
			state := "absent"
			if here.models[slug] != nil {
				state = "bundled"
			}
			e.changed(change{Field: slug, Base: "absent", Candidate: "added", Local: state, Decision: "review separately with the model generator"})
		}
	}
	var extra []string
	for slug := range here.models {
		if after.models[slug] == nil {
			extra = append(extra, slug)
		}
	}
	slices.Sort(extra)
	e.Reapply = "Keep the approved catalog and default model"
	if len(extra) > 0 {
		e.Reapply += ". Preserve " + strings.Join(extra, ", ")
	}

	return nil
}

const (
	effortField = "supported_reasoning_levels"
	plansField  = "available_in_plans"
	tiersField  = "service_tiers"
	missing     = "<missing>"
	invalid     = "<invalid>"
)

// Only expose the selected metadata. New nested keys are reported by name
// through noteFields, never serialized along with their unapproved values.
func projectList(field string, value any) ([]any, bool) {
	list, ok := value.([]any)
	if !ok {
		return nil, false
	}
	out := make([]any, 0, len(list))
	for _, v := range list {
		if field == plansField {
			s, ok := v.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)

			continue
		}
		item, ok := v.(object)
		if !ok {
			return nil, false
		}
		allowed := []string{"effort", "description"}
		if field == tiersField {
			allowed = []string{"id", "name", "description"}
		}
		projected := object{}
		for _, k := range allowed {
			if x, present := item[k]; present {
				if _, ok := x.(string); !ok {
					return nil, false
				}
				projected[k] = x
			}
		}
		if projected[allowed[0]] == nil {
			return nil, false
		}
		out = append(out, projected)
	}

	return out, true
}

func project(key string, v any) (any, bool) {
	if v == nil {
		return nil, true
	}
	switch key {
	case effortField, tiersField, plansField:
		return projectList(key, v)
	case "context_window", "max_context_window", "priority":
		n, ok := v.(float64)

		return n, ok && n == math.Trunc(n) && math.Abs(n) < 1<<53
	case "supports_reasoning_effort_updates", "support_verbosity":
		b, ok := v.(bool)

		return b, ok
	default:
		s, ok := v.(string)

		return s, ok
	}
}

// Compare JSON values, preserving absent vs null. The encoder normalizes
// object-key order. Array order matters for efforts and tiers.
func value(m object, key string) string {
	v, ok := m[key]
	if !ok {
		return missing
	}
	safe, ok := project(key, v)
	if !ok {
		return invalid
	}
	data, err := json.Marshal(safe)
	if err != nil {
		return invalid
	}

	return string(data)
}

func (a asset) compareModel(e *entry, slug string, base, candidate, local object) {
	if candidate == nil {
		e.block("removed_model", slug+" disappeared from the candidate")

		return
	}
	for _, k := range a.Fields {
		old, now, here := value(base, k), value(candidate, k), value(local, k)
		if old == invalid || now == invalid || here == invalid {
			e.block("invalid_selector", "Unexpected value in "+slug+"."+k)

			continue
		}
		if old == now {
			continue
		}
		c := change{Field: slug + "." + k, Base: old, Candidate: now, Local: here}
		switch {
		case now == missing:
			e.block("missing_selector", c.Field)
			c.Decision = "retain local value"
		case now == here:
			c.Decision = "already local"
		case local == nil || here == missing:
			c.Decision = "preserve local omission"
		case here == old:
			c.Decision = "review upstream change"
		default:
			e.block("conflict", c.Field+" changed independently")
			c.Decision = "retain local value pending review"
		}
		e.changed(c)
	}
}
