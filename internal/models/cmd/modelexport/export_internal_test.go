package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/models/modelstest"
)

func TestExportNoBundleOrIdentity(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	s := modelstest.Source{ID: "private", Models: modelstest.IDs("gpt-6.3-astra")}
	require.NoError(t, fetch(t.Context(), s, &out))
	const want = `{"provider":"openai-codex","models":[{"id":"gpt-6.3-astra"}]}`
	require.JSONEq(t, want, out.String())
	p := filepath.Join(t.TempDir(), "answer")
	require.NoError(t, os.WriteFile(p, []byte(`{"models":[{"slug":"gpt-6.3-astra","base_instructions":"private"}]}`), 0o600))
	out.Reset()
	require.NoError(t, export(p, &out))
	require.JSONEq(t, want, out.String())
	for _, invalid := range []string{
		`{"models":[{"slug":"good"},{}]}`,
		`{"models":[{"slug":"good"},{"slug":" "}]}`,
		`{"models":[{"slug":"good"},{"slug":"good"}]}`,
		`{"models":[{"slug":"one","slug":"two"}]}`,
		`{"models":[{"slug":"one","Slug":"two"}]}`,
		`{"models":[{"Slug":"one","slug":"two"}]}`,
		`{"models":[{"slug":"one","context_window":5,"CONTEXT_WINDOW":10}]}`,
		`{"models":[{"slug":"one"}],"Models":[{"slug":"two"}]}`,
	} {
		out.Reset()
		require.NoError(t, os.WriteFile(p, []byte(invalid), 0o600))
		require.Error(t, export(p, &out))
		require.Empty(t, out.String())
	}
}

func TestExportFailsClosed(t *testing.T) {
	t.Parallel()
	for _, src := range []modelstest.Source{{}, {Err: errors.New("offline")}} {
		var out bytes.Buffer
		require.Error(t, fetch(t.Context(), src, &out))
		require.Empty(t, out.String())
	}
}
