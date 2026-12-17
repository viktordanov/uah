package state_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uah/internal/tui/state"
)

// TestEscaped: controls and bidi overrides show as escapes that no
// written text can imitate, and ordinary text, backslashes included, is
// unchanged.
func TestEscaped(t *testing.T) {
	for in, want := range map[string]string{
		`grep -E 'a\tb' \; ls`:      `grep -E 'a\tb' \; ls`,
		"line one\n\tline two":      "line one\n\tline two",
		"bell\x07 esc\x1b[2J":       "bell␇ esc␛[2J",
		"del\x7f csi\u009b":           "del␡ csi⟨U+009B⟩",
		"rlo‮ iso⁦":                 "rlo⟨U+202E⟩ iso⟨U+2066⟩",
		"picture ␇ angle ⟨x⟩":       "picture ⟨U+2407⟩ angle ⟨U+27E8⟩x⟨U+27E9⟩",
		`literal \x07 and ⟨U+0007⟩`: `literal \x07 and ⟨U+27E8⟩U+0007⟨U+27E9⟩`,
	} {
		assert.Equal(t, want, state.Escaped(in), "%q", in)
	}
	assert.NotEqual(t, state.Escaped("a\x07"), state.Escaped("a␇"))
	assert.NotEqual(t, state.Escaped("a‮"), state.Escaped("a⟨U+202E⟩"))
}
