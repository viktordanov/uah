package contextprep

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// MessageIDPrefix marks developer inputs prepared by uah. Their suffixes
// are opaque to the UI.
const MessageIDPrefix = "uah-context-v1:"

// The topics of the developer messages that correct a prepared context.
// Each correction stands on its own, so a compaction needs only the latest
// per topic. Path-specific instructions have one topic per directory.
const (
	WorkspaceTopic        = "workspace"
	SandboxTopic          = "permissions"
	InstructionsTopic     = "workspace instructions"
	InstructionCheckTopic = "task instruction check"
	ProjectCheckTopic     = "project instruction check"
	DirectoryPrefix       = "instructions under "
	updateOpen            = "<context_update topic="
	updateClose           = "</context_update>"
)

// Update supersedes earlier facts on this topic, leaving the cached prefix
// and the other topics alone.
func Update(topic, body string) string {
	return fmt.Sprintf("%s%q>\n%s\n%s", updateOpen, topic, body, updateClose)
}

var withdrawal = Update(InstructionsTopic, "Earlier workspace and directory instructions no longer apply. Ignore previous instruction files, patch notices and file discovery guidance. Use only the instructions in the current prompt or supplied after this update.")

// WithdrawRules supersedes all previously delivered project and path
// rules without copying any of them or changing the cached prefix.
func WithdrawRules() string { return withdrawal }

// Topic recognizes one of uah's updates in a developer message.
func Topic(text string) string {
	if !strings.HasPrefix(text, updateOpen) || !strings.HasSuffix(text, "\n"+updateClose) {
		return ""
	}
	quoted, _, ok := strings.Cut(text[len(updateOpen):], ">\n")
	if !ok {
		return ""
	}
	topic, err := strconv.Unquote(quoted)
	if err != nil {
		return ""
	}
	switch topic {
	case WorkspaceTopic, SandboxTopic, InstructionsTopic, InstructionCheckTopic, ProjectCheckTopic:
		return topic
	}
	if strings.HasPrefix(topic, DirectoryPrefix) {
		return topic
	}

	return ""
}

// ProjectBody recovers the complete body of a project correction,
// including any update-like text quoted in the file itself.
func ProjectBody(text string) (string, bool) {
	if Topic(text) != InstructionsTopic || text == withdrawal {
		return "", false
	}
	_, body, _ := strings.Cut(text, ">\n")

	return strings.CutSuffix(body, "\n"+updateClose)
}

// IsTaskUpdate identifies scope updates that accompany a task. Project
// and permission corrections belong to the session, even on a rewind.
func IsTaskUpdate(text string) bool {
	topic := Topic(text)

	return topic == InstructionCheckTopic || strings.HasPrefix(topic, DirectoryPrefix)
}

// InstructionCheck consolidates failures seen in both new and retained
// paths. The latest result replaces a warning when a file is repaired.
func InstructionCheck(failures ...error) string {
	var lines []string
	for _, err := range failures {
		if err != nil {
			lines = append(lines, strings.Split(err.Error(), "\n")...)
		}
	}
	body := "The latest task instruction check found no read errors."
	if len(lines) > 0 {
		slices.Sort(lines)
		body = "Could not check task instructions in these scopes:\n" + strings.Join(slices.Compact(lines), "\n")
	}

	return Update(InstructionCheckTopic, cut(body, MaxAdapterBytes))
}

// Recent tracks the latest update on each topic, bounding the path-specific
// rules kept through compaction. A dropped scope is checked again on use.
// Replay and compaction walk the same messages in the same order.
type Recent struct {
	indices   map[string]int
	paths     []pathUpdate
	bytes     int
	afterDrop int
	omitted   bool
}

type pathUpdate struct {
	topic string
	size  int
}

// NewRecent starts a baseline. If it omitted instructions, the first
// discovery result has the same effect as re-enabling after a withdrawal.
// The baseline itself is not a correction and has no entry in Indices.
func NewRecent(omitted bool) Recent { return Recent{omitted: omitted} }

// Clone isolates updates prepared for a live input that can still be
// withdrawn. Indices and paths both change during an eviction.
func (r Recent) Clone() Recent {
	r.indices = maps.Clone(r.indices)
	r.paths = slices.Clone(r.paths)

	return r
}

// Omitted reports whether discovery is still off. A failed workspace
// check is evidence of re-enabling, even before a verified replacement
// for the old project instructions arrives.
func (r *Recent) Omitted() bool { return r.omitted }

func discoveryResult(topic string) bool {
	return topic == InstructionCheckTopic || topic == ProjectCheckTopic || strings.HasPrefix(topic, DirectoryPrefix)
}

// Add records a recognized update and returns any evicted topics.
// Live runs use the same eviction boundary as replay.
func (r *Recent) Add(text string, index int) []string {
	topic := Topic(text)
	if topic == "" {
		return nil
	}
	if r.indices == nil {
		r.indices = make(map[string]int)
	}
	r.indices[topic] = index
	if text == withdrawal {
		return r.withdraw(index)
	}
	if r.omitted && (topic == InstructionsTopic || discoveryResult(topic)) {
		// Do not discover paths from tasks submitted while opted out.
		r.omitted = false
		r.afterDrop = index + 1
	}
	if !strings.HasPrefix(topic, DirectoryPrefix) {
		return nil
	}
	for i, old := range r.paths {
		if old.topic == topic {
			r.bytes -= old.size
			r.paths = append(r.paths[:i], r.paths[i+1:]...)
			break
		}
	}
	r.paths = append(r.paths, pathUpdate{topic, len(text)})
	r.bytes += len(text)
	var dropped []string
	for len(r.paths) > 1 && (r.bytes > 4*MaxBytes || len(r.paths) > 128) {
		r.afterDrop = index + 1
		dropped = append(dropped, r.paths[0].topic)
		delete(r.indices, r.paths[0].topic)
		r.bytes -= r.paths[0].size
		r.paths = r.paths[1:]
	}

	return dropped
}

func (r *Recent) withdraw(index int) []string {
	var dropped []string
	for topic := range r.indices {
		if discoveryResult(topic) {
			delete(r.indices, topic)
			dropped = append(dropped, topic)
		}
	}
	r.paths = nil
	r.bytes = 0
	r.omitted = true
	r.afterDrop = index + 1

	return dropped
}

// AfterDrop follows the last eviction or discovery change, or is zero.
// Only recheck implicit path mentions after that point. Older mentions
// could otherwise restore dropped rules on every continuation.
func (r *Recent) AfterDrop() int { return r.afterDrop }

// Indices returns the index of the last retained update by topic.
func (r *Recent) Indices() map[string]int { return r.indices }
