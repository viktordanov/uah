package embedded

import (
	"maps"
	"slices"
	"strings"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/contextprep"
)

// The session owns acceptance. A canceled or stale preparation never
// commits, including when its completion was already queued on the loop.
type liveBatch struct {
	messages []core.UserInput
	commit   func()
}

// A live steer has one user input. Keep only its new mentions so a
// concurrent patch eviction can still retire the prior path history.
type steerChanges struct {
	base  *preparedState
	paths []string
}

// Snapshot the rule state before a live steer. The worker must neither
// block another job behind a canceled probe nor publish its discoveries
// until the session actually sends the input.
func (s *preparedState) steerDraft() *preparedState {
	s.mu.Lock()
	defer s.mu.Unlock()

	return &preparedState{
		opened: s.opened, source: s.source, baseline: s.baseline, lastProject: s.lastProject,
		known: maps.Clone(s.known), patchDirectories: maps.Clone(s.patchDirectories),
		draft: &steerChanges{base: s}, paths: slices.Clone(s.paths), recent: s.recent.Clone(),
	}
}

// Apply only the messages being sent. Replacing the whole state could
// erase patch refusals recorded while the worker was checking the files.
func (s *preparedState) acceptSteer(state permissionState, paths []string, messages []core.UserInput) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, in := range messages {
		if in.Role != core.RoleDeveloper || !strings.HasPrefix(in.ID, preparedID) {
			continue
		}
		topic := contextprep.Topic(in.Text)
		if topic == "" {
			continue
		}
		version := in.ID[strings.LastIndexByte(in.ID, ':')+1:]
		s.recordUpdate(in.Text, version, 0)
		s.known[topic] = version
		if topic == contextprep.SandboxTopic {
			s.modes.remember(state, []core.UserInput{in})
		}
	}
	s.rememberPaths(paths)
}
