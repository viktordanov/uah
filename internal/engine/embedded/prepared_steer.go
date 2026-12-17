package embedded

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/contextprep"
)

// The session owns acceptance. A canceled or stale preparation never
// commits, including when its completion was already queued on the loop.
type liveBatch struct {
	messages []core.UserInput
	commit   func() []core.UserInput
}

// A live steer has one user input. Keep only its new mentions so a
// concurrent patch eviction can still retire the prior path history.
type steerChanges struct {
	base  *preparedState
	paths []string
}

// Snapshot the rule state before a live steer or clear. The worker must neither
// block another job behind a canceled probe nor publish its discoveries
// until the session actually sends the input.
func (s *preparedState) liveDraft() *preparedState {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.cloneDraft()
}

func (s *preparedState) cloneDraft() *preparedState {
	return &preparedState{
		opened: s.opened, source: s.source, baseline: s.baseline, lastProject: s.lastProject, archive: s.archive,
		known: maps.Clone(s.known), directoryRules: maps.Clone(s.directoryRules),
		draft: &steerChanges{base: s}, paths: slices.Clone(s.paths), recent: s.recent.Clone(),
	}
}

// A clear supersedes earlier patch notices just as a new baseline in
// the log does. Keep the live queue and permission observer, which can
// change while probes run. A response that has already arrived must not
// regain a deferred task at acceptance.
func (s *preparedState) acceptClear(next *preparedState, state permissionState, corrections []core.UserInput, deferred *deferredScopes) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opened, s.baseline, s.lastProject = next.opened, next.baseline, next.lastProject
	s.archive = next.archive
	s.known, s.directoryRules, s.delivered = next.known, next.directoryRules, next.delivered
	s.paths, s.recent = next.paths, next.recent
	s.modes.remember(state, corrections)
	if deferred != nil {
		s.pending.mu.Lock()
		if s.pending.responding {
			s.pending.deferred = deferred
		}
		s.pending.mu.Unlock()
	}
}

// Apply only the messages being sent. Replacing the whole state could
// erase patch refusals recorded while the worker was checking the files.
func (s *preparedState) acceptSteer(state permissionState, paths []string, messages []core.UserInput, retry *deferredSteer) []core.UserInput {
	s.mu.Lock()
	defer s.mu.Unlock()
	if retry != nil && s.pending.acceptDeferred(retry) {
		s.rememberPaths(retry.retained)
		paths, messages = retry.paths, retry.messages
	}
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

	return messages
}

// Keep only accepted, unanswered task paths. A clear can be prepared
// before delivery reaches the store, or during a previous turn's reply.
// Store callbacks must not wait behind a running preparation probe.
type pendingScopes struct {
	mu         sync.Mutex
	tasks      []pendingScope
	responding bool
	deferred   *deferredScopes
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
	p.deferred = nil
	if len(paths) == 0 {
		return
	}
	p.tasks = append(p.tasks, pendingScope{id: id, paths: paths})
	p.tasks = p.tasks[max(0, len(p.tasks)-128):]
}

func (p *pendingScopes) observe(item sessionstore.Item) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if item.Kind == sessionstore.ItemModelResponse {
		p.responding = false
		p.deferred = nil
		p.tasks = slices.DeleteFunc(p.tasks, func(t pendingScope) bool { return t.recorded })
	} else if in, ok := item.Data.(inbox.Input); ok && in.Kind == inbox.InputExternal {
		p.responding = false
		for i, t := range p.tasks {
			if t.id == string(in.ID) {
				p.tasks[i].recorded = true
			}
		}
	}
}

// A clear cannot know yet whether the active response will be recorded
// or superseded. Only this bounded set of paths and rule texts is needed
// if another steer arrives before the response.
type deferredScopes struct {
	paths []string
	prior map[string]ruleUpdate
}

func (p *pendingScopes) waiting() *deferredScopes {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.deferred
}

func (p *pendingScopes) paths(prior map[string]ruleUpdate) ([]string, string, *deferredScopes) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var paths []string
	var first string
	for _, t := range slices.Backward(p.tasks) {
		first = fingerprint(t.id)
		paths = append(paths, t.paths...)
		if len(paths) >= 128 {
			break
		}
	}

	paths = paths[:min(len(paths), 128)]
	if p.responding && len(paths) != 0 {
		deferred := p.deferred
		if deferred == nil {
			deferred = &deferredScopes{paths: paths, prior: prior}
		}

		return nil, activeBaseline + first, deferred
	}

	return paths, first, nil
}

type deferredSteer struct {
	task     *deferredScopes
	retained []string // refreshed spellings of the unanswered tasks
	paths    []string // new steer
	messages []core.UserInput
}

// The worker refreshed a private copy. Publish only if the same tasks
// still await an answer. Mirror paths' newest-first order and 128-path
// cap so a second clear remembers the accepted spellings too.
func (p *pendingScopes) acceptDeferred(retry *deferredSteer) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.deferred != retry.task {
		return false
	}
	remaining := retry.retained
	for _, task := range slices.Backward(p.tasks) {
		if len(remaining) == 0 {
			break
		}
		n := copy(task.paths, remaining)
		remaining = remaining[n:]
	}

	return true
}

// Only the first steer after clearing an in-flight response needs two
// possibilities. Prepare both on the worker. Acceptance takes the one
// that matches the actual response, even if it arrived during I/O.
func (s *preparedState) afterClear(corrections, messages []core.UserInput) *deferredSteer {
	if s.draft == nil {
		return nil
	}
	task := s.draft.base.pending.waiting()
	if task == nil {
		return nil
	}
	alternate := s.cloneDraft()
	alternate.draft.base = s.draft.base
	// RefreshKnownTasks can rewrite spellings. A withdrawn worker may
	// still be reading the same deferred snapshot as its replacement.
	alternate.paths = slices.Clone(task.paths)
	alternate.carryPendingDirectories(task.prior)
	out := alternate.withTaskRules(slices.Clone(corrections), messages)

	return &deferredSteer{task: task, retained: alternate.paths, paths: alternate.draft.paths, messages: out}
}
