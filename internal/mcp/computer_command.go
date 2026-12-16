package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/viktordanov/uah/internal/approval"
)

// ComputerCommand binds a foreground script to the desktop context in
// which it started. Its consent covers the script, never an app or action.
type ComputerCommand struct {
	computer          *Computer
	generation        uint64
	command           string
	decided, approved bool // under computer.mu
}

func (c *Computer) NewCommand(command string) *ComputerCommand {
	return &ComputerCommand{computer: c, generation: c.Generation(), command: command}
}

func (s *ComputerCommand) Call(ctx context.Context, args json.RawMessage, dispatched func()) (Result, error) {
	return s.computer.call(ctx, args, dispatched, s.generation, s)
}

// Current checks discovery and preflight; beginAction checks again at dispatch.
func (s *ComputerCommand) Current() bool {
	return s.generation == s.computer.Generation() && s.computer.lifetime.Err() == nil
}

// A script shares the plugin connection, but cannot reuse a tree or a
// target from a different command or the direct caller.
func (c *Computer) prepareCall(ctx context.Context, args json.RawMessage, script *ComputerCommand, input *computerInput) (*computerCall, []string, error) {
	previous := c.observed
	if c.observer != script {
		previous = observedApp{}
	}
	command, steps, err := input.prepare(args, previous)
	if err != nil {
		return nil, nil, err
	}
	if input.App != "" && !input.observes() && c.observer != script {
		return nil, nil, errors.New("inspect the app again before sending input; another caller observed it")
	}
	destination := "Results go to the model."
	if script != nil {
		destination = "Results go to the command."
		if input.Action == actionScreenshot {
			return nil, nil, errors.New("uah tool cannot return images; use inspect here or call computer_use directly for screenshots")
		}
		if !script.decided {
			approved := c.consent(ctx, approval.Prompt{
				Command: fmt.Sprintf("Allow Computer Use from this command?\n%q", script.command), Input: args,
				Justification: "This command and its children can read and control apps using your app permissions. Results go to the command.",
			})
			// A disconnected CLI client can leave its parent shell alive.
			// Only an answered prompt decides access for that shell.
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			if !script.Current() {
				return nil, nil, errors.New("desktop context changed during command approval")
			}
			script.decided, script.approved = true, approved
		}
		if !script.approved {
			return nil, nil, errors.New("computer use from this command not approved")
		}
		// The desktop renderer preserves whitespace in Command, but
		// collapses it in Justification. Keep the recipient verbatim.
		command = fmt.Sprintf("uah tool: %s\nCommand: %q", command, script.command)
	}
	call := &computerCall{action: input.Action, prompt: approval.Prompt{Command: command, Input: args, Justification: destination}}
	if err := c.authorize(ctx, *input, call); err != nil {
		return nil, nil, err
	}
	if input.observes() {
		c.observer = script
	}

	return call, steps, nil
}
