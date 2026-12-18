package config

import (
	"cmp"
	"maps"
	"slices"

	"github.com/viktordanov/uah/internal/mcp"
)

// merge returns base with every value set in over (a layer or a project
// file) replacing it. Hooks, writable roots, approval lists, and environment
// patterns add up; an MCP server replaces the one of the same name whole;
// booleans that turn something on stay on. It changes neither argument's
// maps or slices.
func merge(base, over Config) Config {
	set(&base.Provider, over.Provider)
	set(&base.Model, over.Model)
	set(&base.Effort, over.Effort)
	set(&base.MaxDisk, over.MaxDisk)
	set(&base.MaxWait, over.MaxWait)
	if over.BlockStateInWorkspace != nil {
		base.BlockStateInWorkspace = over.BlockStateInWorkspace
	}
	set(&base.WebSearch, over.WebSearch)
	set(&base.ModelVerbosity, over.ModelVerbosity)
	mergeSpeed(&base, over)
	base.TUI = mergeTUI(base.TUI, over.TUI)
	base.Transcript.GroupToolCalls = cmp.Or(over.Transcript.GroupToolCalls, base.Transcript.GroupToolCalls)
	base.Transcript.GroupEdits = cmp.Or(over.Transcript.GroupEdits, base.Transcript.GroupEdits)
	base.Transcript.GroupAdvisor = cmp.Or(over.Transcript.GroupAdvisor, base.Transcript.GroupAdvisor)
	base.Transcript.GroupAgents = cmp.Or(over.Transcript.GroupAgents, base.Transcript.GroupAgents)
	base.Transcript.FoldRuns = cmp.Or(over.Transcript.FoldRuns, base.Transcript.FoldRuns)
	base.Transcript.PinPrompt = cmp.Or(over.Transcript.PinPrompt, base.Transcript.PinPrompt)
	set(&base.History.Persistence, over.History.Persistence)
	if over.History.MaxBytes != nil {
		base.History.MaxBytes = over.History.MaxBytes
	}
	if over.ContextPreparation != nil {
		base.ContextPreparation = over.ContextPreparation
	}
	if over.Tools.ExperimentalRequestUserInput.Enabled != nil {
		base.Tools.ExperimentalRequestUserInput.Enabled = over.Tools.ExperimentalRequestUserInput.Enabled
	}
	if over.Tools.Bridge.Enabled != nil {
		base.Tools.Bridge.Enabled = over.Tools.Bridge.Enabled
	}
	mergeToolPolicy(&base.Tools, over.Tools)
	if over.Skills.Enabled != nil {
		base.Skills.Enabled = over.Skills.Enabled
	}
	if over.Features.UltrafastMode != nil {
		base.Features.UltrafastMode = over.Features.UltrafastMode
	}
	if over.Features.Goals != nil {
		base.Features.Goals = over.Features.Goals
	}
	if over.Goals.MaxGoalTokenBudget != 0 {
		base.Goals.MaxGoalTokenBudget = over.Goals.MaxGoalTokenBudget
	}
	if over.Goals.MaxContinuations != nil {
		base.Goals.MaxContinuations = over.Goals.MaxContinuations
	}
	if over.Goals.TurnsPerRun != nil {
		base.Goals.TurnsPerRun = over.Goals.TurnsPerRun
	}
	if over.Context.Modules != nil {
		base.Context.Modules = over.Context.Modules
	}
	if over.AutoCompactPercent != nil {
		base.AutoCompactPercent = over.AutoCompactPercent
	}
	if over.StreamIdleTimeoutMS != 0 {
		base.StreamIdleTimeoutMS = over.StreamIdleTimeoutMS
	}
	if over.ResponsesWebSocket != nil {
		base.ResponsesWebSocket = over.ResponsesWebSocket
	}
	if over.RequestMaxAttempts != 0 {
		base.RequestMaxAttempts = over.RequestMaxAttempts
	}
	if over.ModelContextWindow != 0 {
		base.ModelContextWindow = over.ModelContextWindow
	}
	mergeCompaction(&base, over)
	mergeSandbox(&base, over)
	mergeEnv(&base.ShellEnvironmentPolicy, over.ShellEnvironmentPolicy)
	mergeInstructions(&base, over)
	mergeAgents(&base.Agents, over.Agents)
	mergeAdvisor(&base.Advisor, over.Advisor)
	if over.Questions.Subagents != nil {
		base.Questions.Subagents = over.Questions.Subagents
	}
	base.Hooks = mergeMap(base.Hooks, over.Hooks, func(a, b []Hook) []Hook { return slices.Concat(a, b) })
	mergeMCP(&base, over)
	base.Projects = mergeMap(base.Projects, over.Projects, func(_, b Project) Project { return b })

	return base
}

func mergeMCP(base *Config, over Config) {
	base.MCPServers = mergeMap(base.MCPServers, over.MCPServers, func(_, b mcp.ServerConfig) mcp.ServerConfig { return b })
	if over.ToolSearch.DeferServers != nil {
		base.ToolSearch.DeferServers = slices.Clone(over.ToolSearch.DeferServers)
	}
	set(&base.MCPOAuthCredentialsStore, over.MCPOAuthCredentialsStore)
	set(&base.MCPOAuthCallbackURL, over.MCPOAuthCallbackURL)
	if over.MCPOAuthCallbackPort != 0 {
		base.MCPOAuthCallbackPort = over.MCPOAuthCallbackPort
	}
}

// mergeToolPolicy narrows the tool policy with a layer's: the allowlists
// intersect and the denylists add up, so a layer never widens it.
func mergeToolPolicy(base *Tools, over Tools) {
	p := base.policy().Narrow(over.policy())
	if p.Allow != nil {
		base.Allow = &p.Allow
	}
	base.Deny, base.within = p.Deny, p.Within
}

// listOf is an allowlist as set: nil when unset, never nil when set.
func listOf(allow *[]string) []string {
	if allow == nil {
		return nil
	}
	if *allow == nil {
		return []string{}
	}

	return *allow
}

func set(dst *string, v string) {
	if v != "" {
		*dst = v
	}
}

// mergeTUI merges the [tui] keys.
func mergeTUI(base, over TUI) TUI {
	base.Details = base.Details || over.Details
	base.SyncInMultiplexer = base.SyncInMultiplexer || over.SyncInMultiplexer
	base.KeepBlanks = base.KeepBlanks || over.KeepBlanks
	for _, b := range []struct{ dst, v **bool }{{&base.Mouse, &over.Mouse}, {&base.Title, &over.Title}, {&base.SkillMentions, &over.SkillMentions}, {&base.ProgramStatus, &over.ProgramStatus}} {
		if *b.v != nil {
			*b.dst = *b.v
		}
	}
	set(&base.FileLinks, over.FileLinks)

	return base
}

// mergeSandbox merges the sandbox, approval, and review keys.
func mergeSandbox(base *Config, over Config) {
	set(&base.SandboxMode, over.SandboxMode)
	set(&base.PermissionMode, over.PermissionMode)
	set(&base.ApprovalPolicy, over.ApprovalPolicy)
	base.Approvals.Allow = slices.Concat(base.Approvals.Allow, over.Approvals.Allow)
	base.Approvals.Forbid = slices.Concat(base.Approvals.Forbid, over.Approvals.Forbid)
	set(&base.ApprovalsReviewer, over.ApprovalsReviewer)
	base.UserShellSandbox = base.UserShellSandbox || over.UserShellSandbox
	set(&base.AdaptiveEffort, over.AdaptiveEffort)
	base.Review.GuardianMarkers = base.Review.GuardianMarkers || over.Review.GuardianMarkers
	set(&base.Review.Model, over.Review.Model)
	set(&base.Review.Effort, over.Review.Effort)
	set(&base.Review.Timeout, over.Review.Timeout)
	set(&base.Review.PolicyFile, over.Review.PolicyFile)
	w := &base.SandboxWorkspaceWrite
	w.NetworkAccess = w.NetworkAccess || over.SandboxWorkspaceWrite.NetworkAccess
	w.WritableRoots = slices.Concat(w.WritableRoots, over.SandboxWorkspaceWrite.WritableRoots)
}

func mergeEnv(env *ShellEnvironmentPolicy, over ShellEnvironmentPolicy) {
	set(&env.Inherit, over.Inherit)
	if over.IgnoreDefaultExcludes != nil {
		env.IgnoreDefaultExcludes = over.IgnoreDefaultExcludes
	}
	env.Exclude = slices.Concat(env.Exclude, over.Exclude)
	env.IncludeOnly = slices.Concat(env.IncludeOnly, over.IncludeOnly)
	env.Set = mergeMap(env.Set, over.Set, func(_, b string) string { return b })
}

func mergeInstructions(base *Config, over Config) {
	set(&base.ModelInstructionsFile, over.ModelInstructionsFile)
	if over.Instructions.Enabled != nil {
		base.Instructions.Enabled = over.Instructions.Enabled
	}
	if over.Instructions.MaxBytes != 0 {
		base.Instructions.MaxBytes = over.Instructions.MaxBytes
	}
	if over.ProjectDocFallbackFilenames != nil {
		base.ProjectDocFallbackFilenames = over.ProjectDocFallbackFilenames
	}
	if over.ProjectRootMarkers != nil {
		base.ProjectRootMarkers = over.ProjectRootMarkers
	}
	if over.ProjectDocMaxBytes != 0 {
		base.ProjectDocMaxBytes = over.ProjectDocMaxBytes
	}
}

// mergeMap returns a copy of base with over's entries added, combining a key
// both have.
func mergeMap[V any](base, over map[string]V, combine func(a, b V) V) map[string]V {
	base = maps.Clone(base)
	for k, v := range over {
		if base == nil {
			base = map[string]V{}
		}
		base[k] = combine(base[k], v)
	}

	return base
}

func mergeAgents(base *Agents, over Agents) {
	if over.Enabled != nil {
		base.Enabled = over.Enabled
	}
	// max_threads is an alias: a file sets the limit under either name, and
	// the merged config keeps it under the main one.
	if n := over.MaxThreadsValue(); n != nil {
		base.MaxConcurrentThreadsPerSession, base.MaxThreads = n, nil
	}
	if over.MaxDepth != nil {
		base.MaxDepth = over.MaxDepth
	}
	set(&base.DefaultSubagentModel, over.DefaultSubagentModel)
	set(&base.DefaultSubagentReasoningEffort, over.DefaultSubagentReasoningEffort)
}

// mergeAdvisor merges a file's [advisor] over the files before it. A file
// that sets model drops their command backend's keys, and one that sets a
// command their model and effort, so a project's command replaces the
// user file's model rather than conflicting with it. An empty command
// drops only an earlier command.
func mergeAdvisor(base *Advisor, over Advisor) {
	switch {
	case over.Model != "":
		base.Command, base.Input, base.MaxInputTokens = nil, "", nil
	case len(over.Command) > 0:
		base.Model, base.Effort = "", ""
	}
	set(&base.Model, over.Model)
	set(&base.Effort, over.Effort)
	set(&base.Timeout, over.Timeout)
	set(&base.Input, over.Input)
	if over.MaxUses != nil {
		base.MaxUses = over.MaxUses
	}
	if over.Subagents != nil {
		base.Subagents = over.Subagents
	}
	if over.Command != nil {
		base.Command = over.Command
	}
	if over.MaxInputTokens != nil {
		base.MaxInputTokens = over.MaxInputTokens
	}
}

func mergeCompaction(base *Config, over Config) {
	if over.ModelAutoCompactTokenLimit != 0 {
		base.ModelAutoCompactTokenLimit = over.ModelAutoCompactTokenLimit
	}
	set(&base.CompactPrompt, over.CompactPrompt)
	set(&base.ExperimentalCompactPromptFile, over.ExperimentalCompactPromptFile)
	set(&base.CompactModel, over.CompactModel)
	set(&base.ReviewModel, over.ReviewModel)
	set(&base.ReviewTimeLimit, over.ReviewTimeLimit)
	set(&base.ReviewCommandTimeout, over.ReviewCommandTimeout)
	if over.ReviewTokenLimit != nil {
		base.ReviewTokenLimit = over.ReviewTokenLimit
	}
	set(&base.CompactEffort, over.CompactEffort)
	if over.CompactUserMessageMaxTokens != 0 {
		base.CompactUserMessageMaxTokens = over.CompactUserMessageMaxTokens
	}
	if over.CompactElideAfterCalls != nil {
		base.CompactElideAfterCalls = over.CompactElideAfterCalls
	}
	if over.CompactKeepRecentCalls != nil {
		base.CompactKeepRecentCalls = over.CompactKeepRecentCalls
	}
	if over.RemoteCompaction != nil {
		base.RemoteCompaction = over.RemoteCompaction
	}
}

func mergeSpeed(base *Config, over Config) {
	if over.Fast {
		base.ServiceTier = ""
	}
	set(&base.ServiceTier, over.ServiceTier)
	base.Fast = base.Fast || over.Fast
}
