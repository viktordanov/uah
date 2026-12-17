package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah/internal/models"
)

const (
	stableList = `{"models":[{"slug":"shared","priority":1,"context_window":100,"supported_reasoning_levels":[{"effort":"low"}]},{"slug":"stable","priority":2,"context_window":300}]}`
	exportList = `{"provider":"openai-codex","models":[{"id":"shared","priority":2,"context_window":200,"reasoning_levels":["low","high"],"default_effort":"high"},{"id":"new","priority":1,"context_window":400}]}`
	priorList  = `{"models":[{"slug":"older","priority":1,"context_window":50},{"slug":"shared","priority":2,"context_window":100,"supported_reasoning_levels":[{"effort":"low"}]}]}`
)

func pinned(t *testing.T, export string) policy {
	t.Helper()
	var root any
	require.NoError(t, json.Unmarshal([]byte(stableList), &root))
	fields := map[string]bool{}
	paths(root, "", fields)

	retained, err := json.Marshal([]models.Model{{ID: "older", Priority: 4, ContextWindow: 50}})
	require.NoError(t, err)

	return policy{
		RetainedHash: fmt.Sprintf("%x", sha256.Sum256(retained)),
		Tag:          "rust-v0.999.10", Commit: strings.Repeat("a", 40), Date: "2026-12-12",
		StableHash:   fmt.Sprintf("%x", sha256.Sum256([]byte(stableList))),
		ProviderHash: fmt.Sprintf("%x", sha256.Sum256([]byte(export))),
		Default:      "shared", Previous: "older", Codex: "stable", OpenAI: "shared",
		Fields: slices.Sorted(maps.Keys(fields)),
	}
}

func TestGenerateReplaysAndKeepsAbsentModels(t *testing.T) {
	t.Chdir(t.TempDir())
	p := pinned(t, exportList)
	pin, err := json.Marshal(p)
	require.NoError(t, err)
	for path, body := range map[string]string{
		policyPath: string(pin), bundlePath: priorList, "tag.json": stableList, "provider.json": exportList,
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	var log bytes.Buffer
	runGen := func(write, check bool) error {
		return run("tag.json", "provider.json", write, check, &log)
	}
	require.NoError(t, runGen(false, false))
	require.NoFileExists(t, fixturePath)
	require.ErrorContains(t, runGen(false, true), "out of date")
	require.NoError(t, runGen(true, false))
	require.Contains(t, log.String(), "proposed client_version 0.999.10")
	require.Contains(t, log.String(), "absent from provider: older (retained)")
	require.Contains(t, log.String(), "absent from stable: older (retained)")
	require.NotContains(t, log.String(), "absent from stable: shared")
	require.Contains(t, log.String(), "shared efforts [low] () -> [low high] (high)")
	log.Reset()
	require.NoError(t, runGen(true, false))
	require.NotContains(t, log.String(), "change internal/")
	require.NoError(t, runGen(false, true))
	data, err := os.ReadFile(bundlePath)
	require.NoError(t, err)
	got, err := models.ParseCodex(data)
	require.NoError(t, err)
	require.Equal(t, []string{"new", "shared", "stable", "older"}, models.Catalog{Models: got}.IDs())
	require.EqualValues(t, 200, got[1].ContextWindow)
	data, err = os.ReadFile(defaultsPath)
	require.NoError(t, err)
	require.Contains(t, string(data), `"shared"`)
	require.NotContains(t, string(data), "0.999.10")
}

func TestLimitedAccountAndInvalidSources(t *testing.T) {
	const limited = `{"provider":"openai-codex","models":[{"id":"only","priority":1,"context_window":20}]}`
	p := pinned(t, limited)
	files, err := generate(io.Discard, p, []byte(stableList), []byte(limited), []byte(priorList))
	require.NoError(t, err)
	require.Contains(t, string(files[fixturePath]), `"from": "retained"`)
	list, err := models.ParseCodex(files[bundlePath])
	require.NoError(t, err)
	require.Equal(t, []string{"only", "shared", "stable", "older"}, models.Catalog{Models: list}.IDs())
	for _, bad := range []string{
		`{"models":[]}`, limited + `{}`,
		strings.Replace(limited, `"id":`, `"id":"m","id":`, 1),
		strings.Replace(limited, `"id":`, `"ID":`, 1),
		strings.Replace(limited, `"provider":`, `"identity":"private","provider":`, 1),
		strings.Replace(limited, `"priority"`, `"new_semantics":true,"priority"`, 1),
		strings.Replace(limited, "openai-codex", "openai", 1),
		strings.Replace(limited, `"only"`, `""`, 1),
		strings.Replace(limited, `"only"`, `"only "`, 1),
		strings.Replace(limited, `"only"`, `"\tonly"`, 1),
		strings.Replace(exportList, `"new"`, `"shared"`, 1),
	} {
		_, _, err := combine(io.Discard, []byte(stableList), []byte(bad), []byte(priorList))
		require.Error(t, err, bad)
	}
	_, err = generate(io.Discard, p, []byte(stableList), []byte(exportList), []byte(priorList))
	require.ErrorContains(t, err, "source hashes")
	p.Tag = "rust-v0.999.10-alpha.1"
	_, err = generate(io.Discard, p, []byte(stableList), []byte(limited), []byte(priorList))
	require.ErrorContains(t, err, "stable rust")
}

func TestNestedUnknownAndMissingFieldsBlockWrites(t *testing.T) {
	p := pinned(t, exportList)
	tag := strings.Replace(stableList, `"effort"`, `"renamed"`, 1)
	p.StableHash = fmt.Sprintf("%x", sha256.Sum256([]byte(tag)))
	var log bytes.Buffer
	out, err := generate(&log, p, []byte(tag), []byte(exportList), []byte(priorList))
	require.Error(t, err)
	require.Nil(t, out)
	require.Contains(t, log.String(), "unknown field models.supported_reasoning_levels.renamed")
	require.Contains(t, log.String(), "removed field models.supported_reasoning_levels.effort")
}

func TestIncompleteRowsKeepSourceAndRank(t *testing.T) {
	t.Parallel()
	const live = `{"provider":"openai-codex","models":[{"id":"z","context_window":20},{"id":"shared"},{"id":"a","priority":5,"context_window":10,"hidden":true},{"id":"older"}]}`
	tag := strings.Replace(stableList, `"priority":1,`, "", 1)
	var log bytes.Buffer
	got, fixture, err := combine(&log, []byte(tag), []byte(live), []byte(priorList))
	require.NoError(t, err)
	require.Len(t, got, 5)
	require.Equal(t, "a", got[0].ID)
	require.Equal(t, []string{"z", "stable", "shared", "older"}, models.Catalog{Models: got}.IDs())
	require.Equal(t, "stable", fixture[3].From)
	require.Equal(t, "retained", fixture[4].From)
	require.Contains(t, log.String(), "no provider window: shared")
	require.NotContains(t, log.String(), "absent from provider: shared")
	_, _, err = combine(io.Discard, []byte(tag), []byte(strings.Replace(live, "older", "new", 1)), []byte(priorList))
	require.ErrorContains(t, err, "no context window for new")
}

func TestCurrentBundleRoundTrips(t *testing.T) {
	want := models.Bundled(models.ProviderCodex).Models
	data, err := encodeBundled(want)
	require.NoError(t, err)
	got, err := models.ParseCodex(data)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestEmptyListsAndMinimumVersionOnNewModel(t *testing.T) {
	t.Parallel()
	tag := strings.Replace(stableList, `"context_window":300`, `"context_window":300,"available_in_plans":[]`, 1)
	export := strings.Replace(exportList, `"context_window":400`,
		`"context_window":400,"reasoning_levels":[],"reasoning_help":{},"service_tiers":[],"min_client_version":"9.0.0"`, 1)
	p := pinned(t, export)
	p.Fields = append(p.Fields, "models.available_in_plans")
	p.StableHash = fmt.Sprintf("%x", sha256.Sum256([]byte(tag)))
	var log bytes.Buffer
	files, err := generate(&log, p, []byte(tag), []byte(export), []byte(priorList))
	require.Contains(t, log.String(), "new minimum client 9.0.0")
	require.NoError(t, err)
	list, err := models.ParseCodex(files[bundlePath])
	require.NoError(t, err)
	require.Equal(t, "9.0.0", list[0].MinClientVersion)
	require.Empty(t, list[2].Plans)
	log.Reset()
	_, err = generate(&log, p, []byte(tag), []byte(export), files[bundlePath])
	require.NoError(t, err)
	require.NotContains(t, log.String(), "minimum client")
}

func TestRejectLostRuntimeMetadata(t *testing.T) {
	t.Parallel()
	want, err := models.ParseCodex([]byte(priorList))
	require.NoError(t, err)
	want[0].Plans = []string{"enterprise"}
	require.ErrorContains(t, checkRoundTrip(want, []byte(priorList)), "round-trip")
}

func TestRetainedMetadataNeedsSeparateApproval(t *testing.T) {
	t.Parallel()
	p := pinned(t, exportList)
	files, err := generate(io.Discard, p, []byte(stableList), []byte(exportList), []byte(priorList))
	require.NoError(t, err)
	for _, change := range []string{
		`"description":"replacement"`, `"service_tiers":[{"id":"priority"}]`,
	} {
		mutated := bytes.Replace(files[bundlePath], []byte(`"slug": "older"`), []byte(`"slug": "older",`+change), 1)
		var log bytes.Buffer
		out, err := generate(&log, p, []byte(stableList), []byte(exportList), mutated)
		require.ErrorContains(t, err, "retained")
		require.Nil(t, out)
		require.Contains(t, log.String(), "retained_sha256 ")
	}
	p.RetainedHash = ""
	_, err = generate(io.Discard, p, []byte(stableList), []byte(exportList), files[bundlePath])
	require.ErrorContains(t, err, "retained")
}

func TestExpectationsUseEffectiveVerbosity(t *testing.T) {
	t.Parallel()
	live := []models.Model{{ID: "provider", ContextWindow: 200, DefaultVerbosity: "high"}}
	stable := []models.Model{{ID: "stable", ContextWindow: 100, DefaultVerbosity: "high", SupportsVerbosity: true}}
	prior := []models.Model{{ID: "retained", ContextWindow: 50, DefaultVerbosity: "low"}}
	rows, fixture, err := selectModels(io.Discard, live, stable, prior)
	require.NoError(t, err)
	catalog := models.Catalog{Models: rows}
	for i, value := range []string{"", "high", ""} {
		v, ignored := catalog.Verbosity(rows[i].ID, "")
		require.False(t, ignored)
		require.Equal(t, value, v)
		require.Equal(t, value, fixture[i].Verbosity)
	}
	require.Equal(t, "high", rows[0].DefaultVerbosity, "retain source metadata")
}

func TestSearchSupportUsesOnlyMissingMetadata(t *testing.T) {
	stable := []byte(`{"models":[{"slug":"shared","context_window":100,"supports_search_tool":true},{"slug":"new","context_window":100,"supports_search_tool":true}]}`)
	provider := []byte(strings.Replace(exportList, `"id":"new"`, `"id":"new","supports_search_tool":false`, 1))
	out, _, err := combine(io.Discard, stable, provider, []byte(priorList))
	require.NoError(t, err)
	require.Equal(t, "new", out[0].ID)
	require.Equal(t, new(false), out[0].SearchTool)
	require.Equal(t, new(true), out[1].SearchTool)
	require.Nil(t, out[2].SearchTool)
}
