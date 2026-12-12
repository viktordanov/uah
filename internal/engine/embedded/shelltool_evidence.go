package embedded

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"slices"
	"strconv"
	"strings"

	"github.com/viktordanov/uah-core/harness/operation"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

// The remote job's output limit does not cover its handle. Limit the
// complete encoded value separately, including JSON escaping and framing.
const shellHandleBytes = 8 << 10

// A start records the assigned shell and log. A wait or stop needs only
// completed exits. Ends is read solely for bounded, older handles.
type shellHandle struct {
	ID    string            `json:"shell_id,omitempty"`
	Log   string            `json:"log,omitempty"`
	Exits []shellExit       `json:"exits,omitempty"`
	Ends  []engine.ShellEnd `json:"ends,omitempty"`
}

type shellExit struct {
	ID       string `json:"shell_id"`
	Ref      string `json:"ref"`
	ExitCode *int   `json:"exit_code"`
	Tail     string `json:"output_tail,omitempty"`
}

// A shell number alone can be reused. Match the launch's log and exact
// command without copying either into every wait. Neither a path nor
// an exec argument can contain NUL.
func shellRef(log, command string) string {
	sum := sha256.Sum256([]byte(log + "\x00" + command))

	return hex.EncodeToString(sum[:])
}

func validShellID(id string) bool {
	number, ok := strings.CutPrefix(id, "shell-")
	if !ok {
		return false
	}
	n, err := strconv.Atoi(number)

	return err == nil && n > 0 && strconv.Itoa(n) == number
}

func validShellExit(code *int) bool {
	return code != nil && *code >= 0 && *code <= 255
}

func validLaunch(log, command string) bool {
	return log != "" && command != "" && !strings.ContainsRune(log, 0) && !strings.ContainsRune(command, 0)
}

func verifiedExit(end engine.ShellEnd) (shellExit, bool) {
	if end.State != engine.ShellExited || !validShellExit(end.ExitCode) || !validShellID(end.ID) || !validLaunch(end.Log, end.Command) {
		return shellExit{}, false
	}
	exit := shellExit{ID: end.ID, Ref: shellRef(end.Log, end.Command), ExitCode: end.ExitCode}
	if *exit.ExitCode != 0 {
		exit.Tail = compaction.FailureTail(end.Tail)
	}

	return exit, true
}

// Reserve room for distinct exits before including any diagnostics. A
// wait may name every shell the session has ever started, many times.
// Leave the model-facing results and the operation's plan untouched.
func shellExits(ends []engine.ShellEnd) []shellExit {
	var exits []shellExit
	seen := map[string]bool{}
	left := shellHandleBytes - len(`{"exits":[]}`)
	for _, end := range ends {
		if seen[end.ID] {
			continue
		}
		exit, ok := verifiedExit(end)
		if !ok {
			continue
		}
		bare := exit
		bare.Tail = ""
		b, err := json.Marshal(bare)
		if err != nil || len(b)+1 > left {
			break
		}
		left -= len(b) + 1
		seen[exit.ID] = true
		exits = append(exits, exit)
	}
	for i, exit := range exits {
		if exit.Tail == "" {
			continue
		}
		b, err := json.Marshal(exit.Tail)
		cost := len(`,"output_tail":`) + len(b)
		if err != nil || cost > left {
			exits[i].Tail = ""
			continue
		}
		left -= cost
	}

	return exits
}

func (h shellHandle) encoded() jsontext.Value {
	if h.Ends != nil || h.ID == "" && len(h.Exits) == 0 {
		return nil
	}
	data, err := json.Marshal(h)
	if err != nil || len(data) > shellHandleBytes {
		return nil
	}

	return data
}

// A notification and a wait use the same launch reference. The launch's
// completion can be recorded after a fast shell has already exited.
func (h *toolHistory) shellEnd(start toolStart, end engine.ShellEnd) {
	if exit, ok := verifiedExit(end); ok {
		h.events = append(h.events, toolEvent{toolStart: start, end: &exit})
	}
}

func shellEvidence(st operation.RemoteJobState) (shellPlan, shellHandle, bool) {
	if st.Plan.Type != shellPlanType || st.Plan.Version != shellPlanVersion || st.TerminalError != "" || len(st.Handle) == 0 || len(st.Handle) > shellHandleBytes {
		return shellPlan{}, shellHandle{}, false // absent, unsupported or oversized legacy evidence
	}
	var plan shellPlan
	var handle shellHandle
	strict := jsonv2.RejectUnknownMembers(true)
	if jsonv2.Unmarshal(st.Plan.Data, &plan, strict) != nil || jsonv2.Unmarshal(st.Handle, &handle, strict) != nil {
		return shellPlan{}, shellHandle{}, false
	}

	return plan, handle, true
}

func (h *toolHistory) shellResult(start toolStart, st operation.RemoteJobState) {
	plan, handle, ok := shellEvidence(st)
	if !ok {
		return
	}
	if plan.Op == shellOpStart {
		h.shellLaunch(start, plan, handle)

		return
	}
	for _, exit := range handle.checkedExits(plan) {
		h.events = append(h.events, toolEvent{toolStart: start, end: &exit})
	}
}

func (h *toolHistory) shellLaunch(start toolStart, plan shellPlan, handle shellHandle) {
	if plan.CallID == "" || plan.CallID != start.CallID || plan.Shell == "" || len(plan.IDs) != 0 || plan.TimeoutMS != 0 {
		return
	}
	if !validShellID(handle.ID) || !validLaunch(handle.Log, plan.Command) || handle.Exits != nil || handle.Ends != nil {
		return
	}
	start.Directory, start.Command = plan.Directory, plan.Command
	key := shellKey{handle.ID, shellRef(handle.Log, plan.Command)}
	starts := h.launches[key]
	i, _ := slices.BinarySearchFunc(starts, start.Started, byLaunch)
	h.launches[key] = slices.Insert(starts, i, start)
}

func (p shellPlan) resultIDs() map[string]bool {
	if p.Shell != "" || p.Command != "" || p.Directory != "" || p.CallID != "" || len(p.IDs) == 0 {
		return nil
	}
	switch p.Op {
	case shellOpWait:
		if p.TimeoutMS < 0 {
			return nil
		}
	case shellOpKill:
		if len(p.IDs) != 1 || p.TimeoutMS != 0 {
			return nil
		}
	default:
		return nil
	}
	ids := map[string]bool{}
	for _, raw := range p.IDs {
		id := strings.TrimSpace(raw) // shells.find accepts the same spelling
		if !validShellID(id) {
			return nil
		}
		ids[id] = true
	}

	return ids
}

// Validate every link before adding any event. In particular a malformed
// wait cannot smuggle in a successful exit for a different launch.
func (h shellHandle) checkedExits(plan shellPlan) []shellExit {
	if h.ID != "" || h.Log != "" || h.Exits != nil && h.Ends != nil {
		return nil
	}
	ids := plan.resultIDs()
	if len(ids) == 0 {
		return nil
	}
	for _, end := range h.Ends {
		if _, ok := ids[end.ID]; !ok {
			return nil
		}
		if end.State == engine.ShellRunning || end.State == engine.ShellKilled {
			// A single snapshot cannot also report this shell as exited.
			ids[end.ID] = false
			continue
		}
		exit, ok := verifiedExit(end)
		if !ok {
			return nil
		}
		h.Exits = append(h.Exits, exit)
	}

	return uniqueExits(h.Exits, ids)
}

func uniqueExits(exits []shellExit, ids map[string]bool) []shellExit {
	var out []shellExit
	seen := map[string]shellExit{}
	for _, exit := range exits {
		if !ids[exit.ID] || !validShellExit(exit.ExitCode) || len(exit.Ref) != sha256.Size*2 {
			return nil
		}
		if _, err := hex.DecodeString(exit.Ref); err != nil {
			return nil
		}
		if first, ok := seen[exit.ID]; ok {
			if first.Ref != exit.Ref || *first.ExitCode != *exit.ExitCode {
				return nil
			}

			continue
		}
		if *exit.ExitCode == 0 {
			exit.Tail = ""
		} else {
			exit.Tail = compaction.FailureTail(exit.Tail)
		}
		seen[exit.ID] = exit
		out = append(out, exit)
	}

	return out
}
