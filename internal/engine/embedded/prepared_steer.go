package embedded

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore"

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
		if in.Role != core.RoleDeveloper {
			// Even a steer without paths interrupts the current request.
			s.pending.add(in.ID, paths)
			continue
		}
		if !strings.HasPrefix(in.ID, preparedID) {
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

// Keep only accepted, unanswered task paths. A clear can be prepared
// before delivery reaches the store, or during a previous turn's reply.
// Store callbacks must not wait behind a running preparation probe.
type pendingScopes struct {
	mu         sync.Mutex
	tasks      []pendingScope
	responding bool
}

type pendingScope struct {
	id       string
	paths    []string
	recorded bool
}

// A clear cannot cancel an ordinary provider response already underway.
// Keep its tasks until the response is recorded, in case another input
// cancels the request and all those tasks need to be sent together.
func (p *pendingScopes) claim() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.responding = true
}

func (p *pendingScopes) add(id string, paths []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.responding = false
	if len(paths) == 0 {
		return
	}
	p.tasks = append(p.tasks, pendingScope{id: id, paths: paths})
	p.tasks = p.tasks[max(0, len(p.tasks)-128):]
}

func (p *pendingScopes) observe(item sessionstore.Item) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if item.Kind == sessionstore.ItemModelResponse {
		p.responding = false
		p.tasks = slices.DeleteFunc(p.tasks, func(t pendingScope) bool { return t.recorded })
	} else if in, ok := item.Data.(inbox.Input); ok && in.Kind == inbox.InputExternal {
		p.responding = false
		for i, t := range p.tasks {
			if t.id == string(in.ID) {
				p.tasks[i].recorded = true
			}
		}
	}

	return p.responding
}

func (p *pendingScopes) paths() ([]string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.responding {
		return nil, ""
	}
	var paths []string
	var first string
	for _, t := range slices.Backward(p.tasks) {
		first = fingerprint(t.id)
		paths = append(paths, t.paths...)
		if len(paths) >= 128 {
			break
		}
	}

	return paths[:min(len(paths), 128)], first
}
