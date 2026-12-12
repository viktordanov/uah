package bench

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTasksValid dry-runs every task without a slow check: the check fails
// on the untouched repository and passes on the reference solution. -short
// skips it; `go run ./tools/agentbench -dry` runs every task.
func TestTasksValid(t *testing.T) {
	if testing.Short() {
		t.Skip("dry-runs the tasks' checks")
	}
	tasks, err := LoadTasks("../testdata/tasks", nil)
	require.NoError(t, err)
	tasks = slices.DeleteFunc(tasks, func(task Task) bool { return slices.Contains(task.Tags, "slow") })
	// Reuse the Go build cache of this test job. Each check still runs
	// with -count=1 and a private work directory, config and TMPDIR.
	env, err := newEnv(t.Context(), Config{Work: t.TempDir(), Mode: ModeWorkspace})
	require.NoError(t, err)
	cache, err := exec.CommandContext(t.Context(), "go", "env", "GOCACHE").Output()
	require.NoError(t, err)
	env.base = append(env.base, "GOCACHE="+strings.TrimSpace(string(cache)))
	vs, err := validateTasks(t.Context(), tasks, env, 8)
	require.NoError(t, err)
	for _, v := range vs {
		assert.True(t, v.OK(), "%s: untouched passed=%v, solution passed=%v %s\n%s", v.Task, v.Untouched.Passed, v.Solved.Passed, v.Error, v.Solved.Output)
	}
}
