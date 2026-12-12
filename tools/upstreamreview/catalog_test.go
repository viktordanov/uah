package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpstreamCatalogDecisions(t *testing.T) {
	f := newFixture(t)
	f.m.Assets = f.m.Assets[3:]
	f.base[modelFile] = []byte(`{"models":[
		{"slug":"conflict","context_window":10},
		{"slug":"local","context_window":10},
		{"slug":"omitted","context_window":10},
		{"slug":"review","context_window":10},
		{"slug":"unchanged","context_window":10}
	]}`)
	f.next[modelFile] = []byte(`{"models":[
		{"slug":"review","context_window":20},
		{"slug":"omitted","context_window":20},
		{"slug":"new","context_window":20},
		{"context_window":10,"slug":"unchanged"},
		{"slug":"local","context_window":20},
		{"slug":"conflict","context_window":20}
	]}`)
	write(t, filepath.Join(f.root, "internal/bundled.json"), []byte(`{"models":[
		{"slug":"local-only","context_window":30},
		{"slug":"review","context_window":10},
		{"slug":"local","context_window":20},
		{"slug":"conflict","context_window":30}
	]}`))
	e := f.review(t, 1).Queue[0]
	require.Equal(t, []issue{{Code: "conflict", Detail: "conflict.context_window changed independently"}}, e.Issues)
	require.Contains(t, e.Reapply, "Preserve local-only")
	require.Equal(t, []change{
		{Field: "conflict.context_window", Base: "10", Candidate: "20", Local: "30", Decision: "retain local value pending review"},
		{Field: "local.context_window", Base: "10", Candidate: "20", Local: "20", Decision: "already local"},
		{Field: "omitted.context_window", Base: "10", Candidate: "20", Local: missing, Decision: "preserve local omission"},
		{Field: "review.context_window", Base: "10", Candidate: "20", Local: "10", Decision: "review upstream change"},
		{Field: "new", Base: "absent", Candidate: "added", Local: "absent", Decision: "review separately with the model generator"},
	}, e.Changes)
}

func TestUpstreamCatalogShape(t *testing.T) {
	for _, tc := range []struct {
		name, candidate, issue string
	}{
		{"removed model", `{"slug":"other","context_window":10}`, "removed_model"},
		{"removed field", `{"slug":"sol"}`, "missing_selector"},
		{"wrong type", `{"slug":"sol","context_window":{"value":"hidden"}}`, "invalid_selector"},
		{"unsafe integer", `{"slug":"sol","context_window":9007199254740993}`, "invalid_selector"},
		{"extra field", `{"slug":"sol","context_window":20,"extra":"hidden"}`, "unknown_field"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.m.Assets = f.m.Assets[3:]
			f.next[modelFile] = []byte(`{"models":[` + tc.candidate + `]}`)
			e := f.review(t, 1).Queue[0]
			require.Equal(t, tc.issue, e.Issues[0].Code)
			require.NotContains(t, string(encode(t, e)), "hidden")
		})
	}
}

func TestUpstreamUnknownNestedFields(t *testing.T) {
	f := newFixture(t)
	f.m.Assets = f.m.Assets[3:]
	f.m.Assets[0].Fields = []string{effortField, tiersField}
	f.base[modelFile] = []byte(`{"models":[{"slug":"sol","supported_reasoning_levels":[{"effort":"high","description":"High"}],"service_tiers":[{"id":"fast"}]}]}`)
	f.next[modelFile] = []byte(`{"newRoot":"hidden","models":[{"slug":"sol",
		"supported_reasoning_levels":[{"description":"High","effort":"high","budget":"hidden"}],
		"model_messages":{"apps":"hidden"},"service_tiers":[{"id":"faster","provider":"hidden"}]}]}`)
	e := f.review(t, 1).Queue[0]
	require.Equal(t, []issue{
		{Code: "unknown_field", Detail: "models[].model_messages"},
		{Code: "unknown_field", Detail: "models[].model_messages.apps"},
		{Code: "unknown_field", Detail: "models[].service_tiers[].provider"},
		{Code: "unknown_field", Detail: "models[].supported_reasoning_levels[].budget"},
		{Code: "unknown_field", Detail: "newRoot"},
	}, e.Issues)
	require.Len(t, e.Changes, 1)
	require.Equal(t, `[{"id":"faster"}]`, e.Changes[0].Candidate)
	require.NotContains(t, string(encode(t, e)), "hidden")
}

func TestUpstreamUnknownKeysCannotImpersonateSelectors(t *testing.T) {
	f := newFixture(t)
	f.m.Assets = f.m.Assets[3:]
	f.next[modelFile] = []byte(`{"models[].context_window":"hidden","models":[{"slug":"sol","extra\nrow":"hidden"}]}`)
	e := f.review(t, 1).Queue[0]
	require.Contains(t, e.Issues, issue{Code: "missing_selector", Detail: "models[].context_window"})
	require.Contains(t, e.Issues, issue{Code: "unknown_field", Detail: `"models[].context_window"`})
	require.NotContains(t, f.invoke(t, 1), "extra\nrow")
}

func TestUpstreamRejectsDuplicateSlugsAndKeys(t *testing.T) {
	for _, s := range []string{
		`{"models":[{"slug":"a"},{"slug":"a"}]}`,
		`{"models":[{"slug":"a","slug":"b"}]}`,
		`{"models":[]}`,
		`{"models":[{"slug":"escaped\nrow"}]}`,
	} {
		f := newFixture(t)
		f.next[modelFile] = []byte(s)
		f.pin(t)
		require.Contains(t, f.invoke(t, 2), "candidate")
	}
}

func TestUpstreamPlainOutput(t *testing.T) {
	f := newFixture(t)
	f.next[shellFile] = append(f.next[shellFile], []byte("// \x1b[31mred\u202e\n")...)
	f.pin(t)
	raw := f.invoke(t, 0, "--details")
	require.NotContains(t, raw, "\x1b")
	require.NotContains(t, raw, "\u202e")
	require.Contains(t, raw, "red")
	require.Less(t, len([]rune(brief(strings.Repeat("ü", 150)))), 120)
}

func TestUpstreamNewModelInvalidField(t *testing.T) {
	f := newFixture(t)
	f.m.Assets = f.m.Assets[3:]
	f.next[modelFile] = []byte(`{"models":[{"slug":"sol","context_window":10},{"slug":"nova","context_window":{"private":"hidden"}}]}`)
	e := f.review(t, 1).Queue[0]
	require.Contains(t, e.Issues, issue{Code: "invalid_selector", Detail: "Unexpected value in nova.context_window"})
	require.NotContains(t, string(encode(t, e)), "hidden")
}
