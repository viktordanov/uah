package mcp

import (
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func discoveryReply(texts ...string) *sdk.CallToolResult {
	result := &sdk.CallToolResult{}
	for _, text := range texts {
		result.Content = append(result.Content, &sdk.TextContent{Text: text})
	}

	return result
}

func TestComputerDiscoveryGuidance(t *testing.T) {
	const list = `[{"id":"a"}]`
	for _, manual := range []string{freshManual, strings.Split(freshManual, "# Computer Use Confirmations Policy")[0]} {
		c := &Computer{lifetime: t.Context()}
		out, err := c.publish(t.Context(), computerInput{Action: actionListApps}, observedApp{}, discoveryReply(manual+`{"useCount":12,"lastUsedDate":"private"}`, list))
		require.NoError(t, err)
		require.Equal(t, Result{Text: list}, out)
	}
}
