package persistent_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/persistent"
)

var budget = persistent.Budget{Instructions: "Check the report.", DeadlineTemplate: "The task deadline is {{ deadline }}.", Duration: 24 * time.Hour, Refresh: 12 * time.Hour}

// TestMessages: the messages are Codex's, byte for byte
// (persistent_mode.rs and its tests at d5532b08a1).
func TestMessages(t *testing.T) {
	t.Parallel()
	deadline := time.Date(2026, 12, 13, 9, 30, 0, 0, time.FixedZone("CET", 3600))
	assert.Equal(t, "2026-12-13 08:30:00 UTC", persistent.FormatDeadline(deadline))
	assert.Equal(t, "<persistent_mode>\nBe persistent.\n</persistent_mode>", persistent.ModeMessage("Be persistent.", false))
	assert.Equal(t, "<persistent_mode>\n"+persistent.ReplacementNotice+"\n\nBe persistent.\n</persistent_mode>", persistent.ModeMessage("Be persistent.", true))
	assert.Equal(t, "<persistent_mode>\nThe previously provided persistent-mode instructions no longer apply.\n</persistent_mode>", persistent.RemovalMessage())
	assert.Equal(t, "<developer_instructions>Check the report.</developer_instructions>\n\nThe task deadline is 2026-12-13 08:30:00 UTC.", budget.Message(deadline))
	assert.Equal(t, "<developer_instructions>The task deadline is 2026-12-13 08:30:00 UTC. This replaces the previous task deadline.</developer_instructions>", budget.Renewal(deadline))
}

func TestParse(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 13, 8, 30, 0, 0, time.UTC)
	for _, c := range []struct {
		text string
		kind persistent.Kind
		body string
	}{
		{persistent.ModeMessage("Be persistent.", false), persistent.KindMode, "Be persistent."},
		{persistent.ModeMessage("Be persistent.", true), persistent.KindMode, "Be persistent."},
		{persistent.RemovalMessage(), persistent.KindRemoved, ""},
		{budget.Message(at), persistent.KindBudget, "Check the report."},
		{budget.Renewal(at), persistent.KindRenewal, ""},
		{persistent.BudgetOffNotice, persistent.KindBudgetOff, ""},
		{"<persistent_mode>\nno end", persistent.KindNone, ""},
		{"<developer_instructions>a hook's text", persistent.KindNone, ""},
		{"hello", persistent.KindNone, ""},
	} {
		kind, body := persistent.Parse(c.text)
		assert.Equal(t, c.kind, kind, c.text)
		assert.Equal(t, c.body, body, c.text)
	}
}

// TestKept: a compaction keeps Codex's full form, as a fresh context
// renders it: the instructions without the replacement notice, and the
// last budget with the renewed deadline
// (fresh_window_restores_full_instructions_with_the_renewed_deadline).
func TestKept(t *testing.T) {
	t.Parallel()
	monday, tuesday := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	on := []string{"other", persistent.ModeMessage("old", false), budget.Message(monday), persistent.ModeMessage("new", true), budget.Renewal(tuesday)}
	assert.Equal(t, []string{persistent.ModeMessage("new", false), budget.Message(tuesday)}, persistent.Kept(on))

	off := append(on, persistent.RemovalMessage(), persistent.BudgetOffNotice)
	assert.Empty(t, persistent.Kept(off))
	assert.Empty(t, persistent.Kept([]string{"other"}))
}

// TestAdapt_Catalog: gpt-6.3-astra's texts in the bundled catalog name no
// Codex tool that uah lacks once adapted, and keep the rest.
func TestAdapt_Catalog(t *testing.T) {
	t.Parallel()
	m, ok := models.Bundled(models.ProviderCodex).Metadata("gpt-6.3-astra")
	require.True(t, ok)
	p, ok := m.PersistentMode()
	require.True(t, ok)
	require.NotNil(t, p.Budget)
	mode := persistent.Adapt(p.Instructions, &persistent.Budget{Instructions: p.Budget.Instructions, DeadlineTemplate: p.Budget.DeadlineTemplate, Duration: time.Duration(p.Budget.BudgetSeconds) * time.Second})

	for _, gone := range []string{"update_up_next", "Up Next", "send_message_to_user_async", "{{"} {
		assert.NotContains(t, mode.Instructions, gone)
	}
	assert.Contains(t, mode.Instructions, "use commentary to deliver answers while useful work remains")
	assert.Contains(t, mode.Instructions, "You are now in persistent mode for this session")
	assert.Equal(t, 319, len(p.Instructions)-len(mode.Instructions), "only the adapted sentences changed")
	assert.NotContains(t, mode.Budget.Instructions, "clock.curr_time")
	assert.Contains(t, mode.Budget.Instructions, "run `date -u`")
}

// TestAdapt_BuiltInPlaceholders: Codex's own placeholders, which its
// built-in template has, get Codex's values for a session without the
// tools.
func TestAdapt_BuiltInPlaceholders(t *testing.T) {
	t.Parallel()
	mode := persistent.Adapt("  through both `{{ async_message_tool }}` and `final`; describe the action{{ approval_request_channel }} first.\n", nil)
	assert.Equal(t, "through both `commentary` and `final`; describe the action first.", mode.Instructions)
	assert.Nil(t, mode.Budget)
}
