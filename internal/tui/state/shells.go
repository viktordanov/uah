package state

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/cmdparse"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// Background shells (the [design](../../../docs/design/background-shells.md)):
// the agent starts one with Bash's background argument, and the session's
// engine.ShellUpdated events keep State.shells. /ps lists them and stops
// them; ctrl+c's quit stops them all, so it asks twice while one runs.

// EffStopShells stops the session's background shells by ID.
type EffStopShells struct{ IDs []string }

func (EffStopShells) effect() {}

const (
	cmdPsName = "ps"
	psStop    = "stop"
)

// The background shell tools, and the label of a Bash call that starts a
// shell.
const (
	toolWaitShell  = "wait_shell"
	toolKillShell  = "kill_shell"
	verbBackground = "BG"
)

// shellCallParts are a wait_shell's or kill_shell's line: WAIT shell-1,
// shell-2 or KILL shell-1, not its JSON.
func shellCallParts(name, arguments string) (string, []cmdparse.Part) {
	var args struct {
		IDs []string `json:"shell_ids"`
		ID  string   `json:"shell_id"`
	}
	_ = json.Unmarshal([]byte(arguments), &args)
	if name == toolKillShell {
		return "KILL", []cmdparse.Part{{Text: args.ID}}
	}

	return labelWait, []cmdparse.Part{{Text: strings.Join(args.IDs, ", ")}}
}

// onShellUpdated keeps the shell's latest update, puts its ID on the line
// of the Bash call that started it, and says in the transcript when one
// ends.
func (s *State) onShellUpdated(e engine.ShellUpdated) {
	i := slices.IndexFunc(s.shells, func(u engine.ShellUpdated) bool { return u.ID == e.ID })
	s.shells = slices.Clone(s.shells)
	if i < 0 {
		s.shells = append(s.shells, e)
		if e.CallID != "" {
			s.update("call:"+e.CallID, func(it *Item) {
				it.Parts = append([]cmdparse.Part{{Text: e.ID + " ", Style: cmdparse.Dim}}, it.Parts...)
			})
		}

		return
	}
	was := s.shells[i].State
	if was != engine.ShellRunning && e.State == engine.ShellRunning {
		return // an end is final; a running update that arrives late is stale
	}
	s.shells[i] = e
	if was == engine.ShellRunning && e.State != engine.ShellRunning {
		s.shellEnded(e)
	}
}

// shellEnded updates the call that started the shell, in place: how it
// ended and how long it ran. A line of its own only without that call.
func (s *State) shellEnded(e engine.ShellUpdated) {
	if e.CallID != "" && s.update("call:"+e.CallID, func(it *Item) {
		endCall(it, e.State == engine.ShellKilled, e.ExitCode, e.Ended.Sub(e.Started))
	}) {
		return
	}
	s.routine(session.LevelInfo, shellEndedLine(e))
}

// endCall marks a background call with how its shell ended. A shell that
// exits with an error fails its call.
func endCall(it *Item, killed bool, exit int, ran time.Duration) {
	if ran > 0 {
		it.Duration = ran
	}
	switch {
	case killed:
		it.Ended = "stopped"
	case exit != 0:
		it.Tool, it.Detail, it.Ended = ToolFailed, fmt.Sprintf("exit %d", exit), fmt.Sprintf("exited %d", exit)
	default:
		it.Ended = "exited 0"
	}
}

// messageNotice is the line of a notification the agent was sent. A
// shell's end marks the call that started the shell instead, and keeps its
// line for the detailed view; without that call, the line is routine.
func (s *State) messageNotice(id, text, note string) Item {
	it := Item{Kind: KindNotice, Key: "msg:" + id, Text: note, Level: session.LevelInfo}
	if _, shell := engine.ParseShellNotification(text); shell {
		it.Raw = text
		if call := s.tellShell(text, len(s.Items)); call != "" {
			it.Level = LevelDebug
			s.told(it.Key, call)
		} else {
			it.Routine = true
			s.untold = append(slices.Clip(s.untold), it.Key)
		}
	}

	return it
}

// told remembers which call a shell notification ended, so a page that
// replays the call without the notification gets the end again.
func (s *State) told(notice, call string) {
	if s.tells[notice] == call {
		return
	}
	s.tells = maps.Clone(s.tells) // a copied State keeps its own
	if s.tells == nil {
		s.tells = map[string]string{}
	}
	s.tells[notice] = call
}

// takeShells keeps a page's shell notifications as the transcript's, as
// the page's items join it.
func (s *State) takeShells(page *State) {
	for _, key := range page.untold {
		if _, told := s.tells[key]; !told && !slices.Contains(s.untold, key) {
			s.untold = append(slices.Clip(s.untold), key)
		}
	}
	for notice, call := range page.tells {
		s.told(notice, call)
	}
}

// retellShells gives the shell notifications without a call another try,
// and ends again a call that a page replayed without its notification,
// after a page joined the transcript or a launch finished.
func (s *State) retellShells() {
	var kept []string
	for _, key := range s.untold {
		i, ok := s.index.at(key)
		if !ok {
			continue
		}
		call := s.tellShell(s.Items[i].Raw, i)
		if call == "" {
			kept = append(kept, key)

			continue
		}
		s.told(key, call)
		s.update(key, func(it *Item) { it.Level, it.Routine = LevelDebug, false }) // its call says it now
	}
	s.untold = kept
	for notice, call := range s.tells {
		n, ok := s.index.at(notice)
		c, found := s.index.at(call)
		if !ok || !found || s.Items[c].Told {
			continue
		}
		if end, ok := engine.ParseShellNotification(s.Items[n].Raw); ok {
			s.update(call, func(it *Item) { endFrom(it, end) })
		}
	}
}

// tellShell marks the call that started a shell when the agent is told
// the shell ended, and returns its key; "" when no call before item
// before started it.
func (s *State) tellShell(text string, before int) string {
	end, ok := engine.ParseShellNotification(text)
	if !ok {
		return ""
	}
	for _, u := range s.shells {
		if u.ID == end.ID && u.CallID != "" && s.update("call:"+u.CallID, func(it *Item) { it.Told = true }) {
			return "call:" + u.CallID
		}
	}
	// A saved session keeps no shell updates: the latest launch of that
	// shell started it, else the latest launch of its command, and the
	// notification says how it ended.
	want, byCommand := oneLine(end.Command), ""
	for i := before - 1; i >= 0; i-- {
		it := &s.Items[i]
		if it.Kind != KindTool || it.Verb != verbBackground || it.Tool != ToolOK || it.Told || it.Ended != "" {
			continue
		}
		if it.shell == end.ID {
			byCommand = it.Key

			break
		}
		if byCommand == "" && it.shell == "" && oneLine(it.Command) == want {
			byCommand = it.Key
		}
	}
	if byCommand == "" {
		return ""
	}
	s.update(byCommand, func(it *Item) { endFrom(it, end) })

	return byCommand
}

// endFrom ends a background call as its notification says.
func endFrom(it *Item, end engine.ShellEnd) {
	exit := 0
	if end.ExitCode != nil {
		exit = *end.ExitCode
	}
	ran, _ := time.ParseDuration(end.Ran)
	endCall(it, end.State == engine.ShellKilled, exit, ran)
	it.Told = true
}

// launchedShell is the shell a background launch's output names:
// "Background shell shell-1 started (process group 4242). …".
func launchedShell(output string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(output), "Background shell ")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, " ")

	return id
}

// shellEndedLine says how a shell ended: "background shell shell-1 exited 0
// after 3m12s: npm run build".
func shellEndedLine(e engine.ShellUpdated) string {
	how := fmt.Sprintf("exited %d", e.ExitCode)
	if e.State == engine.ShellKilled {
		how = "was stopped"
	}

	return fmt.Sprintf("background shell %s %s after %s: %s", e.ID, how, e.Ended.Sub(e.Started).Round(time.Second), shortCommand(e.Command))
}

// RunningShells counts the session's background shells that run.
func (s State) RunningShells() int {
	n := 0
	for _, u := range s.shells {
		if u.State == engine.ShellRunning {
			n++
		}
	}

	return n
}

// cmdPs lists the session's background shells, or stops them: /ps stop
// <id>, or /ps stop all.
func cmdPs(s *State, args string) []Effect {
	word, rest, _ := strings.Cut(strings.TrimSpace(args), " ")
	rest = strings.TrimSpace(rest)
	switch {
	case word == "":
		listShells(s)

		return nil
	case word == psStop && rest == "all":
		// Every shell: one that ended may have left children running in
		// its process group, which the engine stops too.
		ids := make([]string, 0, len(s.shells))
		for _, u := range s.shells {
			ids = append(ids, u.ID)
		}
		if len(ids) == 0 {
			s.notice(session.LevelInfo, "no background shells in this session")

			return nil
		}

		return []Effect{EffStopShells{IDs: ids}}
	case word == psStop && rest != "":
		return []Effect{EffStopShells{IDs: strings.Fields(rest)}}
	}
	s.notice(session.LevelWarning, "usage: /ps, /ps stop <id>, or /ps stop all")

	return nil
}

// listShells lists the session's background shells, running ones first.
func listShells(s *State) {
	if len(s.shells) == 0 {
		s.notice(session.LevelInfo, "no background shells in this session; the agent starts one with Bash's background argument")

		return
	}
	var b strings.Builder
	for _, u := range s.shells {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		switch u.State {
		case engine.ShellRunning:
			fmt.Fprintf(&b, "%s · running %s · process group %d · %s", u.ID, s.Now.Sub(u.Started).Round(time.Second), u.Group, shortCommand(u.Command))
		case engine.ShellKilled:
			fmt.Fprintf(&b, "%s · stopped · %s", u.ID, shortCommand(u.Command))
		default:
			fmt.Fprintf(&b, "%s · exited %d · %s", u.ID, u.ExitCode, shortCommand(u.Command))
		}
		fmt.Fprintf(&b, "\n  log: %s", u.Log)
	}
	b.WriteString("\n/ps stop <id> or /ps stop all stops them; quitting stops them all")
	s.notice(session.LevelInfo, b.String())
}

// shellNote reads a <background_shell_notification>, which a shell's end
// sends the agent, as a line of the transcript.
func shellNote(text string) (string, bool) {
	end, ok := engine.ParseShellNotification(text)
	if !ok {
		return "", false
	}

	return fmt.Sprintf("the agent was told that background shell %s %s", end.ID, end.State), true
}

// shortCommand is a command on one line, cut to fit a list.
func shortCommand(command string) string {
	text := oneLine(command)
	if r := []rune(text); len(r) > 80 {
		text = string(r[:79]) + "…"
	}

	return text
}

// quitHint asks for a second ctrl+c, naming what quitting stops.
func quitHint(running bool, shells int) string {
	var what []string
	if running {
		what = append(what, "the run")
	}
	switch shells {
	case 0:
	case 1:
		what = append(what, "1 background shell")
	default:
		what = append(what, fmt.Sprintf("%d background shells", shells))
	}

	return "press ctrl+c again to stop " + strings.Join(what, " and ") + " and quit"
}

// onBridgeCalled marks calls made by scripts without changing the tool's label.
func (s *State) onBridgeCalled(e engine.ToolBridgeCalled) {
	state := ToolOK
	if !e.OK {
		state = ToolFailed
	}
	verb, parts := "MCP", mcpParts(e.Name, e.Arguments)
	if e.Name == ComputerUseToolName {
		verb, parts = "", []cmdparse.Part{plain(oneLine(e.Arguments))}
	}
	parts = append(parts, dim(" · uah tool"))
	s.put(Item{
		Kind: KindTool, Key: s.nextKey("bridge"), Name: e.Name, Verb: verb, Parts: parts,
		Tool: state, Started: e.At.Add(-e.Duration), Duration: e.Duration, ErrorLine: oneLine(e.Error),
	})
}
