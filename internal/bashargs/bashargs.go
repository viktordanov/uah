// Package bashargs decodes a Bash call's arguments once, the way the
// runner does. uah-core's Bash tool reads them with encoding/json/v2:
// member names match exactly and a repeated name is an error. Every
// reader of a Bash call (approval, background shells, the transcript,
// the review text) uses this decoder, so the command a user approves, the
// one shown and the one that runs are the same string.
package bashargs

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/viktordanov/uah-core/harness/tool"
)

// Args are the Bash arguments uah reads. Other members pass through.
type Args struct {
	Command       string   `json:"command"`
	Permissions   string   `json:"sandbox_permissions"`
	Justification string   `json:"justification"`
	PrefixRule    []string `json:"prefix_rule"`
	Desktop       bool     `json:"computer_use"`
	Background    bool     `json:"background"`
}

// known are Args' member names. A member that differs from one only in
// case is refused: a case-insensitive reader (encoding/json, many hook
// scripts' languages) would take it for the real one.
var known = []string{"command", "sandbox_permissions", "justification", "prefix_rule", "computer_use", "background", "max_output_length"}

// ErrAmbiguous reports a member named like a Bash argument in another case.
var ErrAmbiguous = errors.New("bash arguments repeat a name in another case")

// Decode reads a Bash call's arguments.
func Decode(arguments string) (Args, error) {
	var members map[string]jsontext.Value
	if err := json.Unmarshal([]byte(arguments), &members); err != nil {
		return Args{}, err
	}
	for name := range members {
		for _, k := range known {
			if name != k && strings.EqualFold(name, k) {
				return Args{}, fmt.Errorf("%w: %q", ErrAmbiguous, name)
			}
		}
	}
	var args Args
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return Args{}, err
	}
	// The runner's own checks, so nothing it would refuse is approved.
	if _, err := tool.ParseMaxOutputLength(members["max_output_length"]); err != nil {
		return Args{}, fmt.Errorf("bash argument: %w", err)
	}
	if strings.IndexByte(args.Command, 0) >= 0 {
		return Args{}, errors.New(`bash argument "command" contains a NUL byte`)
	}

	return args, nil
}

// Command is the call's command, or "" when the arguments do not decode.
func Command(arguments string) string {
	args, err := Decode(arguments)
	if err != nil {
		return ""
	}

	return args.Command
}

// Background reports whether the call asks for a background shell.
func Background(arguments string) bool {
	args, err := Decode(arguments)

	return err == nil && args.Background
}
