package embedded

import (
	"encoding/json/v2"
	"strings"

	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore"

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
func (d *discoveryTasks) recentPaths(items []sessionstore.Item, first int) []string {
	var paths []string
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
		if json.Unmarshal(in.Payload, &text) == nil {
			paths = append(paths, taskPaths(core.UserInput{ID: string(in.ID), Text: text})...)
		}
	}

	return paths[:min(len(paths), 128)]
}
