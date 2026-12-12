package embedded

import (
	"encoding/json/v2"
	"maps"
	"slices"
	"strings"

	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/session"
)

// Each run already records an effort setting before any startup or live
// inputs. Its opaque control ID can record whether discovery was enabled
// without changing the user IDs, history content or cached model prefix.
const (
	discoveryOn    = "uah-discovery-on:"
	discoveryOff   = "uah-discovery-off:"
	activeBaseline = "active-"
)

func (w *wiring) openingSettings(effort string) (inbox.Input, error) {
	control, err := controlInput(inbox.ControlMessage{Mode: inbox.UpdateSettings, Parameters: inbox.Settings{ReasoningEffort: reasoningEffort(effort)}})
	if err != nil {
		return inbox.Input{}, err
	}
	prefix := discoveryOff
	if w.prepared != nil && w.prepared.source != nil {
		prefix = discoveryOn
	}
	control.ID = inbox.ID(prefix) + control.ID

	return control, nil
}

// Remember the last 128 eligible input positions during the existing
// replay pass. Disabled tasks and reports do not occupy a slot or cost a decode.
// Untagged older sessions retain their previous discovery behavior.
type discoveryTasks struct {
	disabled      bool
	indices       [128]int
	count         int
	afterResponse int
	provisional   int // ignore prior tasks until a steer supersedes the active response
}

func (d *discoveryTasks) observe(i int, in inbox.Input) {
	switch in.Kind {
	case inbox.InputControl:
		switch {
		case strings.HasPrefix(string(in.ID), discoveryOff):
			d.disabled = true
		case strings.HasPrefix(string(in.ID), discoveryOn):
			d.disabled = false
		}
	case inbox.InputExternal:
		d.provisional = 0
		if !d.disabled && session.DiscoverPaths(string(in.ID)) {
			d.indices[d.count%len(d.indices)] = i
			d.count++
		}
	}
}

// A live clear can leave pending tasks before its baseline. Look back
// only to the named surviving input within the enabled discovery window.
// Idle clears, withdrawals, missing inputs and rewinds start fresh.
func (d *discoveryTasks) baseline(items []sessionstore.Item, id string, next int) int {
	d.provisional = 0
	marker, live := strings.CutPrefix(strings.TrimPrefix(id, clearBaseline), liveBaseline)
	if live {
		marker, active := strings.CutPrefix(marker, activeBaseline)
		key, _, _ := strings.Cut(marker, ".")
		for n := d.count - 1; n >= max(0, d.count-len(d.indices)); n-- {
			i := d.indices[n%len(d.indices)]
			in, _ := items[i].Data.(inbox.Input)
			if fingerprint(string(in.ID)) == key {
				if active {
					if i < d.afterResponse {
						return next
					}
					d.provisional = next
				}

				return i
			}
		}
	}

	return next
}

// A directory need not have contained instructions when first mentioned.
// Recheck earlier enabled tasks across a pause, still respecting clears,
// withdrawals, evictions and the byte limit.
func (d *discoveryTasks) restorePaths(s *preparedState, items []sessionstore.Item, first int, held recoveredScopes) {
	if held.prior == nil {
		first = max(first, d.provisional)
	}
	var paths []string
	var pending []pendingScope
	if held.pending {
		// Pending slices share the spelling updates from the first refresh.
		paths = make([]string, 0, 128)
	}
	remaining := 1 << 20
	for n := d.count - 1; n >= max(0, d.count-len(d.indices)) && len(paths) < 128; n-- {
		i := d.indices[n%len(d.indices)]
		if i < first {
			break
		}
		in, _ := items[i].Data.(inbox.Input)
		if len(in.Payload) > remaining {
			continue
		}
		remaining -= len(in.Payload)
		var text string
		if json.Unmarshal(in.Payload, &text) != nil {
			continue
		}
		names := taskPaths(core.UserInput{ID: string(in.ID), Text: text})
		names = names[:min(len(names), 128-len(paths))]
		start := len(paths)
		paths = append(paths, names...)
		if len(names) != 0 && held.pending && i >= d.afterResponse {
			names = s.source.localPaths(paths[start:len(paths):len(paths)])
			pending = append(pending, pendingScope{id: string(in.ID), paths: names, recorded: true})
			if i > held.marker {
				held.post += len(names)
			}
		}
	}
	if held.prior != nil {
		// A later correction or confirmed deletion wins. A new task
		// after the clear cannot inherit a pre-clear rule by itself.
		for topic := range s.directoryRules {
			delete(held.prior, topic)
		}
		s.paths = paths[held.post:]
		s.carryPendingDirectories(held.prior)
	}
	if len(pending) > 0 {
		s.recovered = &held
	}
	slices.Reverse(pending)
	s.pending.tasks = pending
	s.paths = paths
}

// A marker can become durable while the response it supersedes is
// still active. Reopening ends that response just like a canceling steer.
// Keep a bounded fallback until the existing replay pass identifies the
// surviving task paths. Never cross an answer, withdrawal or workspace.
type recoveredScopes struct {
	pending bool
	marker  int
	post    int // number of paths on newer tasks, after the marker
	prior   map[string]ruleUpdate
	recent  contextprep.Recent
}

func (h *recoveredScopes) baseline(s *preparedState, id string, marker, from, afterResponse int) {
	fields := strings.Split(id, ":")
	key := s.workspaceKey(s.source.Workspace)
	if len(fields) != 4 || !strings.HasPrefix(fields[1], key+".") || fields[3] == omittedRulesVersion {
		*h = recoveredScopes{}
		return
	}
	h.pending, h.marker = true, marker
	if from >= marker || from < afterResponse || s.recent.Omitted() || s.changedWorkspace(key) {
		h.prior = nil
		return
	}
	if h.prior == nil {
		// Move the prior map before replayBaseline clears it. A later
		// live clear can have its own updates for the same tasks.
		h.prior, h.recent = s.directoryRules, s.recent
		if h.prior == nil {
			h.prior = make(map[string]ruleUpdate)
		}
		s.directoryRules = nil
		return
	}
	for _, topic := range slices.Sorted(maps.Keys(s.directoryRules)) {
		rule := s.directoryRules[topic]
		h.prior[topic] = rule
		for _, drop := range h.recent.Add(rule.text, marker) {
			delete(h.prior, drop)
		}
	}
}

// An interrupted task may spell an ancestor differently from its stored
// name. Use only identities proved by this same refresh. Neither a newer
// rule nor a successful absence may be replaced by the old fallback.
func (s *preparedState) refreshHistory(scope instructions.Scope, known []string, current []instructions.Rule) ([]instructions.Rule, error) {
	paths := s.source.localPaths(s.paths)
	held := s.recovered
	if held == nil {
		return scope.RefreshDelivered(paths, known, s.deliveredRule)
	}
	s.recovered = nil
	history, err := scope.RefreshKnownTasks(paths, known, s.deliveredRule)
	if err != nil && len(held.prior) != 0 && held.post < len(paths) {
		for topic := range s.directoryRules {
			delete(held.prior, topic)
		}
		for _, rules := range [][]instructions.Rule{current, history} {
			for _, rule := range rules {
				delete(held.prior, contextprep.DirectoryPrefix+rule.Directory)
			}
		}
		s.paths = paths[held.post:]
		s.carryPendingDirectories(held.prior)
		s.paths = paths
	}

	return history, err
}
