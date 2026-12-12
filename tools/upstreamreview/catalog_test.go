package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/models"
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
		{"integer overflow", `{"slug":"sol","context_window":9223372036854775808}`, "invalid_selector"},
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

func TestUpstreamIndependentModelAdditions(t *testing.T) {
	for _, test := range []struct {
		name, local, decision string
		code                  int
	}{
		{"same", "400000", "already local", 0},
		{"conflict", "272000", "retain local value pending review", 1},
		{"explicit null", "null", "retain local value pending review", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			f.m.Assets = f.m.Assets[3:]
			f.next[modelFile] = []byte(`{"models":[{"slug":"sol","context_window":10},{"slug":"nova","context_window":400000}]}`)
			write(t, filepath.Join(f.root, "internal/bundled.json"), []byte(`{"models":[{"slug":"nova","context_window":`+test.local+`}]}`))
			e := f.review(t, test.code).Queue[0]
			require.Equal(t, []change{
				{Field: "nova", Base: "absent", Candidate: "added", Local: "bundled", Decision: "review separately with the model generator"},
				{Field: "nova.context_window", Base: missing, Candidate: "400000", Local: test.local, Decision: test.decision},
			}, e.Changes)
			if test.code == 1 {
				require.Equal(t, []issue{{Code: "conflict", Detail: "nova.context_window changed independently"}}, e.Issues)
			} else {
				require.Empty(t, e.Issues)
			}
		})
	}
}

func TestUpstreamServiceTiersCompareBundledFields(t *testing.T) {
	f := newFixture(t)
	f.m.Assets = f.m.Assets[3:]
	f.m.Assets[0].Fields = []string{tiersField}
	f.base[modelFile] = []byte(`{"models":[{"slug":"sol","service_tiers":[{"id":"priority","name":"Fast","description":"old"}]}]}`)
	f.next[modelFile] = []byte(`{"models":[{"slug":"sol","service_tiers":[{"id":"priority","name":"Fast","description":"private text"}]},{"slug":"nova","service_tiers":[{"id":"priority","name":"Fast","description":"private text"}]}]}`)
	write(t, filepath.Join(f.root, "internal/bundled.json"), []byte(`{"models":[{"slug":"nova","service_tiers":[{"id":"priority"}]}]}`))
	e := f.review(t, 0).Queue[0]
	require.Len(t, e.Changes, 2)
	require.Equal(t, "nova", e.Changes[0].Field)
	require.Equal(t, change{Field: "nova.service_tiers", Base: missing, Candidate: `[{"id":"priority"}]`, Local: `[{"id":"priority"}]`, Decision: "already local"}, e.Changes[1])
	require.NotContains(t, string(encode(t, e)), "private text")
}

func TestUpstreamIntegerTokensMatchCatalogDecoder(t *testing.T) {
	for _, field := range []string{"context_window", "max_context_window", "priority"} {
		t.Run(field, func(t *testing.T) {
			model := func(token string) []byte {
				return []byte(`{"models":[{"slug":"sol","` + field + `":` + token + `}]}`)
			}
			a := asset{Fields: []string{field}}
			for _, token := range []string{"10.0", "1e1", "10.0000000000000001", "1e400", `"10"`, "2147483648", "9223372036854775808", "-9223372036854775809", "9007199254740993", "9223372036854775807", "-9223372036854775808", "-0", "0", "10"} {
				t.Run(token, func(t *testing.T) {
					candidate := model(token)
					_, err := models.ParseCodex(candidate)
					var e entry
					require.NoError(t, a.catalog(&e, model("10"), candidate, model("10")))
					if err != nil {
						require.Equal(t, []issue{{Code: "invalid_selector", Detail: "Unexpected value in sol." + field}}, e.Issues)
						return
					}
					require.Empty(t, e.Issues)
					if token == "10" {
						require.Empty(t, e.Changes)
						return
					}
					require.Len(t, e.Changes, 1)
					if token == "-0" {
						token = "0"
					}
					require.Equal(t, token, e.Changes[0].Candidate)
				})
			}
		})
	}
}

func TestUpstreamIndependentModelOmissions(t *testing.T) {
	a := asset{Fields: []string{"context_window", "support_verbosity"}}
	base := []byte(`{"models":[{"slug":"sol","context_window":10,"support_verbosity":true}]}`)
	candidate := []byte(`{"models":[{"slug":"sol","context_window":10,"support_verbosity":true},{"slug":"nova","context_window":20}]}`)
	local := []byte(`{"models":[{"slug":"nova","support_verbosity":false}]}`)
	var e entry
	require.NoError(t, a.catalog(&e, base, candidate, local))
	require.Empty(t, e.Issues)
	require.Len(t, e.Changes, 3)
	require.Equal(t, change{Field: "nova.context_window", Base: missing, Candidate: "20", Local: missing, Decision: "preserve local omission"}, e.Changes[1])
	require.Equal(t, change{Field: "nova.support_verbosity", Base: missing, Candidate: missing, Local: "false", Decision: "retain local value"}, e.Changes[2])
}

func TestUpstreamAmbiguousBundle(t *testing.T) {
	base := []byte(`{"models":[{"slug":"sol","context_window":10}]}`)
	next := []byte(`{"models":[{"slug":"sol","context_window":20}]}`)
	a := asset{Fields: []string{"context_window"}}
	for _, test := range []struct{ name, local string }{
		{"window", `{"models":[{"slug":"sol","context_window":10,"CONTEXT_WINDOW":30}]}`},
		{"root", `{"models":[{"slug":"sol"}],"MODELS":[{"slug":"hidden"}]}`},
		{"slug", `{"models":[{"slug":"sol","ſLUG":"hidden"}]}`},
		{"nested effort", `{"models":[{"slug":"sol","supported_reasoning_levels":[{"effort":"high","EFFORT":"hidden"}]}]}`},
		{"nested tier", `{"models":[{"slug":"sol","service_tiers":[{"Id":"hidden","id":"priority"}]}]}`},
		{"nested budget", `{"models":[{"slug":"sol","model_messages":{"persistent_turn_budget":{"budget_seconds":10,"BUDGET_SECONDS":30}}}]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			local := []byte(test.local)
			if test.name == "window" {
				loaded, err := models.ParseCodex(local)
				require.NoError(t, err)
				require.Equal(t, int64(30), loaded[0].ContextWindow)
				f := newFixture(t)
				f.m.Assets = f.m.Assets[3:]
				f.next[modelFile] = next
				write(t, filepath.Join(f.root, "internal/bundled.json"), local)
				f.pin(t)
				require.Contains(t, f.invoke(t, 2, "--json"), "local: invalid or ambiguous bundled model metadata")
			}
			var e entry
			err := a.catalog(&e, base, next, local)
			require.ErrorContains(t, err, "local:")
			require.NotContains(t, err.Error(), "hidden")
			require.Empty(t, e.Changes)
		})
	}
}

func TestUpstreamSingleBundleAliases(t *testing.T) {
	a := asset{Fields: []string{"context_window", effortField, tiersField}}
	base := []byte(`{"models":[{"slug":"sol","context_window":10,"supported_reasoning_levels":[{"effort":"low"}],"service_tiers":[{"id":"base"}]}]}`)
	next := []byte(`{"models":[{"slug":"sol","context_window":20,"supported_reasoning_levels":[{"effort":"high"}],"service_tiers":[{"id":"fast"}]}]}`)
	local := []byte(`{"MODELS":[{"ſlug":"sol","CONTEXT_WINDOW":30,"contextwindow":10,"context-window":10,"SUPPORTED_REASONING_LEVELS":[{"EFFORT":"medium","Description":"Mid"}],"SERVICE_TIERS":[{"Id":"priority","provider":"hidden"}]}]}`)
	var e entry
	require.NoError(t, a.catalog(&e, base, next, local))
	require.Len(t, e.Issues, 3)
	require.Len(t, e.Changes, 3)
	for i, want := range []string{"30", `[{"description":"Mid","effort":"medium"}]`, `[{"id":"priority"}]`} {
		require.Equal(t, "conflict", e.Issues[i].Code)
		require.Equal(t, want, e.Changes[i].Local)
	}
	require.NotContains(t, string(encode(t, e)), "hidden")
}

func TestUpstreamNewFieldOnSharedModel(t *testing.T) {
	a := asset{Fields: []string{"context_window"}}
	base := []byte(`{"models":[{"slug":"sol"},{"slug":"nova","context_window":10}]}`)
	next := []byte(`{"models":[{"slug":"sol","context_window":20},{"slug":"nova","context_window":10}]}`)
	var e entry
	require.NoError(t, a.catalog(&e, base, next, base))
	require.Empty(t, e.Issues)
	require.Equal(t, []change{{Field: "sol.context_window", Base: missing, Candidate: "20", Local: missing, Decision: "review upstream change"}}, e.Changes)
}
