package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/operation"

	"github.com/viktordanov/uah/internal/approval"
)

func TestComputerMacActions(t *testing.T) {
	for _, tc := range []struct{ args, tool, method, detail string }{
		{`"action":"drag","x":0,"y":101,"to_x":120,"to_y":5`, "drag", `drag([0,101],[120,5])`, "(120,5)"},
		{`"action":"scroll","element":0,"direction":"down","pages":0.25`, "scroll", `scroll(0,"down",0.25)`, "0.25"},
		{`"action":"scroll","x":0,"y":11,"direction":"left"`, "scroll", `scroll([0,11],"left",1)`, "left"},
		{`"action":"click","x":2,"y":0,"button":"right","count":2,"modifiers":"shift","duration_ms":125`, "click", `click([2,0],`, "right"},
		{`"action":"key","text":"CMD+T","duration_ms":30000`, "press_key", `pressKey("super+t",{"durationMs":30000})`, "30000"},
		{`"action":"paste","text":"<b>Hi</b>","format":"html"`, "paste", `paste("\u003cb\u003eHi\u003c/b\u003e",{"format":"html"})`, "<b>Hi</b>"},
		{`"action":"select_text","element":4,"text":"word","prefix":"a","suffix":"!","selection_type":"cursor_after"`, "select_text", `selectText(4,"word",`, "cursor_after"},
		{`"action":"set_value","element":2,"value":""`, "set_value", `setValue(2,"")`, `""`},
		{`"action":"perform_secondary_action","element":5,"name":"Show Menu"`, "perform_secondary_action", `performSecondaryAction(5,"Show Menu")`, "Show Menu"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			args := json.RawMessage(`{"app":"Fixture",` + tc.args + `}`)
			var a computerInput
			prompt, steps, err := a.prepare(args, observedApp{})
			require.NoError(t, err)
			require.Len(t, steps, 1)
			require.Contains(t, steps[0], tc.method)
			require.Contains(t, prompt, tc.detail)
			if a.Action == "click" {
				for _, s := range []string{"shift", "125", "2"} {
					require.Contains(t, prompt, s)
				}
				require.Contains(t, steps[0], `"clickCount":2`)
			}
			if a.Action == "select_text" {
				require.Contains(t, prompt, `"a"`)
				require.Contains(t, prompt, `"!"`)
				require.Contains(t, steps[0], `"selectionType":"cursor_after"`)
			}
			c := NewComputer(t.Context(), "session", func(context.Context, approval.Prompt) approval.Answer { return approval.Decline }, nil)
			defer c.Close()
			c.launch = func() (*computerLaunch, error) { panic("unapproved input reached runtime") }
			_, err = c.Call(t.Context(), args)
			require.ErrorContains(t, err, "inspect")
			c.observed = observedApp{name: "Fixture", access: approval.ComputerAccess{ID: "org.fixture"}}
			_, err = c.Call(t.Context(), args)
			require.ErrorContains(t, err, "not approved")
			req := &sdk.ElicitParams{Mode: "form", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}}, Meta: sdk.Meta{"connector_id": "computer-use", "codex_approval_kind": "mcp_tool_call", "tool_name": tc.tool, "tool_params": map[string]any{"app": "org.fixture"}}}
			require.Equal(t, "org.fixture", appPermission(a.Action, req).ID)
			req.Meta["tool_name"] = "get_app_state"
			require.Empty(t, appPermission(a.Action, req).ID)
		})
	}
}

func TestComputerRejectsInvalidActions(t *testing.T) {
	for _, args := range []string{
		`"action":"click","element":1,"count":5,"duration_ms":30000`,
		`"action":"click","element":1,"count":2147483647`,
		`"action":"drag","x":1,"y":1,"to_y":0`, `"action":"drag","x":0,"y":0,"to_x":0,"to_y":-1`,
		`"action":"click","element":1,"count":0`, `"action":"click","element":1,"button":"back"`, `"action":"click","element":1,"duration_ms":30001`,
		`"action":"key","text":"a","duration_ms":-1`, `"action":"type","text":"x","duration_ms":1`,
		`"action":"scroll","direction":"left"`, `"action":"scroll","direction":"side","element":0`, `"action":"scroll","direction":"up","pages":0,"element":0`,
		`"action":"set_value","element":1`, `"action":"set_value","element":1,"value":null`, `"action":"select_text","text":"a","element":1,"selection_type":"bad"`,
		`"action":"perform_secondary_action","element":1,"name":" "`, `"action":"paste","text":"hello","format":"rtf"`, `"action":"inspect","text":"ignored"`,
	} {
		var a computerInput
		_, _, err := a.prepare(json.RawMessage(`{"app":"Fixture",`+args+`}`), observedApp{})
		require.Error(t, err, args)
	}
}

func TestComputerCombinedObservation(t *testing.T) {
	var a computerInput
	_, steps, err := a.prepare(json.RawMessage(`{"app":"Fixture","action":"inspect_screenshot"}`), observedApp{})
	require.NoError(t, err)
	require.True(t, a.observes())
	require.Len(t, steps, 1)
	require.Contains(t, steps[0], "getAXStateAndScreenshot")
	require.NotContains(t, steps[0], "getScreenshot()")
	require.NotEmpty(t, a.boundary)
	out := a.result(&sdk.CallToolResult{Content: []sdk.Content{
		&sdk.TextContent{Text: "old tree" + a.boundary + "new tree"},
		&sdk.ImageContent{MIMEType: "image/png", Data: []byte("png")},
	}})
	app := a.observed(observedApp{}, &out, "")
	require.False(t, out.IsError)
	require.Equal(t, "new tree", out.Text)
	require.Len(t, out.Images, 1)
	require.Equal(t, "Fixture", app.name)
	require.True(t, app.hasTree)
}

func TestComputerActionFields(t *testing.T) {
	fields := computerFields()
	used := map[string]bool{"app": true}
	for name, spec := range computerActions {
		for _, keys := range [][]string{spec.required, spec.optional} {
			for _, key := range keys {
				require.NotNil(t, fields[key], "missing schema for %s.%s", name, key)
				used[key] = true
			}
		}
	}
	for key := range fields {
		require.True(t, used[key], "unused field %s", key)
	}
}

func TestComputerDiffNeedsDeliveredTree(t *testing.T) {
	for _, prior := range []observedApp{{}, {name: "Fixture"}, {name: "Other", hasTree: true}, {name: "Fixture", hasTree: true}} {
		var a computerInput
		_, code, err := a.prepare(json.RawMessage(`{"action":"inspect","app":"Fixture","diff":true}`), prior)
		require.NoError(t, err)
		if prior.name == "Fixture" && prior.hasTree {
			require.Contains(t, code[0], "disableDiffing:false")
		} else {
			require.Contains(t, code[0], "disableDiffing:true")
		}
	}
}

func TestComputerTruncatedBaseline(t *testing.T) {
	a := computerInput{Action: actionInspect, App: "Fixture"}
	for _, size := range []int{100, operation.DefaultMaxOutputLength - 1, operation.DefaultMaxOutputLength + 1} {
		out := Result{Text: strings.Repeat("界", size)}
		app := a.observed(observedApp{}, &out, "policy")
		_, truncated := operation.BoundOutput(out.Text, operation.DefaultMaxOutputLength)
		require.Equal(t, !truncated, app.hasTree)
	}
}
