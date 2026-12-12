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

	return policy{
		Tag: "rust-v0.999.10", Commit: strings.Repeat("a", 40), Date: "2026-12-12",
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
		strings.Replace(limited, `"provider":`, `"identity":"private","provider":`, 1),
		strings.Replace(limited, `"priority"`, `"new_semantics":true,"priority"`, 1),
		strings.Replace(limited, "openai-codex", "openai", 1),
		strings.Replace(limited, `"only"`, `""`, 1),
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

func TestCurrentBundleRoundTrips(t *testing.T) {
	want := models.Bundled(models.ProviderCodex).Models
	data, err := encodeBundled(want)
	require.NoError(t, err)
	got, err := models.ParseCodex(data)
	require.NoError(t, err)
	require.Equal(t, want, got)
}
