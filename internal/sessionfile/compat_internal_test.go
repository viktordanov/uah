package sessionfile

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The fast reader must agree with the by-type decoder for arbitrary
// session files, including those written by older importers.
func FuzzItem(f *testing.F) {
	for _, line := range []string{
		`{"type":"item","data":{"Item":{"Sequence":1,"Kind":"input","Data":"first"}}}`,
		`{"type":"operation","data":{"Operation":{"State":"output"}}}`,
		`{"type":"future","data":["unknown"]}`,
		`{"type":"item","data":{"Item":{"Sequence":2}},"data":{"Operations":[null]}}`,
		`{"TYPE":"item","DaTa":{"item":{"se_quence":2,"DATA":"λ"},"operations":[{"ID":"op"}]}}`,
		`{"type":"item","data":{"Item":{"RecordedAt":1}}}`,
		`{"type":"item","data":null}`,
		`{"type":"item"}`,
	} {
		f.Add(line)
	}
	f.Fuzz(func(t *testing.T, line string) {
		want, keep, wantErr := itemByType([]byte(line))
		got, ok, err := item([]byte(line))
		require.Equal(t, wantErr, err)
		require.Equal(t, keep, ok)
		require.Equal(t, want, got)
	})
}
