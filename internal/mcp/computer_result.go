package mcp

import (
	"slices"
	"strings"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/viktordanov/uah-core/harness/operation"
)

// Only the Mac binding's displayed state and image count as observations.
// Generic MCP conversion also renders structured metadata and empty images.
func (a computerInput) result(result *sdk.CallToolResult) Result {
	if !a.observes() {
		return convert(result)
	}
	if result.IsError {
		return Result{IsError: true, Text: a.observationError(result.Content)}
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

const captureFailure = "desktop observation failed. Inspect or capture this app again"

// The plugin appends its diagnostic after any partial state. Discard
// preliminary trees, structured content and images from failed captures.
func (a computerInput) observationError(items []sdk.Content) string {
	// Only screenshot emits no app text after its marker. A combined
	// capture may emit a partial tree there, just like plain inspection.
	if len(items) == 0 || a.Action != actionScreenshot || a.boundary == "" {
		return captureFailure
	}
	last, ok := items[len(items)-1].(*sdk.TextContent)
	if !ok {
		return captureFailure
	}
	diagnostic := last.Text
	// getApp may fail after emitting a tree but before the marker.
	_, suffix, found := strings.Cut(diagnostic, a.boundary)
	if found {
		diagnostic = suffix
	} else if !slices.ContainsFunc(items[:len(items)-1], func(item sdk.Content) bool {
		text, ok := item.(*sdk.TextContent)
		return ok && strings.Contains(text.Text, a.boundary)
	}) {
		return captureFailure
	}
	if strings.TrimSpace(diagnostic) == "" {
		return captureFailure
	}

	return strings.TrimSpace(diagnostic)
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

// Remote jobs bound the final text, including the confirmation policy.
// A partial tree is not a baseline for incremental accessibility updates.
func (a computerInput) observed(app observedApp, out *Result, policy string) observedApp {
	tree := strings.TrimSpace(out.Text) != ""
	if a.Action == actionCombined && (!tree || len(out.Images) == 0) {
		*out = Result{IsError: true, Text: "The desktop plugin returned an incomplete capture. Inspect or capture this app again before sending input."}
	} else if !tree && len(out.Images) == 0 {
		out.IsError = true
		out.Text = "The desktop plugin returned no app state. Inspect or capture this app before sending input."
	}
	if policy != "" {
		out.Text = policy + "\n" + out.Text
	}
	if out.IsError {
		return observedApp{}
	}
	app.name = a.App
	app.hasTree = tree && utf8.RuneCountInString(out.Text) <= operation.DefaultMaxOutputLength

	return app
}
