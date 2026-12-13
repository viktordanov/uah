package compaction_test

import (
	"context"
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/patch"
)

type noticeRemote struct{}

func (noticeRemote) CompactRemote(context.Context, []llm.Item) (jsontext.Value, llm.Usage, error) {
	return jsontext.Value(`{"type":"compaction","encrypted_content":"opaque"}`), llm.Usage{}, nil
}

func TestPatchNoticeProjection(t *testing.T) {
	t.Parallel()
	directory := contextprep.DirectoryPrefix + "api"
	old := contextprep.Update(directory, "old")
	embedded := contextprep.Update(contextprep.SandboxTopic, "this is just quoted text")
	fresh := contextprep.Update(directory, "new\n\n"+embedded)
	project := contextprep.Update(contextprep.InstructionsTopic, "project")
	text := "paused\n\n" + fresh + "\n\n" + project
	n := compaction.PatchNotice{Call: 2, Result: 3, Source: "receipt", Sizes: []int{len(fresh), len(project)}}
	n.Hash = n.Digest(text)
	apply := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "p", Name: patch.ToolName}}
	input := []llm.Item{msg(llm.RoleSystem, "system"), msg(llm.RoleDeveloper, old), apply, result("p", text), msg(llm.RoleAssistant, "done")}
	env := compaction.Env{Window: 100000, Remote: noticeRemote{}}
	summarize := func(in []llm.Item, notices ...compaction.PatchNotice) compaction.Record {
		t.Helper()
		rec, err := (compaction.Automatic{}).Compact(t.Context(), compaction.Request{Input: in, Notices: notices, Trigger: compaction.TriggerManual}, env)
		require.NoError(t, err)
		require.NotEmpty(t, rec.Remote)
		return rec
	}
	view := func(in []llm.Item, rec compaction.Record) []string {
		t.Helper()
		got, err := compaction.Apply(in, rec)
		require.NoError(t, err)
		var out []string
		for _, it := range got {
			if m, ok := it.Data.(llm.Message); ok && m.Role == llm.RoleDeveloper {
				out = append(out, m.Text)
			}
		}
		return out
	}
	rec := summarize(input, n)
	assert.Equal(t, []string{fresh, project}, view(input, rec))
	repeated := msg(llm.RoleDeveloper, fresh)
	pending := msg(llm.RoleUser, "continue")
	actual := append(input, repeated, pending)
	assert.Equal(t, []string{fresh, project}, view(actual, rec))
	assert.Equal(t, repeated, actual[len(input)], "do not change the durable history")
	assert.Equal(t, []string{fresh, project, fresh}, view(append(input, pending, repeated), rec))
	back := append(input, input[1], repeated, pending)
	assert.Equal(t, []string{fresh, project, old, fresh}, view(back, rec))
	assert.Equal(t, []string{old}, view(input, summarize(input)))
	changed := append([]llm.Item(nil), input...)
	changed[3] = result("p", text+" changed")
	assert.Equal(t, []string{old}, view(changed, rec))
	copy := n
	copy.Sizes = []int{len(fresh) + 2 + len(project)}
	assert.Empty(t, summarize(input, copy).Notices)
	copy.Sizes = []int{len(fresh), len(project) + 1}
	copy.Hash = copy.Digest(text)
	assert.Empty(t, summarize(input, copy).Notices)
	for _, other := range []llm.Item{call("p"), msg(llm.RoleUser, text)} {
		changed[2], changed[3] = other, input[3]
		assert.Empty(t, summarize(changed, n).Notices)
	}
	withdraw := contextprep.WithdrawRules()
	paused := []llm.Item{input[0], input[1], apply, msg(llm.RoleDeveloper, withdraw), input[3], input[4]}
	n.Result = 4
	assert.Equal(t, []string{withdraw}, view(paused, summarize(paused, n)))
	later := contextprep.Update(directory, "latest version")
	in := append(input, msg(llm.RoleDeveloper, later), msg(llm.RoleAssistant, "done"))
	n.Result = 3
	assert.Equal(t, []string{project, later}, view(in, summarize(in, n)))
	for _, shape := range []compaction.ElideShape{compaction.ShapeStub, compaction.ShapeDelete} {
		in := append(input, call("old"), result("old", strings.Repeat("x", 8192)), call("last"), result("last", "ok"))
		env.Limit = 90_000
		env.Settings.Elision = compaction.Elision{AfterCalls: 1, Shape: shape}
		pass, err := (compaction.Automatic{}).Compact(t.Context(), compaction.Request{Input: in, Notices: []compaction.PatchNotice{n}, Trigger: compaction.TriggerAuto}, env)
		require.NoError(t, err)
		assert.Equal(t, []string{"old"}, pass.Hidden())
	}
}
