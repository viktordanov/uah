package session

import (
	"errors"
	"strings"
	"time"
	"unicode"
)

// NameMax is how many characters of a session name (/rename) uah keeps.
const NameMax = 80

// Renamed reports the session's new name; "" means the name was cleared
// and the first message is the title again.
type Renamed struct {
	At   time.Time
	Name string
}

func (e Renamed) OccurredAt() time.Time { return e.At }

// cmdName sets the session's name from the user's /rename.
type cmdName struct{ name string }

// errNoSidecar refuses a name a session cannot keep.
var errNoSidecar = errors.New("this session keeps no metadata, so it cannot have a name")

// CleanName is name as a session keeps it: one line, with runs of spaces
// and control characters as one space, cut to NameMax characters.
func CleanName(name string) string {
	name = strings.Join(strings.FieldsFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || !unicode.IsPrint(r)
	}), " ")
	if r := []rune(name); len(r) > NameMax {
		name = strings.TrimSpace(string(r[:NameMax]))
	}

	return name
}

// SetName names the session, shown instead of its first message wherever
// it is listed; "" clears the name. It returns the name as kept
// (CleanName) and reports it with Renamed.
func (s *Session) SetName(name string) (string, error) {
	return call[string](s, cmdName{name: name})
}

// onName runs on the loop, the sidecar's only writer in this process.
func (s *Session) onName(c cmdName) (string, error) {
	if s.sessionsDir == "" {
		return "", errNoSidecar
	}
	name := CleanName(c.name)
	if err := updateSidecar(s.sessionsDir, s.id, func(sc *Sidecar) bool {
		if sc.Name == name {
			return false
		}
		sc.Name = name

		return true
	}); err != nil {
		return "", err
	}
	s.emit(Renamed{At: time.Now(), Name: name})

	return name, nil
}
