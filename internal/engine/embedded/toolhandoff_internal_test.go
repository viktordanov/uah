package embedded

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
	"github.com/viktordanov/uah-core/run/core"

	uahsession "github.com/viktordanov/uah/internal/session"
)

func TestRetryWakesIdentity(t *testing.T) {
	store, err := localfile.New(t.TempDir())
	require.NoError(t, err)
	_, err = store.Create(t.Context(), "s")
	require.NoError(t, err)
	wake := func(id string) core.UserInput {
		return core.UserInput{ID: uahsession.InjectedIDPrefix + id, Text: "<subagent_notification>identical</subagent_notification>"}
	}
	old, a, b, conflict, repeat := wake("old"), wake("a"), wake("b"), wake("conflict"), wake("repeat")
	w := &wiring{}
	require.NoError(t, w.recordInputs(t.Context(), store, "s", []core.UserInput{old}, "high"))
	stop, err := controlInput(inbox.ControlMessage{Mode: inbox.StopWhenIdle})
	require.NoError(t, err)
	require.NoError(t, store.AppendInput(t.Context(), "s", stop))
	paste := core.UserInput{ID: "user", Text: a.Text}
	report := core.UserInput{ID: "uah-report-24ac8b9b-1769-49d5-b5d0-38413385137d", Text: "review handoff"}
	notification := wake("plain")
	notification.Text = "diagnostic at private/x.go"
	other := conflict
	other.Text += "changed"
	for _, attempt := range [][]core.UserInput{{a, conflict, repeat}, {a, b, paste, other, report, notification}} {
		require.NoError(t, w.recordInputs(t.Context(), store, "s", attempt, "high"))
	}
	restored, err := store.Resume(t.Context(), "s")
	require.NoError(t, err)
	messages := []core.UserInput{old, b, a, conflict, repeat, repeat, paste, report, notification}
	retry, keep, err := retryWakes(t.Context(), store, "s", restored.ExternalInputIDs, messages)
	require.NoError(t, err)
	require.Len(t, retry, 4)
	require.Equal(t, inbox.ID(a.ID), retry[0].Data.(inbox.Input).ID)
	require.Equal(t, inbox.ID(b.ID), retry[1].Data.(inbox.Input).ID)
	require.Equal(t, inbox.ID(report.ID), retry[2].Data.(inbox.Input).ID)
	require.Equal(t, inbox.ID(notification.ID), retry[3].Data.(inbox.Input).ID)
	require.Equal(t, []core.UserInput{old, conflict, repeat, repeat, paste}, keep)
}

func TestReportInputSelection(t *testing.T) {
	task := core.UserInput{ID: "user", Text: "$triage @docs private/x.go"}
	for _, id := range []string{"uah-report-24ac8b9b-1769-49d5-b5d0-38413385137d", uahsession.InjectedIDPrefix + "alert"} {
		report := task
		report.ID = id
		require.False(t, mayNameSkill(report))
		require.True(t, mayNameSkill(task))
		require.Empty(t, taskPaths(report))
		require.Contains(t, taskPaths(task), "private/x.go")
		require.Empty(t, requestWords(core.Request{Messages: []core.UserInput{report}}, []string{"docs"}))
		want := requestWords(core.Request{Messages: []core.UserInput{task}}, []string{"docs"})
		require.NotEmpty(t, want)
		require.Equal(t, want, requestWords(core.Request{Messages: []core.UserInput{report, task}}, []string{"docs"}))
	}
}

func TestHookContextDiscovery(t *testing.T) {
	const prompt = "docs"
	const full = prompt + "\n\nother $triage private/x.go"
	m := core.UserInput{ID: "uah-submitted-4-9734e6f4-b6fc-4dcf-9709-3b46bb28d760", Text: full}
	servers := []string{"docs", "other"}
	require.Equal(t, requestWords(core.Request{Prompt: prompt}, servers), requestWords(core.Request{Messages: []core.UserInput{m}}, servers))
	require.False(t, mayNameSkill(m))
	require.Empty(t, taskPaths(m))
	var tr transcript
	tr.observe(core.UserMessage{ID: m.ID, Text: full})
	tr.observe(core.UserMessage{ID: "uah-report-24ac8b9b-1769-49d5-b5d0-38413385137d", Text: "private/x.go"})
	entries := tr.snapshot().Entries
	require.Len(t, entries, 1)
	require.Equal(t, prompt, entries[0].Text)
	for _, bad := range []string{"uah-submitted-5-x", "uah-submitted-100-x", "uah-submitted-a-x", "uah-submitted--2-x"} {
		require.Empty(t, uahsession.UserText(bad, full))
	}
}
