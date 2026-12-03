package render

import (
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
)

// TestViewBand: the band names the path from the main agent's child down
// to the viewed agent, at depth 1 and 2, with the keys at the right end.
// Narrower, the keys go first, then the path keeps its last name, then the
// words are cut; the band always fills the width.
func TestViewBand(t *testing.T) {
	back := []string{"ctrl+o back to main"}
	up := []string{"ctrl+o back to main", "alt+← up to Ada"}
	for _, tc := range []struct {
		path []string
		keys []string
		w    int
		want string
	}{
		{[]string{"Ada"}, back, 80, " AGENT VIEW · Ada                                           ctrl+o back to main "},
		{[]string{"Ada", "Rex"}, up, 80, " AGENT VIEW · Ada › Rex                   ctrl+o back to main · alt+← up to Ada "},
		{[]string{"Ada", "Rex"}, up, 60, " AGENT VIEW · Ada › Rex                 ctrl+o back to main "},
		{[]string{"Ada", "Rex"}, up, 40, " AGENT VIEW · Ada › Rex                 "},
		{[]string{"Ada", "Rex"}, up, 23, " AGENT VIEW · Rex      "},
		{[]string{"Ada"}, back, 12, " AGENT VIEW…"},
		{[]string{"Ada"}, nil, 30, " AGENT VIEW · Ada             "},
	} {
		got := amber.viewBand(tc.path, tc.keys, tc.w)
		assert.Equal(t, tc.want, ansi.Strip(got), "%v at %d", tc.path, tc.w)
		assert.Equal(t, tc.w, ansi.StringWidth(got))
	}
}
