package state

import (
	"fmt"
	"slices"
	"strings"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/session"
)

// CycleMode is shift+tab: the next permission mode, read only, workspace,
// and auto in turn, then yolo when the session started with --yolo.
type CycleMode struct{}

func (s *State) cycleMode() (State, []Effect) {
	if s.SessionID == "" {
		return *s, nil // the settings come with the session
	}
	next := s.Settings.WithMode(s.Settings.Mode.Next(s.Yolo))

	return *s, []Effect{EffSetSettings{Settings: next}}
}

// modeHelp says what a permission mode lets the agent do.
func modeHelp(m approval.Mode) string {
	switch m {
	case approval.ModeReadOnly:
		return "commands read but write nothing; you approve anything more"
	case approval.ModeAuto:
		return "commands write the workspace; the auto-reviewer approves or declines the rest without asking you"
	case approval.ModeYolo:
		return "no sandbox and no approvals: commands can do anything your user can, and nothing asks first"
	case approval.ModeWorkspace:
	}

	return "commands write the workspace; you approve anything more (the auto-reviewer first)"
}

// settingsChanged shows what changed: the permission mode or adaptive
// effort when it did, else the model, effort, and fast mode, with when it
// applies, and then what else waits for the next run.
func (s *State) settingsChanged(e session.SettingsChanged) {
	prev := s.Settings
	s.Settings = e.Settings
	changed := session.ChangedFields(prev, e.Settings)
	var shown []string
	when := func(fields ...string) string {
		if c := slices.DeleteFunc(slices.Clone(fields), func(f string) bool { return !slices.Contains(changed, f) }); len(c) > 0 {
			fields = c // what this change changed decides, not what it left
		}
		shown = fields // the fields this "when" is about; any other that waits is named after
		// A live run took each field that is not waiting.
		live := e.Applied == session.AppliedLive || len(e.Waiting) > 0
		if live && !slices.ContainsFunc(fields, func(f string) bool { return slices.Contains(e.Waiting, f) }) {
			return "now"
		}

		return "from the next run"
	}
	var text string
	switch {
	case e.Settings.Mode != prev.Mode:
		text = fmt.Sprintf("%s mode: %s. Applies %s.", e.Settings.Mode.Label(), modeHelp(e.Settings.Mode), when("mode"))
	case e.Settings.AdaptiveEffort != prev.AdaptiveEffort:
		text = fmt.Sprintf("adaptive effort: %s, applies %s", AdaptiveLabel(e.Settings), when("adaptive effort"))
	default:
		fast := ""
		if e.Settings.ServiceTier != "" {
			fast = " · fast"
			if e.Settings.ServiceTier == "ultrafast" {
				fast = " · ultrafast"
			}
		}
		text = fmt.Sprintf("%s/%s · effort %s%s, applies %s", e.Settings.Provider, e.Settings.Model, e.Settings.Effort, fast, when("provider", "model", "effort", "service tier"))
	}
	if rest := slices.DeleteFunc(slices.Clone(e.Waiting), func(f string) bool { return slices.Contains(shown, f) }); len(rest) > 0 {
		text += " · waits for the next run: " + strings.Join(rest, ", ")
	}
	s.notice(session.LevelInfo, text)
	// Never fold permission or deferred changes into a save. While a
	// turn is starting, Waiting can be empty even for a next-run change.
	if s.Config == nil || prev.Mode != e.Settings.Mode || len(e.Waiting) > 0 || (s.Busy || s.Live != nil) && e.Applied != session.AppliedLive {
		return
	}
	for i, change := range s.Config.pending {
		if change.settings == e.Settings && change.timing == "" {
			s.Config.pending[i].timing = s.Items[len(s.Items)-1].Key
			break
		}
	}
}
