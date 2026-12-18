package config

// Transcript controls the compact view. Neither option changes stored events.
type Transcript struct {
	GroupToolCalls *bool `toml:"group_tool_calls"`
	GroupEdits     *bool `toml:"group_edits"`
	GroupAdvisor   *bool `toml:"group_advisor"`
	GroupAgents    *bool `toml:"group_agents"`
	FoldRuns       *bool `toml:"fold_runs"`
	PinPrompt      *bool `toml:"pin_prompt"`
}

// GroupToolCallsOn reports whether groups of calls and edits fold.
func (t Transcript) GroupToolCallsOn() bool { return t.GroupToolCalls == nil || *t.GroupToolCalls }

// GroupEditsOn reports whether applied edits join the groups of calls
// beside them, rather than each folding on its own.
func (t Transcript) GroupEditsOn() bool { return t.GroupEdits == nil || *t.GroupEdits }

// GroupAdvisorOn reports whether advisor calls join the groups of calls.
func (t Transcript) GroupAdvisorOn() bool { return t.GroupAdvisor == nil || *t.GroupAdvisor }

// GroupAgentsOn reports whether the agent tools' calls (spawn, send, wait,
// close, resume) join the groups of calls.
func (t Transcript) GroupAgentsOn() bool { return t.GroupAgents == nil || *t.GroupAgents }

// FoldRunsOn reports whether a finished run's work folds under one row,
// with its final answer in view. It is off unless set.
func (t Transcript) FoldRunsOn() bool { return t.FoldRuns != nil && *t.FoldRuns }

// PinPromptOn reports whether the first line of an offscreen prompt stays visible.
func (t Transcript) PinPromptOn() bool { return t.PinPrompt == nil || *t.PinPrompt }
