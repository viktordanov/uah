package config

// Transcript controls the compact view. Neither option changes stored events.
type Transcript struct {
	GroupToolCalls *bool `toml:"group_tool_calls"`
	PinPrompt      *bool `toml:"pin_prompt"`
}

// GroupToolCallsOn reports whether completed commands and edits fold.
func (t Transcript) GroupToolCallsOn() bool { return t.GroupToolCalls == nil || *t.GroupToolCalls }

// PinPromptOn reports whether the first line of an offscreen prompt stays visible.
func (t Transcript) PinPromptOn() bool { return t.PinPrompt == nil || *t.PinPrompt }
