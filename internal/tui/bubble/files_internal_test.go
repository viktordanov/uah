package bubble

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/tui/state"
)

// Exercise the actual Git listing and menu acceptance before resolving
// the draft. Neither a space nor punctuation may select a sibling's rules.
func TestComposerFileTaskPaths(t *testing.T) {
	for _, name := range []string{"my package", "my,package", "my;package", "my \"package\"", "my 'package'", "my café", " my package", "my (package)", "my package?"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if _, err := exec.LookPath("git"); err != nil {
				t.Skip("no git")
			}
			out, err := exec.CommandContext(t.Context(), "git", "-C", root, "init", "-q").CombinedOutput()
			require.NoError(t, err, string(out))
			file := filepath.Join(name, "main.go")
			require.NoError(t, os.Mkdir(filepath.Join(root, name), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(root, file), nil, 0o600))
			files := workspaceFiles(t.Context(), root)
			require.Equal(t, []string{file}, files)
			s := state.State{Menu: state.Menu{Files: files}}
			const draft = "inspect @"
			choices := s.Suggestions(draft)
			require.Len(t, choices, 1)
			require.Equal(t, file, choices[0].Label)
			_, effects := state.Reduce(s, state.MenuEnter{Draft: draft})
			require.Equal(t, []state.Effect{state.EffSetDraft{Text: choices[0].Draft}}, effects)
			paths := instructions.TaskPaths(choices[0].Draft)
			require.Equal(t, []string{file}, paths)
			require.NoError(t, os.Mkdir(filepath.Join(root, "package"), 0o700))
			for dir, rule := range map[string]string{name: "requested", "package": "unrelated"} {
				require.NoError(t, os.WriteFile(filepath.Join(root, dir, "AGENTS.md"), []byte(rule), 0o600))
			}
			rules, err := (instructions.Scope{Root: root}).ForPaths(paths)
			require.NoError(t, err)
			require.Len(t, rules, 1)
			require.Equal(t, "requested", rules[0].Text)
		})
	}
}

func TestWorkspaceFilesSingleLine(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	for _, name := range []string{"first\nsecond.go", "bad\x1bname.go", "visible.go"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), nil, 0o600))
	}
	require.Equal(t, []string{"visible.go"}, workspaceFiles(t.Context(), root))
	out, err := exec.CommandContext(t.Context(), "git", "-C", root, "init", "-q").CombinedOutput()
	require.NoError(t, err, string(out))
	require.Equal(t, []string{"visible.go"}, workspaceFiles(t.Context(), root))
}
