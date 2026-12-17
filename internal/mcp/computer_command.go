package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/viktordanov/uah/internal/approval"
)

// ComputerCommand binds a foreground script to the desktop context in
// which it started. The engine approves the shell before submission;
// every call still checks application permissions.
type ComputerCommand struct {
	computer   *Computer
	generation uint64
	command    string
}

func (c *Computer) NewCommand(command string) *ComputerCommand {
	return &ComputerCommand{computer: c, generation: c.Generation(), command: command}
}

func (s *ComputerCommand) Call(ctx context.Context, args json.RawMessage, dispatched func()) (Result, error) {
	return s.computer.call(ctx, args, dispatched, s.generation, s)
}

// Generation is the desktop context the command was created in.
func (s *ComputerCommand) Generation() uint64 { return s.generation }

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
