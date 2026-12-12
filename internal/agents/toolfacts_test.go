package agents_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/agents"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A child's answer is deliberately uninformative. The parent's next
// compaction must see the real failure by either delivery path.
func TestAgents_ToolFactsReachParent(t *testing.T) {
	for _, name := range []string{"wait", "notify"} {
		t.Run(name, func(t *testing.T) {
			gate := make(chan struct{})
			afterSpawn := fakellm.Reply{Text: "started"}
			if name == "wait" {
				afterSpawn = callWith("wait_agent", `{"targets":["ID"]}`)
			}
			e := newEnv(t, agents.Config{},
				fakellm.Reply{Calls: []fakellm.Call{call("spawn_agent", `{"message":"CHILD-FACTS run the check"}`)}},
				afterSpawn, fakellm.Reply{Text: "heard"},
				fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "done"},
			)
			e.llm.Route("CHILD-FACTS", fakellm.Reply{Gate: gate, Commands: []string{"echo ChildFailure >&2; exit 6", "printf 'Exit code: 7\\n'"}}, fakellm.Reply{Text: "checked"})
			s, ev := e.open(t, false)
			_, err := s.Submit("delegate")
			require.NoError(t, err)
			awaitRequests(t, e, "CHILD-FACTS", 1)
			if name == "wait" {
				require.Eventually(t, func() bool {
					ids := ids(lastParent(e))
					return len(ids) > 0 && e.mgr.Waiting(s.ID(), ids[0]) == 1
				}, waitTimeout, time.Millisecond)
			} else {
				require.Equal(t, "started", ev.finished().Answer)
			}
			close(gate)
			require.Equal(t, "heard", ev.finished().Answer)
			require.NoError(t, s.Compact())
			_, err = s.Submit("continue")
			require.NoError(t, err)
			require.Equal(t, "done", ev.finished().Answer)
			_, ledger, ok := strings.Cut(strings.Join(lastParent(e).UserTexts, "\n"), "<uah_state_ledger>")
			require.True(t, ok)
			assert.Contains(t, ledger, "ChildFailure")
			assert.Equal(t, 1, strings.Count(ledger, "` exit 6"))
			assert.NotContains(t, ledger, "exit 7")
		})
	}
}
