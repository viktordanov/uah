package mcp

import (
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Only the Mac binding's displayed state and image count as observations.
// Generic MCP conversion also renders structured metadata and empty images.
func (a computerInput) result(result *sdk.CallToolResult) Result {
	if result.IsError || !a.observes() {
		return convert(result)
	}
	var out Result
	var text []string
	for _, item := range result.Content {
		switch v := item.(type) {
		case *sdk.TextContent:
			text = append(text, v.Text)
		case *sdk.ImageContent:
			if len(v.Data) > 0 {
				out.Images = append(out.Images, dataURL(v.MIMEType, v.Data))
			}
		}
	}
	out.Text = a.stateText(strings.Join(text, "\n"))

	return out
}

// The first result has the private JS manual and confirmation policy in
// one block. Keep the whole block if its policy boundary ever changes.
func takeComputerPolicy(result *sdk.CallToolResult) string {
	const heading = "# Computer Use Confirmations Policy"
	for i, item := range result.Content {
		text, ok := item.(*sdk.TextContent)
		if !ok || !strings.HasPrefix(text.Text, "## Computer Use\n\nControl native apps and browsers") ||
			!strings.Contains(text.Text, "Use `cua_repl` (JavaScript)") {
			continue
		}
		result.Content = slices.Delete(result.Content, i, i+1)
		if _, policy, ok := strings.Cut(text.Text, "\n"+heading); ok {
			return heading + policy
		}

		return text.Text
	}

	return ""
}
