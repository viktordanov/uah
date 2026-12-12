package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpstreamIgnoresInactiveToolNames(t *testing.T) {
	for _, surround := range []string{
		"/*\n%s\n*/",
		"/* outer\n/* nested */\n%s\n*/",
		"let docs = r##\"\n%s\n\"##;",
		"let docs = \"example\n%s\n\";",
	} {
		f := newFixture(t)
		old := strings.Replace(surround, "%s", shellDecl, 1)
		f.next[shellFile] = []byte(old + "\n  name: \"run_command\".to_string(),\n")
		e := f.review(t, 1).Queue[2]
		require.Equal(t, "tool_renamed", e.Issues[0].Code, surround)
		require.Equal(t, "run_command", e.Changes[0].Candidate)
	}
}

func TestUpstreamReportsDiffForBlockedText(t *testing.T) {
	for _, issue := range []string{"local_drift", "missing_test", "adaptation", "reference_drift"} {
		t.Run(issue, func(t *testing.T) {
			f := newFixture(t)
			f.next[modelFile] = []byte(strings.ReplaceAll(string(f.next[modelFile]), "Old ending.", "New ending."))
			switch issue {
			case "reference_drift":
				write(t, filepath.Join(f.root, "internal/reference.md"), []byte("replaced"))
			case "local_drift":
				write(t, filepath.Join(f.root, "internal/local.md"), []byte("changed locally"))
			case "missing_test":
				f.m.Assets[0].WireTest = "internal/gone_test.go#TestMissing"
			case "adaptation":
				f.m.Assets[0].Keep = []string{"absent"}
			}
			e := f.review(t, 1).Queue[0]
			require.Equal(t, issue, e.Issues[0].Code)
			require.Contains(t, e.UpstreamDiff, "-Old ending.")
			require.Empty(t, e.PreviewSHA)
			require.Empty(t, e.PreviewDiff)
			require.Empty(t, e.Reapply)
			require.NotContains(t, f.invoke(t, 1, "--json"), "diff --git")
		})
	}
}

func TestUpstreamQuestionDeclarationDrift(t *testing.T) {
	m, err := parseManifest(defaultManifest)
	require.NoError(t, err)
	for _, change := range []string{"constant", "registration"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			require.NoError(t, err)
			defer root.Close()
			for _, a := range m.Assets {
				if a.ID != "question-tool" {
					continue
				}
				for _, file := range []string{a.Local, "internal/engine/question.go", strings.Split(a.WireTest, "#")[0]} {
					data := string(read(t, filepath.Join("../..", file)))
					if change == "constant" {
						data = strings.Replace(data, `const QuestionToolName = "request_user_input"`, `const QuestionToolName = "renamed" // request_user_input`, 1)
					}
					if change == "registration" {
						data = strings.Replace(data, `Name: engine.QuestionToolName,`, `Name: "renamed",`, 1)
					}
					write(t, filepath.Join(dir, file), []byte(data))
				}
				source := []byte(a.Selector + "\n")
				e, err := a.compare(t.Context(), root, source, source, true)
				require.NoError(t, err)
				require.Equal(t, blocked, e.Status)
				require.Equal(t, "adaptation", e.Issues[0].Code)
				return
			}
			t.Fatal("missing question-tool asset")
		})
	}
}
