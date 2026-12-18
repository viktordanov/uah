package state

import "github.com/viktordanov/uah/internal/session"

// EffRename sets the session's name; "" clears it (session.SetName).
type EffRename struct{ Name string }

func (EffRename) effect() {}

// cmdRename is /rename: with a name it names the session, alone it clears
// the name. The session cleans the name and reports it (session.Renamed).
func cmdRename(s *State, args string) []Effect {
	if args == "" && s.SessionName == "" {
		s.notice(session.LevelInfo, "This session has no name; /rename <name> names it.")

		return nil
	}

	return []Effect{EffRename{Name: args}}
}

// onRenamed keeps the session's new name and says what changed.
func (s *State) onRenamed(e session.Renamed) {
	s.SessionName = e.Name
	if e.Name == "" {
		s.notice(session.LevelInfo, "Session name cleared; the first message is its title again.")

		return
	}
	s.notice(session.LevelInfo, "Session renamed to "+e.Name)
}
