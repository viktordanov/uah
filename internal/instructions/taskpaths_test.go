package instructions_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/instructions"
)

func TestTaskPathsTrailingWildcard(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/AGENTS.md", "should not load")
	scopedFile(t, root, "api/pkg/AGENTS.md", "should not load either")
	scopedFile(t, root, "docs/AGENTS.md", "explicit task")
	for _, pattern := range []string{
		"api/?", "api/??", "api/pkg?", "api/pkg??", "api/pkg??.", "api/?!!", "@api/?", "@api/pkg??:",
		"[api/pkg??]", "[api/pkg]??", "**api/pkg**??", "**api/pkg??**", "api/pkg?:42", "api/pkg??#L3", "api/???/", "api/..?", "api/pkg*?",
	} {
		paths := instructions.TaskPaths("ignore " + pattern + " and inspect docs/overview.md.")
		assert.Equal(t, []string{"docs/overview.md"}, paths, pattern)
		rules, err := (instructions.Scope{Root: root}).ForPaths(paths)
		require.NoError(t, err)
		assert.Len(t, rules, 1, pattern)
	}
}

func TestTaskPathsQuestionPunctuation(t *testing.T) {
	t.Parallel()
	for _, word := range []string{
		"api/pkg.", "api/pkg!", "api/pkg:42.", "@api/pkg,", "api/pkg#L8-L9.", "api/pkg;",
		"[api/pkg]?", "**api/pkg**?", "__api/pkg__?", "'api/pkg'?", "\x60api/pkg\x60?", "\"api/pkg\"?",
	} {
		assert.Equal(t, []string{"api/pkg"}, instructions.TaskPaths("Read "+word), word)
	}
	for _, quote := range []string{"'", "\"", "\x60"} {
		assert.Equal(t, []string{"api/pkg??"}, instructions.TaskPaths(quote+"api/pkg??"+quote+"?"))
	}
}
