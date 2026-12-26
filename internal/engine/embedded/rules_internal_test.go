package embedded

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/patch"
)

// Only an intact pre-write refusal from the matching apply_patch call
// can become developer guidance if the workspace later goes unreadable.
func TestPatchRulesMatchedNotices(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("current"), 0o600))
	g := patchRules{source: ruleSource{Project: instructions.Scope{Root: root}, Workspace: root}, prepared: &preparedState{known: map[string]string{}}, input: func() []llm.Item { return nil }}
	_, notice := g.check(patch.Targets{"new.go": filepath.Join(root, "new.go")})
	require.Contains(t, notice, reviewRules)
	assert.Empty(t, g.prepared.lastProject.text, "a prefetched decision alone is not a receipt")
	for _, kind := range []string{"matched", "pasted", "wrong call", "wrong turn", "other tool", "truncated", "partial", "waiting", "job", "rewound", "withdrawn"} {
		t.Run(kind, func(t *testing.T) {
			call := llm.ToolCall{Name: patch.ToolName, CallID: "p"}
			status := sessionstore.ToolCallStatus{TurnID: "t", CallID: "p", Status: tool.ErrorStatus(notice, 0)}
			var cuts compaction.Cuts
			switch kind {
			case "wrong call":
				status.CallID = "q"
			case "wrong turn":
				status.TurnID = "other"
			case "other tool":
				call.Name = "Bash"
			case "truncated":
				status.Status.ErrorTruncated = true
			case "partial":
				status.Status.Error = notice[:len(notice)-2]
			case "waiting":
				status.Status.WaitingFor = []operation.ID{"job"}
			case "job":
				status.Operations = []operation.Operation{{ID: "job", Status: operation.StatusFailed}}
			case "rewound":
				cuts = compaction.Cuts{{From: 1, To: 1}}
			}
			reply := sessionstore.ModelResponse{TurnID: "t", Response: llm.Response{Output: []llm.Item{{Type: llm.ItemToolCall, Data: call}}}}
			items := []sessionstore.Item{{Sequence: 1, Kind: sessionstore.ItemModelResponse, Data: reply}, {Sequence: 2, Kind: sessionstore.ItemToolCallStatus, Data: status}}
			if kind == "pasted" {
				items[1] = input(t, "user", notice)
			}
			if kind == "withdrawn" {
				in, err := messageInput(contextMessage(contextprep.WithdrawRules(), omittedRulesVersion))
				require.NoError(t, err)
				items[1].Sequence = 3
				items = []sessionstore.Item{items[0], {Sequence: 2, Kind: sessionstore.ItemInput, Data: in}, items[1]}
			}
			// A compaction sees only typed refusals present at its turn.
			h := newToolHistory()
			before := h.atTurn()
			for _, item := range items {
				if !cuts.Hides(uint64(item.Sequence)) {
					h.record("", item)
				}
			}
			wire := []llm.Item{{}, reply.Response.Output[0], {Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "p"}}}
			assert.Empty(t, h.patchResults(wire, before))
			notices := h.patchResults(wire, h.atTurn())
			if kind == "matched" || kind == "withdrawn" {
				assert.Len(t, notices, 1) // the projection enforces withdrawal
			} else {
				assert.Empty(t, notices)
			}
			s := replayPrepared(items, cuts)
			got := s.projectChange(nil, projectRules{err: os.ErrPermission})
			// A checkpoint drops most tool replies. A real refusal must
			// still have its matching call, and no other text can replace it.
			if kind != "rewound" {
				var saved resumeData
				saved.keepMetadata(items, nil)
				restored := replayPrepared(saved.Metadata, nil)
				replayed := restored.projectChange(nil, projectRules{err: os.ErrPermission})
				require.Len(t, replayed, len(got))
				for i, in := range got {
					require.Equal(t, in.Text, replayed[i].Text)
				}
			}
			if kind == "matched" {
				require.Len(t, got, 2)
				assert.Contains(t, got[0].Text, "current")
				assert.NotContains(t, got[0].Text, reviewRules)
				assert.Empty(t, s.projectChange(nil, projectRules{err: os.ErrPermission}))
			} else {
				require.Len(t, got, 1)
				assert.Empty(t, s.lastProject.text)
			}
		})
	}
}

func TestPatchRulesBoundedPendingNotices(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := &preparedState{opened: true, known: map[string]string{}}
	g := patchRules{source: ruleSource{Project: instructions.Scope{Root: root}, Workspace: root}, prepared: s, input: func() []llm.Item { return nil }}
	for _, dir := range []string{"a", "b", "c"} {
		require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, dir, "AGENTS.md"), []byte(strings.Repeat(dir, 24000)), 0o600))
		_, notice := g.check(patch.Targets{dir + "/file": filepath.Join(root, dir, "file")})
		require.Contains(t, notice, reviewRules)
		g.refusal("p", notice)(nil)
	}
	require.Len(t, s.directoryRules, 2)
	assert.NotContains(t, s.directoryRules, contextprep.DirectoryPrefix+filepath.Join(root, "a"))
	for topic := range s.directoryRules {
		assert.Contains(t, s.recent.Indices(), topic)
	}
	require.Len(t, s.withdrawRules(nil), 1)
	assert.Empty(t, s.lastProject.text)
	assert.Empty(t, s.directoryRules)
	assert.Empty(t, s.restoreDirectories(nil))
}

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
				require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(root, dir, "AGENTS.md"), []byte(strings.Repeat(dir, 24000)), 0o600))
			}
			first := task("a")
			task("b")
			if kind == "patch" {
				g := patchRules{prepared: &s, source: source, input: func() []llm.Item { return nil }}
				_, note := g.check(patch.Targets{"c/main.go": filepath.Join(root, "c/main.go")})
				require.Contains(t, note, reviewRules)
				g.refusal("p", note)(nil)
			} else {
				task("c")
			}
			topic := contextprep.DirectoryPrefix + filepath.Join(root, "a")
			assert.NotContains(t, s.recent.Indices(), topic)
			assert.NotContains(t, s.known, topic)
			visible := []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleDeveloper, Text: first[0].Text}}}
			workspace, err := source.workspaceText()
			require.NoError(t, err)
			baseline := fingerprint(contextprep.Update(contextprep.InstructionsTopic, workspace))
			guard := patchRules{prepared: &s, source: source, baseline: baseline, input: func() []llm.Item { return visible }}
			target := patch.Targets{"a/main.go": filepath.Join(root, "a/main.go")}
			check, _ := guard.check(target)
			assert.NotNil(t, check, "an evicted rule still visible in the request should not pause the patch")
			visible = nil
			_, notice := guard.check(target)
			assert.True(t, strings.HasPrefix(notice, reviewRules), "a compacted-away rule must still pause")
			messages := task("a")
			assert.True(t, len(messages) > 0 && contextprep.Topic(messages[0].Text) == topic, "an evicted rule must return on a fresh mention")
			// Loading a again evicted b. Its developer message remains in an
			// uncompacted history even though its version left the active set.
			require.NoError(t, os.Remove(filepath.Join(root, "b", "AGENTS.md")))
			messages = task("b")
			require.NotEmpty(t, messages)
			assert.Contains(t, messages[0].Text, "no longer applies")
			assert.Empty(t, task("b"))
			assert.Empty(t, task("never"))
		})
	}
}

func TestPatchRulesTruncatedInclude(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "api")
	require.NoError(t, os.Mkdir(dir, 0o700))
	policy := filepath.Join(dir, "policy.md")
	for name, text := range map[string]string{
		"AGENTS.md": "@short.md\n@nested.md",
		"short.md":  "first",
		"nested.md": "@policy.md",
		"policy.md": strings.Repeat("x", 20<<10),
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
	}
	source := ruleSource{Project: instructions.Scope{Root: root, MaxBytes: 1024}, Workspace: root}
	target := filepath.Join(dir, "main.go")
	for _, limit := range []int{1024, 840} {
		source.Project.MaxBytes = limit
		rules, err := source.nested([]string{target})
		require.NoError(t, err)
		require.Len(t, rules, 1)
		require.LessOrEqual(t, len(rules[0].Text), limit)
		text := ruleText(rules[0])
		_, warning, ok := strings.Cut(text, "Truncated at the instruction limit.")
		require.True(t, ok)
		assert.Contains(t, warning, fmt.Sprintf("%q", policy))
		updates, err := source.patchUpdates(patch.Targets{"api/main.go": target})
		require.NoError(t, err)
		require.Len(t, updates, 2)
		assert.Contains(t, updates[1].text, warning)
	}
}

func TestPatchRulesWorkspaceHiddenPolicy(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(text), 0o600))
	}
	write("AGENTS.md", "@large.md\n@policy.md")
	write("large.md", strings.Repeat("x", instructions.MaxIncludeBytes))
	write("policy.md", "first hidden policy")
	source := ruleSource{Project: instructions.Scope{Root: root}, Workspace: root}
	before, firstDisplay, err := source.workspaceSections(nil)
	require.NoError(t, err)
	require.NotContains(t, before, "first hidden policy")
	guard := patchRules{source: source, baseline: fingerprint(contextprep.Update(contextprep.InstructionsTopic, before)), input: func() []llm.Item { return nil }}
	target := filepath.Join(root, "new.go")
	targets := patch.Targets{target: target}
	check, reason := guard.check(targets)
	require.NotNil(t, check, reason)
	data, err := json.Marshal(check)
	require.NoError(t, err)
	var approved patchRuleCheck
	require.NoError(t, json.Unmarshal(data, &approved))
	require.NoError(t, approved.verify(targets))
	write("policy.md", "other hidden policy")
	after, secondDisplay, err := source.workspaceSections(nil)
	require.NoError(t, err)
	require.Equal(t, firstDisplay, secondDisplay)
	require.NotEqual(t, before, after)
	_, reason = guard.check(targets)
	require.Contains(t, reason, reviewRules)
	require.ErrorContains(t, approved.verify(targets), "Instructions changed")
	_, err = applyPatch(patchPlan{Cwd: root, Patch: "*** Begin Patch\n*** Add File: new.go\n+new\n*** End Patch", Targets: targets, Rules: &approved})
	require.ErrorContains(t, err, "Instructions changed")
	require.NoFileExists(t, target)
}

func TestPatchRulesWorkspaceLegacyVersion(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "AGENTS.md")
	require.NoError(t, os.WriteFile(path, []byte("project policy"), 0o600))
	source := ruleSource{Project: instructions.Scope{Root: root}, Workspace: root}
	_, display, err := source.workspaceSections(nil)
	require.NoError(t, err)
	legacy := currentFiles + display
	topic := contextprep.InstructionsTopic
	req := core.Request{SystemPrompt: instructions.HostPrompt("custom", display, "")}
	facts := contextprep.Facts{InstructionFiles: []string{path}}
	s := &preparedState{source: &source, opened: true, known: map[string]string{topic: fingerprint(legacy + "\x00")}}
	project := s.project(req, facts)
	assert.False(t, project.inPrompt)
	assert.Empty(t, s.baseline)
	updates := s.projectChange(nil, project)
	require.Len(t, updates, 1)
	assert.Empty(t, s.projectChange(nil, s.project(req, facts)))
	displayed := contextprep.Update(topic, legacy)
	gate := patchRules{prepared: s, source: source, input: func() []llm.Item {
		return []llm.Item{{Data: llm.Message{Role: llm.RoleDeveloper, Text: displayed}}}
	}}
	targets := patch.Targets{"new.go": filepath.Join(root, "new.go")}
	_, notice := gate.check(targets)
	require.Contains(t, notice, reviewRules)
	displayed = updates[0].Text
	check, reason := gate.check(targets)
	require.NotNil(t, check, reason)
}
