package main

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/viktordanov/uah/internal/models"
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
			"minimal_client_version", "supports_reasoning_effort_updates", "supports_search_tool", tiersField, "support_verbosity",
			"default_verbosity", "apply_patch_tool_type", "visibility", "display_name", priorityField, plansField:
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

// Preserve JSON numbers until we know the destination field. Decoding
// them as float64 would lose precision and turn 1e1 or 10.0 into 10.
func rawNumbers(dec *jsontext.Decoder, dst *any) error {
	if dec.PeekKind() == '0' {
		*dst = jsontext.Value(nil)
	}

	return errors.ErrUnsupported // use the strict decoder with this concrete type
}

// Runtime decoding accepts case variants of the tagged names, but
// distinguishes underscores and hyphens. Check every typed field for
// duplicate spellings before projecting single aliases into the map.
// Keep the original JSON values to distinguish omission, null and zero.
func canonicalBundle(data []byte, root object, fields []string) error {
	if _, err := models.ParseCodexExport(data); err != nil {
		// A decoder error could include unapproved model content.
		return errors.New("invalid or ambiguous bundled model metadata")
	}
	canonicalKeys(root, "models")
	rows, _ := root["models"].([]any)
	for _, row := range rows {
		m, _ := row.(object)
		canonicalKeys(m, "slug")
		canonicalKeys(m, fields...)
		for _, field := range []string{effortField, tiersField} {
			list, _ := m[field].([]any)
			for _, el := range list {
				entry, _ := el.(object)
				canonicalKeys(entry, listKeys(field)...)
			}
		}
	}

	return nil
}

func canonicalKeys(m object, keys ...string) {
	for _, key := range keys {
		if _, ok := m[key]; ok {
			continue
		}
		for alias, v := range m {
			if strings.EqualFold(alias, key) {
				m[key] = v
				delete(m, alias)
				break
			}
		}
	}
}

// Upstream selectors are exact. Only the local bundle uses runtime aliases.
func parseCatalog(b []byte, bundledFields []string) (catalog, error) {
	c := catalog{models: map[string]object{}, fields: map[string]bool{}}
	var root object
	if err := jsonv2.Unmarshal(b, &root, jsonv2.WithUnmarshalers(jsonv2.UnmarshalFromFunc(rawNumbers))); err != nil {
		return c, fmt.Errorf("decode catalog: %w", err)
	}
	if bundledFields != nil {
		if err := canonicalBundle(b, root, bundledFields); err != nil {
			return c, err
		}
	}
	for k := range root {
		c.fields[fieldName(k)] = true
	}
	rows, ok := root["models"].([]any)
	if !ok || len(rows) == 0 {
		return c, errors.New("expected a nonempty models array")
	}
	for _, v := range rows {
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
	c, err := parseCatalog(data, nil)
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
	before, err := parseCatalog(base, nil)
	if err != nil {
		return fmt.Errorf("base: %w", err)
	}
	after, err := parseCatalog(candidate, nil)
	if err != nil {
		return fmt.Errorf("candidate: %w", err)
	}
	here, err := parseCatalog(local, a.Fields)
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
		if before.models[slug] != nil {
			continue
		}
		state := "absent"
		if here.models[slug] != nil {
			state = "bundled"
		}
		e.changed(change{Field: slug, Base: "absent", Candidate: "added", Local: state, Decision: "review separately with the model generator"})
		a.compareModel(e, slug, nil, after.models[slug], here.models[slug])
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
	effortField   = "supported_reasoning_levels"
	plansField    = "available_in_plans"
	priorityField = "priority"
	tiersField    = "service_tiers"
	missing       = "<missing>"
	invalid       = "<invalid>"
)

func listKeys(field string) []string {
	if field == tiersField {
		return []string{"id"} // the only field in the bundled service tier
	}

	return []string{"effort", "description"}
}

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
		allowed := listKeys(field)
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
	case "context_window", "max_context_window", priorityField:
		raw, ok := v.(jsontext.Value)
		if !ok {
			return nil, false
		}
		// Match codexModel's int64 windows and native int priority.
		bits := 64
		if key == priorityField {
			bits = strconv.IntSize
		}
		n, err := strconv.ParseInt(string(raw), 10, bits)

		return n, err == nil
	case "supports_reasoning_effort_updates", "supports_search_tool", "support_verbosity":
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
		// A new upstream-only row needs validation and one addition
		// notice. An independently bundled row needs a field comparison.
		if base == nil && local == nil {
			continue
		}
		if old == now && (base != nil || here == missing) {
			continue
		}
		e.compareField(change{Field: slug + "." + k, Base: old, Candidate: now, Local: here}, base != nil && local != nil)
	}
}

func (e *entry) compareField(c change, sharedModel bool) {
	switch {
	case c.Candidate == missing:
		if c.Base != missing {
			e.block("missing_selector", c.Field)
		}
		c.Decision = "retain local value"
	case c.Candidate == c.Local:
		c.Decision = "already local"
	case sharedModel && c.Local == c.Base:
		c.Decision = "review upstream change"
	case c.Local == missing:
		c.Decision = "preserve local omission"
	default:
		e.block("conflict", c.Field+" changed independently")
		c.Decision = "retain local value pending review"
	}
	e.changed(c)
}
