package state_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

func TestReduce_ShiftTabCyclesThePermissionMode(t *testing.T) {
	tests := []struct {
		from, want approval.Mode
		sandbox    string
		yolo       bool
	}{
		{from: approval.ModeWorkspace, want: approval.ModeAuto, sandbox: "workspace-write"},
		{from: approval.ModeAuto, want: approval.ModeReadOnly, sandbox: "read-only"},
		{from: approval.ModeReadOnly, want: approval.ModeWorkspace, sandbox: "workspace-write"},
		{from: "", want: approval.ModeAuto, sandbox: "workspace-write"},
		{from: approval.ModeAuto, want: approval.ModeYolo, sandbox: "danger-full-access", yolo: true},
		{from: approval.ModeYolo, want: approval.ModeReadOnly, sandbox: "read-only", yolo: true},
	}
	for _, tt := range tests {
		t.Run(string(tt.from)+map[bool]string{true: " with --yolo"}[tt.yolo], func(t *testing.T) {
			s, _ := apply(opened(), session.SettingsChanged{Settings: settings().WithMode(tt.from)})
			if tt.from == "" {
				s = opened()
			}
			s.Yolo = tt.yolo

			_, effects := apply(s, state.CycleMode{})

			require.Len(t, effects, 1)
			next := effects[0].(state.EffSetSettings).Settings
			assert.Equal(t, tt.want, next.Mode)
			assert.Equal(t, tt.sandbox, next.Sandbox)
			assert.Equal(t, s.Settings.Model, next.Model, "only the mode changes")
		})
	}
}

func TestReduce_ModeChangeNotice(t *testing.T) {
	s, _ := apply(opened(), session.SettingsChanged{Settings: settings().WithMode(approval.ModeAuto), Applied: session.AppliedLive})

	assert.Equal(t, approval.ModeAuto, s.Settings.Mode)
	last := s.Items[len(s.Items)-1]
	assert.Contains(t, last.Text, "auto mode: commands write the workspace; the auto-reviewer approves or declines the rest without asking you. Applies now.")
}

// TestReduce_SettingsNoticeNamesWhatWaits: the notice says what applies now
// and what waits for the next run, field by field.
func TestReduce_SettingsNoticeNamesWhatWaits(t *testing.T) {
	base := settings().WithMode(approval.ModeReadOnly)
	s, _ := apply(opened(), session.SettingsChanged{Settings: base})
	waiting := base.WithMode(approval.ModeWorkspace)
	s, _ = apply(s, session.SettingsChanged{Settings: waiting, Applied: session.AppliedNextRun})
	assert.Contains(t, s.Items[len(s.Items)-1].Text, "Applies from the next run.", "a mode chosen while the run starts")

	effort := waiting
	effort.Effort = "low"
	s, _ = apply(s, session.SettingsChanged{Settings: effort, Applied: session.AppliedLive, Waiting: []string{"mode"}})
	text := s.Items[len(s.Items)-1].Text
	assert.Contains(t, text, "effort low, applies now", "the effort went live")
	assert.Contains(t, text, "waits for the next run: mode", "the mode did not")

	mixed := effort.WithMode(approval.ModeAuto)
	mixed.Model = "gpt-6.3-astra"
	s, _ = apply(s, session.SettingsChanged{Settings: mixed, Applied: session.AppliedNextRun, Waiting: []string{"model"}})
	text = s.Items[len(s.Items)-1].Text
	assert.Contains(t, text, "auto mode", "a mode the run took")
	assert.Contains(t, text, "Applies now.")
	assert.Contains(t, text, "waits for the next run: model")

	fast := mixed
	fast.ServiceTier = "priority"
	s, _ = apply(s, session.SettingsChanged{Settings: fast, Applied: session.AppliedLive, Waiting: []string{"model"}})
	text = s.Items[len(s.Items)-1].Text
	assert.Contains(t, text, "applies now", "the fast mode went live")
	assert.Contains(t, text, "waits for the next run: model", "the model of the same notice did not")
}
