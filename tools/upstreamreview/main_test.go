package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	modelFile   = "codex-rs/models.json"
	shellFile   = "codex-rs/shell.rs"
	rubricFile  = "codex-rs/rubric.md"
	basePrompt  = "You are Codex.\n1\n2\n3\n4\n5\nOld ending.\n"
	localPrompt = "You are uah.\n1\n2\n3\n4\n5\nOld ending.\n"
	shellDecl   = `name: "exec_command".to_string(),`
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	require.NoError(t, err)
	return data
}

func write(t *testing.T, name string, b []byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
	require.NoError(t, os.WriteFile(name, b, 0o600))
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	return data
}

// The default manifest must keep matching the actual checkout. None of
// the offline tests fetch or record downloaded upstream snapshots.
func TestUpstreamManifest(t *testing.T) {
	m, err := parseManifest(defaultManifest)
	require.NoError(t, err)
	root, err := os.OpenRoot("../..")
	require.NoError(t, err)
	defer root.Close()
	pins := map[string]pin{}
	for _, p := range m.Files {
		pins[p.Path] = p
		require.Len(t, p.Base, 64)
		require.Len(t, p.Candidate, 64)
	}
	for _, a := range m.Assets {
		t.Run(a.ID, func(t *testing.T) {
			data, err := readFile(root, a.Local)
			require.NoError(t, err)
			if a.WireTest != "" {
				require.NoError(t, checkTest(root, a.WireTest))
			}
			if a.LocalSHA != "" {
				require.Equal(t, a.LocalSHA, digest(data))
			}
			var e entry
			a.guards(&e, data, "local")
			require.Empty(t, e.Issues)
			switch a.Kind {
			case "tool":
				require.NoError(t, a.localTool(root))
			case "rubric", "grammar":
				require.Equal(t, pins[a.Path].Base, digest(data))
			case "catalog":
				require.NoError(t, a.catalog(&e, data, data, data))
				require.Empty(t, e.Issues)
				require.Empty(t, e.Changes)
			}
		})
	}
}

type fixture struct {
	m               manifest
	root, src, path string
	base, next      snapshot
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{root: t.TempDir(), src: t.TempDir(), path: filepath.Join(t.TempDir(), "manifest.json")}
	f.m = manifest{
		Version: 1, Source: sourceURL, License: "Apache-2.0",
		Base:      release{Tag: "rust-v0.1.0", Commit: strings.Repeat("a", 40)},
		Candidate: release{Tag: "rust-v0.2.0", Commit: strings.Repeat("b", 40)},
	}
	models := encode(t, object{"models": []object{{"slug": "sol", "context_window": 10, "model_messages": object{"instructions_template": basePrompt}}}})
	rubric := read(t, "../../internal/codereview/prompts/rubric.md")
	f.base = snapshot{modelFile: models, shellFile: []byte("    " + shellDecl + "\n"), rubricFile: rubric}
	for _, p := range []string{"LICENSE", "NOTICE"} {
		local := "internal/sandbox/seatbelt/" + p + "-codex"
		f.base[p] = read(t, "../../"+local)
		write(t, filepath.Join(f.root, local), f.base[p])
	}
	f.next = snapshot{}
	for name, data := range f.base {
		f.next[name] = bytes.Clone(data)
	}
	for _, path := range []string{"THIRD_PARTY_NOTICES.md", "internal/engine/embedded/embedded_test.go"} {
		write(t, filepath.Join(f.root, path), read(t, "../../"+path))
	}
	write(t, filepath.Join(f.root, "internal/reference.md"), []byte(basePrompt))
	write(t, filepath.Join(f.root, "internal/local.md"), []byte(localPrompt))
	write(t, filepath.Join(f.root, "internal/rubric.md"), rubric)
	write(t, filepath.Join(f.root, "internal/tools.go"), []byte(`package tools
const Tool = "Bash"`))
	write(t, filepath.Join(f.root, "internal/registration.go"), []byte(`package wire
import (
 tools "github.com/viktordanov/uah/internal"
 msg "github.com/viktordanov/uah-core/harness/llm"
 reg "github.com/viktordanov/uah-core/harness/tool"
)
func withTest(r reg.Registry, allow bool) reg.Registry {
 return registry{Registry:r, offered:allow}
}
type registry struct{ reg.Registry; offered bool }
func (r registry) StaticDefinitions() []reg.Definition {
 list := r.Registry.StaticDefinitions()
 if r.offered {
  list = append(list, reg.Definition{Tool: msg.Tool{Name: tools.Tool}})
 }
 return list
}
`))
	write(t, filepath.Join(f.root, "internal/bundled.json"), []byte(`{"models":[{"slug":"sol","context_window":10}]}`))
	f.m.Assets = []asset{
		{ID: "prompt", Kind: "prompt", Path: modelFile, Selector: "sol", Reference: "internal/reference.md", Local: "internal/local.md", LocalSHA: digest([]byte(localPrompt)), Keep: []string{"You are uah."}, Omit: []string{"# Plugins"}, Adaptation: "Keep uah identity"},
		{ID: "rubric", Kind: "rubric", Path: rubricFile, Local: "internal/rubric.md", LocalSHA: digest(rubric), Adaptation: "Verbatim"},
		{ID: "shell", Kind: "tool", Path: shellFile, Selector: shellDecl, UpstreamName: "exec_command", LocalName: "Bash", LocalSymbol: "internal/tools.go#Tool", Registration: "internal/registration.go", Receiver: "registry", Constructor: "withTest", Local: "internal/tools.go", Adaptation: "Keep Bash", WireTest: "internal/engine/embedded/embedded_test.go#TestEmbedded_RunsToolsAndAnswers"},
		{ID: "metadata", Kind: "catalog", Path: modelFile, Local: "internal/bundled.json", Fields: []string{"context_window"}, Adaptation: "Retain overrides"},
	}
	refs := fmt.Sprintf("%s\trefs/tags/%s^{}\n%s\trefs/tags/%s^{}\n", f.m.Base.Commit, f.m.Base.Tag, f.m.Candidate.Commit, f.m.Candidate.Tag)
	write(t, filepath.Join(f.src, "refs.txt"), []byte(refs))
	return f
}

func (f *fixture) pin(t *testing.T) {
	t.Helper()
	f.m.Files = nil
	for _, name := range []string{"LICENSE", "NOTICE", modelFile, shellFile, rubricFile} {
		write(t, filepath.Join(f.src, f.m.Base.Commit, name), f.base[name])
		write(t, filepath.Join(f.src, f.m.Candidate.Commit, name), f.next[name])
		f.m.Files = append(f.m.Files, pin{Path: name, Base: digest(f.base[name]), Candidate: digest(f.next[name])})
	}
	write(t, f.path, encode(t, f.m))
}

func (f *fixture) invoke(t *testing.T, code int, more ...string) string {
	t.Helper()
	var out, errs bytes.Buffer
	args := []string{"--root", f.root, "--fixtures", f.src, "--manifest", f.path}
	got := run(t.Context(), append(args, more...), &out, &errs)
	require.Equal(t, code, got, "stderr %s\nstdout %s", errs.String(), out.String())
	if code == 2 {
		require.Empty(t, out.String())
		return errs.String()
	}
	require.Empty(t, errs.String())
	return out.String()
}

func (f *fixture) review(t *testing.T, code int) report {
	t.Helper()
	f.pin(t)
	body := f.invoke(t, code, "--json", "--details")
	var r report
	require.NoError(t, json.Unmarshal([]byte(body), &r))
	require.Len(t, r.Queue, len(f.m.Assets))
	return r
}

func TestUpstreamCleanPreview(t *testing.T) {
	f := newFixture(t)
	f.next[modelFile] = bytes.ReplaceAll(f.next[modelFile], []byte("Old ending."), []byte("New ending."))
	r := f.review(t, 0)
	require.Zero(t, r.Blocked)
	require.Equal(t, review, r.Queue[0].Status)
	require.Equal(t, digest([]byte(strings.ReplaceAll(localPrompt, "Old ending.", "New ending."))), r.Queue[0].PreviewSHA)
	require.Contains(t, r.Queue[0].PreviewDiff, "+New ending.")
	require.NotContains(t, r.Queue[0].PreviewDiff, "You are Codex")
	for _, e := range r.Queue[1:] {
		require.Equal(t, unchanged, e.Status)
		require.Empty(t, e.Changes)
	}
	require.Equal(t, f.invoke(t, 0, "--json", "--details"), f.invoke(t, 0, "--json", "--details"))
	require.NotContains(t, f.invoke(t, 0), "diff --git")
	require.Equal(t, localPrompt, string(read(t, filepath.Join(f.root, "internal/local.md"))))
	require.Equal(t, f.next[modelFile], read(t, filepath.Join(f.src, f.m.Candidate.Commit, modelFile)))
}

func TestUpstreamConflictAndRenamedTool(t *testing.T) {
	f := newFixture(t)
	f.next[modelFile] = bytes.ReplaceAll(f.next[modelFile], []byte("You are Codex."), []byte("You are Codex Next."))
	f.next[shellFile] = []byte("// " + shellDecl + "\n  name: \"run_command\".to_string(),\n")
	r := f.review(t, 1)
	require.Equal(t, 2, r.Blocked)
	prompt, tool := r.Queue[0], r.Queue[2]
	require.Equal(t, "conflict", prompt.Issues[0].Code)
	require.Contains(t, prompt.PreviewDiff, "<<<<<<< local")
	require.Contains(t, prompt.PreviewDiff, "||||||| base")
	require.Contains(t, prompt.PreviewDiff, ">>>>>>> candidate")
	require.Empty(t, prompt.PreviewSHA)
	require.Equal(t, "tool_renamed", tool.Issues[0].Code)
	require.Equal(t, "run_command", tool.Changes[0].Candidate)
	require.Equal(t, "Bash", tool.Changes[0].Local)
	require.Contains(t, tool.UpstreamDiff, "run_command")
	require.Equal(t, unchanged, r.Queue[1].Status)
}

func TestUpstreamRejectsMissingSelectorsAndAdaptationDrift(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fixture)
		index  int
		issue  string
	}{
		{"missing model", func(f *fixture) { f.m.Assets[0].Selector = "other" }, 0, "missing_selector"},
		{"missing template", func(f *fixture) { f.next[modelFile] = []byte(`{"models":[{"slug":"sol","context_window":10}]}`) }, 0, "missing_selector"},
		{"reference", func(f *fixture) { write(t, filepath.Join(f.root, "internal/reference.md"), []byte("changed")) }, 0, "reference_drift"},
		{"edited rubric", func(f *fixture) { write(t, filepath.Join(f.root, "internal/rubric.md"), []byte("edited")) }, 1, "local_drift"},
		{"unsafe preview", func(f *fixture) {
			f.next[modelFile] = bytes.ReplaceAll(f.next[modelFile], []byte("Old ending."), []byte("# Plugins"))
		}, 0, "adaptation"},
		{"duplicate tool", func(f *fixture) { f.next[shellFile] = bytes.Repeat(f.base[shellFile], 2) }, 2, "missing_selector"},
		{"missing tool", func(f *fixture) { f.next[shellFile] = []byte("// " + shellDecl) }, 2, "missing_selector"},
		{"missing wire", func(f *fixture) { f.m.Assets[2].WireTest += "Removed" }, 2, "missing_test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.mutate(f)
			e := f.review(t, 1).Queue[tc.index]
			require.Equal(t, blocked, e.Status)
			require.Equal(t, tc.issue, e.Issues[0].Code)
			require.Empty(t, e.PreviewSHA)
		})
	}
}
