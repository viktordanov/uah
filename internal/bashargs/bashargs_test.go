package bashargs_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/bashargs"
)

func TestDecode(t *testing.T) {
	args, err := bashargs.Decode(`{"command":"echo one","background":true,"computer_use":true,"justification":"why","workdir":"/x"}`)
	require.NoError(t, err)
	assert.Equal(t, bashargs.Args{Command: "echo one", Background: true, Desktop: true, Justification: "why"}, args)
}

// The runner reads "command" exactly and refuses a repeated name. A
// member that differs only in case is refused too: a case-insensitive
// reader would take it for the real argument.
func TestDecodeRefusesAmbiguousNames(t *testing.T) {
	for _, arguments := range []string{
		`{"command":"echo one","Command":"echo two"}`,
		`{"command":"echo one","Background":true}`,
		`{"command":"echo one","Computer_Use":true}`,
		`{"command":"echo one","MAX_OUTPUT_LENGTH":5}`,
	} {
		_, err := bashargs.Decode(arguments)
		require.ErrorIs(t, err, bashargs.ErrAmbiguous, arguments)
		assert.Empty(t, bashargs.Command(arguments), arguments)
		assert.False(t, bashargs.Background(arguments), arguments)
	}
	for _, arguments := range []string{
		`{"command":"echo one","command":"echo two"}`, `not json`, `{"command":1}`,
		`{"command":"echo one","max_output_length":0}`, `{"command":"echo one","max_output_length":"big"}`, `{"command":"echo \u0000 one"}`,
	} {
		_, err := bashargs.Decode(arguments)
		require.Error(t, err, arguments)
		assert.Empty(t, bashargs.Command(arguments), arguments)
	}
}
