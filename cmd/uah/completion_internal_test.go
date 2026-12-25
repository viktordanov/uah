package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

// Check every command, including future ones. A session option or list
// filter must never appear just because an ancestor accepts it.
func TestCompletionStaysWithinCommand(t *testing.T) {
	original := os.Args
	t.Cleanup(func() { os.Args = original })
	var check func(*cli.Command, string)
	check = func(cmd *cli.Command, path string) {
		if cmd.SkipFlagParsing {
			return
		}
		t.Run(path, func(t *testing.T) {
			var out bytes.Buffer
			app := newApp()
			app.Writer = &out
			os.Args = append(strings.Fields(path), "--", completeFlag)
			require.NoError(t, app.Run(t.Context(), os.Args))
			leaf := app
			for _, name := range strings.Fields(path)[1:] {
				leaf = leaf.Command(name)
			}
			allowed := map[string]bool{}
			for _, f := range leaf.VisibleFlags() {
				allowed["--"+f.Names()[0]] = true
			}
			require.NotEmpty(t, out.String())
			for line := range strings.Lines(out.String()) {
				name, _, _ := strings.Cut(line, ":")
				assert.Contains(t, allowed, name)
			}
		})
		for _, sub := range cmd.Commands {
			check(sub, path+" "+sub.Name)
		}
	}
	root := newApp()
	check(root, root.Name)
}
