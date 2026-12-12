package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpstreamChecksRawBytesAndAttribution(t *testing.T) {
	t.Run("unpinned change", func(t *testing.T) {
		f := newFixture(t)
		f.pin(t)
		write(t, filepath.Join(f.src, f.m.Candidate.Commit, rubricFile), append(f.next[rubricFile], '\n'))
		require.Contains(t, f.invoke(t, 2), "SHA-256 mismatch")
	})
	for _, name := range []string{"LICENSE", "NOTICE"} {
		t.Run("repinned "+name, func(t *testing.T) {
			f := newFixture(t)
			f.next[name] = []byte("replaced")
			f.pin(t)
			require.Contains(t, f.invoke(t, 2), name+" changed")
		})
	}
	t.Run("missing credit", func(t *testing.T) {
		f := newFixture(t)
		write(t, filepath.Join(f.root, "THIRD_PARTY_NOTICES.md"), []byte("removed"))
		f.pin(t)
		require.Contains(t, f.invoke(t, 2), "missing Codex attribution")
	})
	t.Run("matching but unsupported license", func(t *testing.T) {
		f := newFixture(t)
		f.base["LICENSE"] = []byte("another license")
		f.next["LICENSE"] = f.base["LICENSE"]
		write(t, filepath.Join(f.root, "internal/sandbox/seatbelt/LICENSE-codex"), f.base["LICENSE"])
		f.pin(t)
		require.Contains(t, f.invoke(t, 2), "unrecognized Codex")
	})
}

func TestUpstreamChecksTagAndCommit(t *testing.T) {
	f := newFixture(t)
	f.pin(t)
	original := string(read(t, filepath.Join(f.src, "refs.txt")))
	for _, refs := range []string{
		strings.ReplaceAll(original, "^{}", ""),
		strings.ReplaceAll(original, f.m.Candidate.Commit, f.m.Base.Commit),
		original + original,
	} {
		write(t, filepath.Join(f.src, "refs.txt"), []byte(refs))
		require.Contains(t, f.invoke(t, 2), "peeled tag")
	}
}

func TestUpstreamStrictManifest(t *testing.T) {
	f := newFixture(t)
	f.pin(t)
	input := read(t, f.path)
	_, err := parseManifest(input)
	require.NoError(t, err)
	for _, pair := range [][2]string{
		{`"version":1`, `"version":1,"version":2`},
		{`"version":1`, `"version":1,"other":true`},
		{`"source"`, `"Source"`},
		{f.m.Candidate.Tag, f.m.Candidate.Tag + "-alpha.1"},
		{f.m.Candidate.Tag, f.m.Base.Tag},
		{"Apache-2.0", "other"},
		{"context_window", "model_messages"},
		{`"context_window"`, `"context_window", "context_window"`},
		{`"id":"prompt"`, `"id":"rubric"`},
		{"openai/codex", "another/project"},
	} {
		t.Run(pair[1], func(t *testing.T) {
			m := bytes.Replace(input, []byte(pair[0]), []byte(pair[1]), 1)
			require.NotEqual(t, input, m)
			_, err := parseManifest(m)
			require.Error(t, err)
		})
	}
}

func TestUpstreamRejectsLinksAndTraversal(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	write(t, filepath.Join(dir, "data", "file"), []byte("contents"))
	write(t, filepath.Join(dir, "zero"), []byte("a\x00b"))
	write(t, filepath.Join(dir, "large"), bytes.Repeat([]byte{'a'}, maxBytes+1))
	require.NoError(t, os.Symlink("data/file", filepath.Join(dir, "link")))
	require.NoError(t, os.Symlink("data", filepath.Join(dir, "linked")))
	for _, path := range []string{"../data/file", "data/../zero", "/data/file", "data\\file", "link", "linked/file", "zero", "large"} {
		_, err := readFile(root, path)
		require.Error(t, err, path)
	}
}

func TestUpstreamChecksCodexNoticeSection(t *testing.T) {
	for _, part := range []string{"Licensed under the Apache License, Version 2.0", sourceURL, "Copyright 2025 OpenAI", "## OpenAI Codex"} {
		t.Run(part, func(t *testing.T) {
			f := newFixture(t)
			path := filepath.Join(f.root, "THIRD_PARTY_NOTICES.md")
			original := string(read(t, path))
			modified := strings.Replace(original, part, "", 1)
			require.NotEqual(t, original, modified)
			require.Contains(t, modified, "Apache License, Version 2.0", "the other notices still specify their licenses")
			if part != "Licensed under the Apache License, Version 2.0" {
				modified += "\n## Other project\n\n" + part + "\n"
			}
			write(t, path, []byte(modified))
			f.pin(t)
			require.Contains(t, f.invoke(t, 2), "missing Codex attribution")
		})
	}
}

func TestUpstreamAttributionMustBeVisible(t *testing.T) {
	const notice = "Licensed under the Apache License, Version 2.0"
	for _, body := range []string{
		"## OpenAI Codex\n\n<!-- " + notice + " -->",
		"## OpenAI Codex\n\n~~~\n" + notice + "\n~~~",
		"~~~\n## OpenAI Codex\n~~~\n\n" + notice,
		"## OpenAI Codex\n\n## OpenAI Codex\n\n" + notice,
		"## OpenAI Codex\n\n# Other\n\n" + notice,
	} {
		require.NotContains(t, codexCredit([]byte(body)), notice, body)
	}
	require.Contains(t, codexCredit([]byte("## OpenAI Codex\n\n[Codex]("+sourceURL+")\n")), "<"+sourceURL+">")
}

func TestUpstreamCreditIncludesVisibleLabels(t *testing.T) {
	const head = "## OpenAI Codex\n\n"
	for _, label := range []string{"**Copyright 2025 OpenAI**", "Copyright *2025* OpenAI", "[Copyright **2025** OpenAI](https://example.org)"} {
		require.Contains(t, codexCredit([]byte(head+label)), "Copyright 2025 OpenAI")
	}
	for _, hidden := range []string{"**`Copyright 2025 OpenAI`**", "label <!-- Copyright 2025 OpenAI -->", "![Copyright 2025 OpenAI](x)"} {
		require.NotContains(t, codexCredit([]byte(head+hidden)), "Copyright 2025 OpenAI")
	}
}
