package agents_test

import (
	"path/filepath"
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

func TestAgents_CloseRunningChildThenResume(t *testing.T) {
	ready, blocked := make(chan struct{}), make(chan struct{})
	e := newEnv(t, agents.Config{},
		fakellm.Reply{Calls: []fakellm.Call{call("spawn_agent", `{"message":"CHILD-CLOSE make the change"}`)}},
		fakellm.Reply{From: func(req fakellm.Request) fakellm.Reply {
			return fakellm.Reply{Gate: ready, Calls: []fakellm.Call{call("close_agent", `{"target":"`+ids(req)[0]+`"}`)}}
		}},
		callWith("resume_agent", `{"id":"ID"}`),
		fakellm.Reply{Text: "handled"}, fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "done"},
	)
	e.llm.Route("CHILD-CLOSE",
		fakellm.Reply{Calls: []fakellm.Call{{Name: "apply_patch", Custom: true, Args: "*** Begin Patch\n*** Add File: finished.go\n+one\n+two\n*** End Patch"}}},
		fakellm.Reply{Commands: []string{"echo ClosedBuild >&2; exit 11"}},
		fakellm.Reply{Gate: blocked, Text: "never delivered"},
	)
	s, ev := e.open(t, false)
	_, err := s.Submit("delegate")
	require.NoError(t, err)
	awaitRequests(t, e, "CHILD-CLOSE", 3)
	assert.FileExists(t, filepath.Join(e.Workspace, "finished.go"))
	close(ready)
	require.Equal(t, "handled", ev.finished().Answer)
	id := ids(lastParent(e))[0]
	assert.Contains(t, lastOutputs(e), `"previous_status":"running"`)
	assert.Contains(t, lastOutputs(e), `"tool_facts"`)
	require.NoError(t, s.Compact())
	_, err = s.Submit("continue")
	require.NoError(t, err)
	require.Equal(t, "done", ev.finished().Answer)
	_, ledger, ok := strings.Cut(strings.Join(lastParent(e).UserTexts, "\n"), "<uah_state_ledger>")
	assert.True(t, ok)
	assert.Contains(t, ledger, "finished.go (+2")
	assert.Contains(t, ledger, "ClosedBuild")
	assert.Equal(t, 1, strings.Count(ledger, "` exit 11"))
	assert.Contains(t, ledger, "Open subagents: "+id+" (")
}
