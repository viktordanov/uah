package state

import "path/filepath"

// WindowTitle is the terminal's title: yolo mode, the session's state, its
// workspace's name, and its name (/rename), such as "uah · yolo · working ·
// api · fix login". It is "" when Title is off, and "uah" before a session
// opens.
func (s State) WindowTitle() string {
	if !s.Title {
		return ""
	}
	title := "uah"
	if s.Settings.Mode.AsksNoOne() {
		title += " · yolo"
	}
	switch {
	case len(s.Approvals) > 0:
		title += " · approve?"
	case len(s.Questions) > 0:
		title += " · answer?"
	case s.Busy:
		title += " · working"
	}
	if s.Settings.Workspace != "" {
		title += " · " + filepath.Base(s.Settings.Workspace)
	}
	if s.SessionName != "" {
		title += " · " + s.SessionName
	}

	return title
}
