package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/viktordanov/uah/internal/approval"
)

// Computer holds one lazy, serial connection per run, including the
// plugin's current app and element IDs. It never retries input actions.
type Computer struct {
	sessionID, turnID string
	confirm           approval.Ask
	launch            func() (*computerLaunch, error)
	runtime           *computerLaunch
	lifetime          context.Context
	stop              context.CancelFunc
	usedApp           bool
	observed          string // app binding whose last observation reached the model
	mu                sync.Mutex
	closed            bool
	client            *sdk.ClientSession
	active            atomic.Pointer[computerCall]
}

type computerCall struct {
	ctx      context.Context
	action   string
	prompt   approval.Prompt
	mu       sync.Mutex
	approved string
}

func NewComputer(run context.Context, sessionID string, confirm approval.Ask, changeable func(string) bool) *Computer {
	lifetime, stop := context.WithCancel(run)
	return &Computer{
		sessionID: sessionID, turnID: uuid.NewString(), confirm: confirm,
		lifetime: lifetime, stop: stop,
		launch: func() (*computerLaunch, error) { return computerTransport(changeable) },
	}
}

func (c *Computer) Call(ctx context.Context, args json.RawMessage) (Result, error) {
	if !c.mu.TryLock() {
		return Result{}, errors.New("computer use is busy; issue one action at a time")
	}
	defer c.mu.Unlock()
	if c.closed || c.confirm == nil || ctx.Err() != nil || c.lifetime.Err() != nil {
		return Result{}, errors.New("computer use stopped")
	}
	ctx, cancelCall := context.WithCancel(ctx)
	defer cancelCall()
	stop := context.AfterFunc(c.lifetime, cancelCall) //nolint:contextcheck // the job and the enclosing run can each be canceled
	defer stop()
	var input computerInput
	command, code, err := input.prepare(args)
	if err != nil {
		return Result{}, err
	}
	observing := input.Action == actionInspect || input.Action == actionScreenshot
	if observing {
		// getApp may bind successfully before a screenshot fails. Never
		// authorize input from the REPL binding alone, even for the same app.
		c.observed = ""
	} else if input.App != "" && input.App != c.observed {
		return Result{}, errors.New("inspect this app successfully in the current run before sending input")
	}
	prompt := approval.Prompt{Command: command, Input: args}
	// Discovery has no target and the plugin doesn't elicit for it.
	if input.App == "" {
		prompt.Justification = "Share the Mac application list with the model."
		if c.confirm(ctx, prompt) != approval.Approve || ctx.Err() != nil {
			return Result{}, errors.New("computer use not approved; stop and ask the user how to proceed")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if c.client == nil {
		launch, err := c.launch()
		if err != nil {
			return Result{}, err
		}
		client := sdk.NewClient(implementation, &sdk.ClientOptions{ElicitationHandler: c.elicit})
		c.client, err = client.Connect(ctx, launch.transport, &sdk.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
		if err != nil {
			return Result{}, fmt.Errorf("start Codex computer use: %w", err)
		}
		c.runtime = launch
	}
	c.usedApp = c.usedApp || input.App != ""
	call := &computerCall{ctx: ctx, action: input.Action, prompt: prompt}
	c.active.Store(call)
	defer c.active.Store(nil)
	result, err := c.client.CallTool(ctx, &sdk.CallToolParams{
		Name: "js", Arguments: map[string]string{"code": code, "title": "Using the Mac"},
		Meta: c.metadata(),
	})
	if err != nil {
		c.closed = true
		return Result{}, fmt.Errorf("desktop action outcome unknown; do not repeat it: %w", err)
	}

	out := convert(result)
	call.mu.Lock()
	missing := input.App != "" && call.approved == ""
	call.mu.Unlock()
	if missing && !out.IsError {
		c.closed = true
		return Result{}, errors.New("desktop plugin did not request app access; stopped computer use, do not repeat the action")
	}
	if observing && !out.IsError {
		c.observed = input.App
	}
	if out.IsError && strings.Contains(out.Text, "codex app-server exited before returning") {
		// This is a service failure shared by all apps. Trying another
		// target would only produce more consent prompts in the same run.
		c.closed = true
		out.Text = "codex app-server exited before returning a response. Open ChatGPT or Codex from Applications, check Computer Use is enabled, and retry in a new turn. If already open, restart the desktop app first. Do not retry this action automatically."
	}

	return out, nil
}

func (c *Computer) metadata() sdk.Meta {
	return sdk.Meta{"x-codex-turn-metadata": map[string]string{"session_id": c.sessionID, "thread_id": c.sessionID, "turn_id": c.turnID}}
}

// Match only the packaged plugin's app permission form, never a generic
// confirmation, audio request, URL or form asking for user data.
func appPermission(action string, p *sdk.ElicitParams) approval.ComputerAccess {
	tools := map[string]string{actionInspect: "get_app_state", actionScreenshot: "get_app_state", actionClick: "click", actionType: "type_text", actionKey: "press_key"}
	tool, ok := tools[action]
	if !ok || p == nil || p.URL != "" || p.Mode != "form" || p.Meta["connector_id"] != "computer-use" ||
		p.Meta["codex_approval_kind"] != "mcp_tool_call" || p.Meta["tool_name"] != tool {
		return approval.ComputerAccess{}
	}
	schema, _ := p.RequestedSchema.(map[string]any)
	props, ok := schema["properties"].(map[string]any)
	if !ok || len(props) != 0 || schema["type"] != schemaObject || schema["required"] != nil {
		return approval.ComputerAccess{}
	}
	params, _ := p.Meta["tool_params"].(map[string]any)
	id, _ := params["app"].(string)
	persist, _ := p.Meta["persist"].([]any)

	return approval.ComputerAccess{ID: id, Session: slices.Contains(persist, any("session")), Always: slices.Contains(persist, any("always"))}
}

func (c *Computer) elicit(ctx context.Context, req *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
	decline := &sdk.ElicitResult{Action: "decline"}
	call := c.active.Load()
	if call == nil {
		return decline, nil
	}
	app := appPermission(call.action, req.Params)
	if app.ID == "" {
		return decline, nil
	}
	call.mu.Lock()
	defer call.mu.Unlock()
	if call.ctx.Err() != nil || ctx.Err() != nil || c.active.Load() != call {
		return decline, nil
	}
	// A screenshot can request both the initial app state and the image.
	accept := &sdk.ElicitResult{Action: "accept", Content: map[string]any{}}
	if call.approved != "" {
		if call.approved == app.ID {
			return accept, nil
		}
		return decline, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(call.ctx, cancel) //nolint:contextcheck // the SDK request and the initiating tool call can each be canceled
	defer stop()
	p := call.prompt
	p.ComputerAccess = app
	p.Command = appCommand(p.Command, req.Params.Meta)
	p.Justification = "App access allows reading and control. Results go to the model."
	if subtitle, _ := req.Params.Meta["subtitle"].(string); subtitle != "" {
		p.Justification += fmt.Sprintf(" %q", subtitle)
	}
	answer := c.confirm(ctx, p)
	if ctx.Err() != nil || call.ctx.Err() != nil || c.active.Load() != call {
		return decline, nil
	}
	// Only uah remembers grants. Sending _meta.persist makes the runtime
	// skip subsequent requests, bypassing hooks and mid-run revocation.
	allowed := answer == approval.Approve || answer == approval.ApproveAppSession && app.Session ||
		answer == approval.ApproveAppAlways && app.Always
	if !allowed {
		return decline, nil
	}
	call.approved = app.ID

	return accept, nil
}

// Show the resolved display name when the action uses an alias or bundle ID.
func appCommand(command string, meta sdk.Meta) string {
	display, _ := meta["tool_params_display"].([]any)
	if len(display) != 1 {
		return command
	}
	field, _ := display[0].(map[string]any)
	name, _ := field["value"].(string)
	if field["name"] != "app" || name == "" || len(name) > 160 || strings.Contains(command, fmt.Sprintf("%q", name)) {
		return command
	}

	return fmt.Sprintf("%q: %s", name, command)
}

func (c *Computer) Close() error {
	event := "Stop"
	if c.lifetime.Err() != nil {
		event = "Interrupt"
	}
	// A canceled job may still be awaiting an action or an approval while
	// holding mu. Cancel it before waiting, then clean up independently.
	c.stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.client == nil {
		return nil
	}
	cleanup := context.WithoutCancel(c.lifetime)
	ctx, cancel := context.WithTimeout(cleanup, 2*time.Second)
	defer cancel()
	result, err := c.client.CallTool(ctx, &sdk.CallToolParams{Name: "turn_ended", Meta: c.metadata(), Arguments: map[string]string{
		"session_id": c.sessionID, "turn_id": c.turnID, "hook_event_name": event,
	}})
	if err == nil && result.IsError {
		err = errors.New("desktop plugin rejected turn cleanup")
	}
	// On macOS, closing the REPL does not end the separate native app
	// session. Notify it even when the plugin failed or disconnected.
	if c.usedApp {
		releaseCtx, stop := context.WithTimeout(cleanup, 3*time.Second)
		defer stop()
		if releaseErr := c.runtime.release(releaseCtx, c.sessionID, c.turnID); releaseErr != nil {
			err = errors.Join(err, fmt.Errorf("native computer use cleanup: %w", releaseErr))
		}
	}
	// CommandTransport may need to terminate the REPL after both
	// notifications succeeded. That isn't a failure to release the app.
	_ = c.client.Close()
	c.client = nil

	return err
}
