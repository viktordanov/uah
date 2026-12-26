package embedded_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/contextbuilder"

	"github.com/viktordanov/uah/testing/fakellm"
)

// A shell command can echo either form of the coordinator's progress.
// Its typed exit code must still establish and then resolve the failure.
func TestEmbedded_ToolFactsProgressInStdout(t *testing.T) {
	t.Parallel()

	for name, payload := range map[string]string{
		"running":  contextbuilder.ToolCallRunningPayload,
		"progress": "Still running after 1 second. The call continues in the background, and its result arrives in a later turn.",
	} {
		t.Run(name, func(t *testing.T) {
			check := fakellm.Reply{Commands: []string{"printf '%s' '" + payload + "'; test -f fixed"}}
			e := newEnv(t, check, fakellm.Reply{Text: "broken"},
				fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "pending"},
				check, fakellm.Reply{Text: "passed"},
				fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "done"})
			s, ev := e.open(t, e.compacting(0), "")
			ask(t, s, ev, "first")
			require.NoError(t, s.Compact())
			ask(t, s, ev, "second")
			assert.Contains(t, latestLedger(t, e, s.ID()), "` exit 1")
			require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "fixed"), nil, 0o600))
			send(t, s, ev, "verify")
			require.NoError(t, s.Compact())
			ask(t, s, ev, "finish")
			assert.Empty(t, latestLedger(t, e, s.ID()))
		})
	}
}
