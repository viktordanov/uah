package session

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const usageHeader = `{"type":"session","data":{"Version":2,"Session":{"ID":"example","CreatedAt":"2026-01-02T03:04:05Z"}}}` + "\n"
const usageExtras = `"items":{"msg":{"input_tokens":42}}`

func usageEvent(attribution string) string {
	return `{"Sequence":1,"Kind":"model_response","Data":{"Response":{"Usage":{"InputTokens":9,"Raw":{"other":{"items":9007199254740993},"attribution":{` + attribution + `},"cost":1.2300e+5}}}}}` + "\n"
}

func usageHistory(attribution string) string {
	return usageHeader + `{"type":"item","data":{"Item":` + strings.TrimSuffix(usageEvent(attribution), "\n") + "}}\n"
}

func TestUsageCut(t *testing.T) {
	t.Parallel()
	const other = `"request_fields":{"tools":{"input_tokens":7}}`
	for _, tt := range []struct{ in, out string }{
		{usageExtras, ""},
		{usageExtras + "," + other, other},
		{other + ", " + usageExtras, other},
		{other + ", " + usageExtras + `, "spare":true`, other + `, "spare":true`},
		{` "it\u0065ms" : {"a":[{"text":"🤣, ] }"}]} , ` + other, " " + other},
		{`"items":["not a map"]`, `"items":["not a map"]`},
		{`"items":null`, `"items":null`},
		{`"else":{"items":{}}`, `"else":{"items":{}}`},
		{other, other},
	} {
		for _, id := range []string{"", "example"} {
			j := usageJournal{id: id}
			encode := usageEvent
			if id != "" {
				encode = usageHistory
			}
			var out bytes.Buffer
			for line := range strings.SplitAfterSeq(encode(tt.in), "\n") {
				if line == "" {
					continue
				}
				c, err := j.cut([]byte(line))
				require.NoError(t, err, tt.in)
				out.WriteString(line[:c.start])
				out.WriteString(line[c.end:])
			}
			require.Equal(t, encode(tt.out), out.String())
		}
	}
}

func TestUsageCutRejectsAmbiguousInput(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{usageEvent(usageExtras + "," + usageExtras), usageEvent(usageExtras + `,"it\u0065ms":{}`), usageEvent(usageExtras) + "{}", usageEvent(`"items":{`)} {
		_, err := new(usageJournal).cut([]byte(bad))
		require.ErrorIs(t, err, errUsageRecord)
	}
	otherField := strings.Replace(usageEvent(usageExtras), "attribution", "Attribution", 1)
	otherCut, err := new(usageJournal).cut([]byte(otherField))
	require.NoError(t, err)
	require.Zero(t, otherCut)
	lookalike := strings.Replace(usageEvent(usageExtras), "Usage", "U_sage", 1)
	otherCut, err = new(usageJournal).cut([]byte(lookalike))
	require.NoError(t, err)
	require.Zero(t, otherCut)
	notModel := strings.Replace(usageEvent(usageExtras), "model_response", "input", 1)
	c, err := new(usageJournal).cut([]byte(notModel))
	require.NoError(t, err)
	require.Zero(t, c)
}
