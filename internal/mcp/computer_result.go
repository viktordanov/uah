package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/viktordanov/uah-core/harness/operation"
)

func inlineInput(result *sdk.CallToolResult) bool {
	return result.NeedsInput() || result.InputRequests != nil || result.RequestState != ""
}

func standaloneFailure(result *sdk.CallToolResult) bool {
	return result.IsError && result.StructuredContent == nil
}

// Match the entire error before stripping a manual or converting content.
// A partial result, even alongside this notice, is not safe to retry.
func computerIdleReset(result *sdk.CallToolResult) bool {
	const notice = "Kernel state was reset after inactivity. This code was not executed. Reinitialize your imports, variables, and browser handles, then retry."
	if len(result.Content) != 1 {
		return false
	}
	text, ok := result.Content[0].(*sdk.TextContent)

	return ok && text.Text == notice
}

// Startup can fail before the app form. Never include a partial tree,
// plugin diagnostics or the trailing manual in the recovery message.
func computerStartupError(items []sdk.Content) string {
	const recovery = ". Open ChatGPT or Codex from Applications with Computer Use enabled. If already open, restart it. Send a new message to list apps. Do not retry this action automatically."
	// Startup emits a diagnostic by itself, optionally followed by
	// the first-use manual. An app tree may quote the diagnostic.
	if len(items) == 2 {
		manual, ok := items[1].(*sdk.TextContent)
		if !ok || !strings.HasPrefix(manual.Text, computerManualPrefix) {
			return ""
		}
	} else if len(items) != 1 {
		return ""
	}
	text, ok := items[0].(*sdk.TextContent)
	if !ok {
		return ""
	}
	line, _, _ := strings.Cut(text.Text, "\n")
	line = strings.TrimPrefix(strings.TrimSpace(line), "Error: ")
	line = strings.TrimPrefix(line, "Computer Use server error -10005: ")
	switch line {
	case "codex app-server exited before returning a response":
		return line + recovery
	case "Sky Computer Use native pipe startup failed":
		return "Computer Use native pipe startup failed" + recovery
	}

	return ""
}

func (c *Computer) publish(ctx context.Context, input computerInput, app observedApp, result *sdk.CallToolResult) (Result, error) {
	// A live clear can replace the model's context while the plugin
	// reads an app. Neither the old contents nor the input target belong
	// in the new context. Serialize publication with ForgetObservation.
	if input.readOnly() {
		c.consentMu.Lock()
		defer c.consentMu.Unlock()
		if err := c.checkRead(ctx); err != nil {
			c.observed = observedApp{}
			return Result{}, err
		}
	}
	// Discovery returns only app records. The manual can contain usage
	// data even after the policy heading. Confirmation rules are local
	// in the tool description, so drop the whole block here.
	if input.Action == actionListApps {
		// A failed listing can precede the first manual. Without the
		// manual, leave detection armed for the next app observation.
		before := len(result.Content)
		takeComputerPolicy(result)
		if len(result.Content) < before {
			c.receivedResult = true
		}
		if result.IsError {
			return Result{IsError: true, Text: "Computer Use could not list applications; discarded the failed result"}, nil
		}

		return discoveredApps(result), nil
	}
	var policy string
	if !c.receivedResult {
		policy = takeComputerPolicy(result)
	}
	c.receivedResult = true
	out := input.result(result)
	if input.observes() && !out.IsError {
		c.observed = input.observed(app, &out, policy)
	} else if policy != "" {
		out.Text = policy + "\n" + out.Text
	}

	return out, nil
}

// Only forward discovery fields. In particular, keep last-used timestamps,
// usage counts, diagnostics and unrelated content out of the conversation.
func discoveredApps(result *sdk.CallToolResult) Result {
	bad := Result{IsError: true, Text: "Computer Use could not read the application list"}
	if len(result.Content) != 1 {
		return bad
	}
	text, ok := result.Content[0].(*sdk.TextContent)
	type appRecord struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName,omitempty"`
		Running     *bool  `json:"isRunning,omitempty"`
	}
	var apps []appRecord
	if !ok || json.Unmarshal([]byte(text.Text), &apps) != nil || apps == nil {
		return bad
	}
	for _, app := range apps {
		if strings.TrimSpace(app.ID) == "" {
			return bad
		}
	}
	// The server may rank by usage. Break ties on all visible fields.
	rank := func(running *bool) int {
		if running == nil {
			return 0
		}
		if *running {
			return 2
		}

		return 1
	}
	slices.SortFunc(apps, func(a, b appRecord) int {
		return cmp.Or(strings.Compare(a.ID, b.ID), strings.Compare(a.DisplayName, b.DisplayName), rank(a.Running)-rank(b.Running))
	})
	data, _ := json.Marshal(apps) //nolint:errchkjson // strings and booleans only

	return Result{Text: string(data)}
}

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

const computerManualPrefix = "## Computer Use\n\nControl native apps and browsers"

// The first result has the private JS manual and confirmation policy in
// one block. Keep the whole block if its policy boundary ever changes.
func takeComputerPolicy(result *sdk.CallToolResult) string {
	const heading = "# Computer Use Confirmations Policy"
	for i, item := range result.Content {
		text, ok := item.(*sdk.TextContent)
		if !ok || !strings.HasPrefix(text.Text, computerManualPrefix) ||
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
