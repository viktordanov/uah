package embedded

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/patch"
)

// A live steer reuses preparedState after compaction. Exercise both
// ways a previous instruction can be pushed out of that state.
func TestPreparedContextLiveEviction(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"task", "patch"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			source := ruleSource{Project: instructions.Scope{Root: root}, Workspace: root}
			s := preparedState{source: &source, known: map[string]string{}}
			task := func(name string) []core.UserInput {
				return s.pathRules(nil, []core.UserInput{{Text: "read " + name + "/main.go"}})
			}
			for _, dir := range []string{"a", "b", "c"} {
				require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0700))
				require.NoError(t, os.WriteFile(filepath.Join(root, dir, "AGENTS.md"), []byte(strings.Repeat(dir, 24000)), 0600))
			}
			task("a")
			task("b")
			if kind == "patch" {
				g := patchRules{prepared: &s, source: source, input: func() []llm.Item { return nil }}
				_, note := g.check(patch.Targets{"c/main.go": filepath.Join(root, "c/main.go")})
				require.Contains(t, note, reviewRules)
			} else {
				task("c")
			}
			topic := contextprep.DirectoryPrefix + filepath.Join(root, "a")
			assert.NotContains(t, s.recent.Indices(), topic)
			assert.NotContains(t, s.known, topic)
			messages := task("a")
			assert.True(t, len(messages) > 0 && contextprep.Topic(messages[0].Text) == topic, "an evicted rule must return on a fresh mention")
		})
	}
}
