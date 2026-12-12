package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Use ordinary commits in a disposable repository. No tags are needed.
func TestPackagePreview_ShippedPaths(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		_, err := git(t.Context(), dir, args...)
		require.NoError(t, err)
	}
	runGit("init", "--quiet")
	commit := func(subject string, paths ...string) {
		t.Helper()
		for _, name := range paths {
			file := filepath.Join(dir, name)
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
			require.NoError(t, os.WriteFile(file, []byte(subject), 0o600))
		}
		runGit("add", "--all")
		runGit("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", subject)
	}
	commit("fix(infra): pin linter", ".github/workflows/ci.yml")
	commit("feat(dev): add a profiler", "tools/perf/main.go")
	commit("fix(fake): bound requests", "testing/fakellm/server.go")
	commit("fix(harness): replay fixtures", "bench/run.go")
	commit("fix(tui): exercise resize", "internal/tui/model_test.go", "internal/tui/testdata/notes.json")
	commit("fix(packagepreview): tighten checks", "tools/packagepreview/main.go", "docs/releasing-packages.md", "memoria.lock")
	commit("fix(models): stabilize catalog fixtures", "internal/models/modelstest/modelstest.go")
	commit("fix(models): repair the export helper", "internal/models/cmd/modelexport/main.go")
	commit("feat(models): add developer checks", "internal/models/cmd/modelgen/main.go")
	commit("fix(models): re-record source", "internal/models/catalog-sources.json", "internal/models/cmd/modelgen/main.go")
	commit("fix(prompt): maintain the test patch", "internal/instructions/default_prompt.diff")
	commit("fix(credits): include attribution", "internal/compaction/prompts/LICENSE-codex", "internal/sandbox/seatbelt/NOTICE-codex")
	commit("fix(exec): preserve λ", "cmd/uah/exec.go", "tools/perf/main.go")
	commit("feat(prompt): improve guidance", "internal/prompt/system.md", "internal/prompt/README.md")
	commit("fix(models): add metadata", "internal/models/bundled.json", "internal/models/catalog-sources.json")
	commit("fix(core): update dependency", "go.mod", "go.sum")

	runGit("config", "i18n.logOutputEncoding", "ISO-8859-7")
	got, err := releaseSubjects(t.Context(), dir, "HEAD")
	require.NoError(t, err)
	require.Equal(t, "fix(exec): preserve λ\nfeat(prompt): improve guidance\nfix(models): add metadata\nfix(core): update dependency\n", string(got))
}

func TestPackagePreview_IndependentOfScratchRepository(t *testing.T) {
	o, _ := fixture(t)
	first := o.output
	require.NoError(t, prepare(t.Context(), o, testRelease()))
	want := read(t, filepath.Join(first, "uah.rb.diff"))
	root := filepath.Dir(first)
	for _, args := range [][]string{{"init", "--quiet"}, {"config", "diff.suppressBlankEmpty", "true"}, {"config", "diff.orderFile", "missing-order"}} {
		_, err := git(t.Context(), root, args...)
		require.NoError(t, err)
	}
	o.output += "-inner"
	require.NoError(t, prepare(t.Context(), o, testRelease()))
	require.Equal(t, want, read(t, filepath.Join(o.output, "uah.rb.diff")))
}
