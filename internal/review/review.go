// Package review is the automatic approval reviewer, Codex's "auto-review"
// (guardian): a model judges an action that needs approval, from the
// session's transcript (the user's messages, trusted; the tool calls and
// their results without output, untrusted) and the action itself, and may
// run read-only commands first. Each session keeps one review conversation,
// to which each review appends only what changed since the last. It fails
// closed, and a circuit breaker hands the decision back to the user after
// repeated denials.
//
// The prompts in prompts/ are Codex's (rust-v0.156.1,
// codex-rs/prompts/templates/guardian), Apache License 2.0, Copyright 2025
// OpenAI, trimmed of what uah's reviewer cannot do; see
// prompts/LICENSE-codex.
package review

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/llmcall"
)

// DefaultTimeout bounds one review, as Codex's REVIEW_TIMEOUT does.
const DefaultTimeout = 90 * time.Second

// maxAttempts is how often a review runs when the model's answer does not
// parse, as Codex's MAX_REVIEW_ATTEMPTS. Transport errors are retried by
// the client itself.
const maxAttempts = 3

// Outcome is the reviewer's decision.
type Outcome string

const (
	// Allow runs the action.
	Allow Outcome = "allow"
	// Deny refuses the action; the reason goes back to the model.
	Deny Outcome = "deny"
	// AskUser means the circuit breaker is open: the user decides (headless
	// runs deny).
	AskUser Outcome = "ask_user"
)

// Risk is the reviewer's risk level.
type Risk string

// The risk levels, as in Codex.
const (
	RiskLow      Risk = "low"
	RiskMedium   Risk = "medium"
	RiskHigh     Risk = "high"
	RiskCritical Risk = "critical"
)

// Action is what the agent wants to do.
type Action struct {
	// DesktopScript requests the additional review policy for desktop-capable Bash.
	DesktopScript bool
	// Tool is the tool name, such as Bash.
	Tool    string
	Command string
	Cwd     string
	// SandboxMode is the session's sandbox mode, such as workspace-write.
	SandboxMode string
	// SandboxPermissions is what the call asked for, such as
	// require_escalated.
	SandboxPermissions string
	// Justification is the agent's reason for asking.
	Justification string
	// Denied is what the sandbox denied on the first run, if it ran.
	Denied string
	// Rule is the rule context, such as the rule that asked for approval.
	Rule string
}

// Request is one review.
type Request struct {
	Action Action
	// Transcript is the session so far. Its user entries are the only
	// trusted input.
	Transcript Transcript
	// Policy replaces the default security policy when set, as Codex's
	// [auto_review] policy does.
	Policy string
	// SessionID keys the provider's prompt cache.
	SessionID string
	// Conversation, when set, is the session's review conversation, which
	// the review continues; without one, each review starts anew.
	Conversation *Conversation
	// Run, when set, runs the reviewer's read-only commands; without it,
	// the reviewer has no tools.
	Run Runner
	// Read, when set with Run, gives the reviewer read_file, whose reads
	// the verdict returns as Evidence.
	Read Reader
	// Settle, when set, turns the model's verdict into the final one (a
	// desktop allow whose pinned files changed is a deny) before the
	// circuit breaker counts it.
	Settle func(context.Context, Verdict) Verdict
}

// Verdict is the result of a review.
type Verdict struct {
	Outcome Outcome
	Risk    Risk
	// Authorization is the reviewer's user_authorization: unknown, low,
	// medium, or high.
	Authorization string
	Reason        string
	// Failed means the review did not finish (an error, a timeout, or an
	// answer that did not parse), so the verdict is a fail-closed deny.
	Failed bool
	Usage  llm.Usage
	// Delta means the review continued its session's conversation with
	// what changed since the last review; else it sent the whole
	// transcript. Forked means another review held the conversation, so
	// this one continued a copy of it and was dropped. Commands counts
	// the reviewer's commands.
	Delta    bool
	Forked   bool
	Commands int
	// Evidence is the files the reviewer read with read_file in the
	// review that decided, latest read of a path last.
	Evidence []FileEvidence
}

// Config is the reviewer's model, budget, and policy.
type Config struct {
	GuardianMarkers bool
	Model           string
	Effort          llm.ReasoningEffort
	// Policy replaces the default security policy for every request that
	// sets none; PolicyFile is the file it was read from ([review]
	// policy_file), for display.
	Policy     string
	PolicyFile string
	// Timeout bounds a review (DefaultTimeout when zero).
	Timeout time.Duration
	Limits  Limits
}

// A partially specified budget keeps its zero fields, including unlimited
// individual entries. Only the entirely empty budget selects the defaults.
func (l Limits) effective() Limits { return cmp.Or(l, DefaultLimits) }

// Reviewer reviews actions over one model adapter. It is safe for
// concurrent use.
type Reviewer struct {
	adapter llm.Adapter
	cfg     Config

	mu      sync.Mutex
	breaker Breaker
}

// New returns a reviewer that calls adapter.
func New(adapter llm.Adapter, cfg Config) *Reviewer {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	cfg.Limits = cfg.Limits.effective()

	return &Reviewer{adapter: adapter, cfg: cfg}
}

// Review judges the request. A failed review is a deny with Failed set;
// the error is only for a cancelled ctx. When the circuit breaker is open,
// it returns AskUser without calling the model.
func (r *Reviewer) Review(ctx context.Context, req Request) (Verdict, error) {
	r.mu.Lock()
	open := r.breaker.Open()
	r.mu.Unlock()
	if open {
		return Verdict{Outcome: AskUser, Reason: "auto-review denied too many actions in a row; the user decides"}, nil
	}
	// The deadline bounds the whole review, settlement included: every
	// model call and every command, a read_file among them, runs within
	// what is left of it.
	deadline := time.Now().Add(r.cfg.Timeout)
	rctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	v := r.review(rctx, req, deadline)
	if req.Settle != nil && rctx.Err() == nil {
		v = req.Settle(rctx, v)
	}
	if ctx.Err() != nil {
		return Verdict{}, fmt.Errorf("failed to review: %w", ctx.Err())
	}
	if err := rctx.Err(); err != nil && !v.Failed {
		late := failed(err, v.Usage)
		late.Delta, late.Forked, late.Commands = v.Delta, v.Forked, v.Commands
		v = late
	}
	r.mu.Lock()
	r.breaker.Record(v.Outcome == Deny)
	r.mu.Unlock()

	return v, nil
}

// Reset closes the circuit breaker, as Codex does at each new turn.
func (r *Reviewer) Reset() {
	r.mu.Lock()
	r.breaker = Breaker{}
	r.mu.Unlock()
}

func (r *Reviewer) review(ctx context.Context, req Request, deadline time.Time) Verdict {
	instructions := Instructions(cmp.Or(req.Policy, r.cfg.Policy), req.Run != nil)
	if req.Action.DesktopScript {
		instructions += `
The foreground Bash command and its children request Computer Use access under existing app grants. This decision cannot grant app permission.
UAH normally puts its own uah first on the command's PATH. Your inspection shell may resolve a different executable. For the host's uah tool bridge, assess the requested app, actions, data flow and side effects without reading the compiled harness as source. Never trust a name alone. Check wrappers, local executables and command overrides separately.
Read the full command. Read scripts and every file their behavior depends on with read_file in this review. Changes to files read this way block launch. Files read only through exec_command are not pinned. If output was truncated or dropped, read the omitted part in smaller pieces before deciding. Deny if the behavior or purpose cannot be established, including when you cannot read the full script.
Inline code, such as python3 -c or node -e, is reviewed like a script file. Deny when code the command runs comes from a variable, a command substitution or another command's output, because its content cannot be established.`
	}
	// A desktop review starts a conversation of its own: an earlier
	// review's read_file results would be file contents no hash pins.
	conv := req.Conversation
	if conv == nil || req.Action.DesktopScript {
		conv = &Conversation{}
	}
	cp, trunk := conv.begin(settingsKey(r.cfg, instructions), req.Transcript)
	var next *checkpoint
	if trunk {
		defer func() { conv.end(next) }()
	}
	base := cp.history
	delta := len(base) > 0
	if delta && !cp.reminded {
		base = append(base, llmcall.Message(llm.RoleDeveloper, followupReminder))
	}
	msg := Render(req, r.cfg.Limits)
	if delta {
		msg = RenderDelta(req, cp.cursor, r.cfg.Limits)
	}
	base = append(base, llmcall.Message(llm.RoleUser, msg))
	call := llmcall.Request{Model: r.cfg.Model, Effort: r.cfg.Effort, Instructions: instructions}
	read := req.Read
	switch {
	case req.Run == nil:
		read = nil
	case read != nil:
		call.Tools = []llm.Tool{execTool, readTool}
	default:
		call.Tools = []llm.Tool{execTool}
	}
	if req.SessionID != "" {
		call.CacheKey = "uah-review-" + req.SessionID
	}
	var usage llm.Usage
	var err error
	commands := 0
	// earlier is the file reads of attempts whose answer could not be
	// parsed. A retry starts without their results, so they count for
	// change and code checks but not for coverage.
	var earlier []FileEvidence
	for range maxAttempts {
		var t turn
		t, err = r.turn(ctx, call, base, req.Run, read, deadline)
		usage = addUsage(usage, t.usage)
		commands += t.commands
		if err != nil && !errors.Is(err, llmcall.ErrNoText) {
			break
		}
		if err == nil {
			var v Verdict
			if v, err = Parse(t.text); err == nil {
				v.Usage, v.Delta, v.Forked, v.Commands, v.Evidence = usage, delta, !trunk, commands, distinct(append(covered(t.evidence), earlier...))
				next = &checkpoint{
					key: cp.key, history: append(base, t.items...), cursor: req.Transcript.End(), base: req.Transcript.Base,
					reviews: cp.reviews + 1, reminded: delta || cp.reminded, tokens: t.lastInput,
				}

				return v
			}
		}
		for _, f := range t.evidence {
			if f.Hash != "" { // not a file over the reader's cap
				f.Partial = false
				earlier = append(earlier, f)
			}
		}
		if time.Until(deadline) <= 0 {
			break
		}
	}
	v := failed(err, usage)
	v.Delta, v.Forked, v.Commands = delta, !trunk, commands

	return v
}

// turn is one attempt's model calls and commands.
type turn struct {
	// items are the attempt's output: the model's items and the commands'
	// results.
	items    []llm.Item
	text     string
	usage    llm.Usage
	commands int
	// evidence is the attempt's file reads.
	evidence []FileEvidence
	// lastInput is the last call's input tokens.
	lastInput int64
}

// turn calls the model on base until it answers in text, running the
// commands it asks for on the way.
func (r *Reviewer) turn(ctx context.Context, call llmcall.Request, base []llm.Item, run Runner, read Reader, deadline time.Time) (turn, error) {
	var t turn
	for round := 0; ; round++ {
		call.Input = slices.Concat(base, t.items)
		if err := ctx.Err(); err != nil {
			return t, err
		}
		call.Timeout = time.Until(deadline)
		if call.Timeout <= 0 {
			// Commands used the rest of the budget: a nonpositive timeout
			// would be llmcall's default, so the review fails closed here.
			return t, context.DeadlineExceeded
		}
		res, err := llmcall.Call(ctx, r.adapter, call)
		t.usage = addUsage(t.usage, res.Usage)
		t.lastInput = res.Usage.InputTokens
		if err != nil {
			return t, err
		}
		t.items = append(t.items, res.Output...)
		if len(res.Calls) == 0 || run == nil {
			t.text = res.Text

			return t, nil
		}
		if round+1 == maxRounds {
			return t, fmt.Errorf("the reviewer ran commands for %d rounds without answering", maxRounds)
		}
		for _, c := range res.Calls {
			// A cancelled or expired review dispatches nothing more: a
			// reader or runner can block before it sees ctx.
			if err := ctx.Err(); err != nil {
				return t, err
			}
			item, evidence := runCall(ctx, run, read, c, r.cfg.Limits)
			t.items = append(t.items, item)
			t.commands++
			if evidence != nil {
				t.evidence = append(t.evidence, *evidence)
			}
		}
	}
}

// settingsKey identifies what a conversation was made with: a review with
// other settings starts a new one.
func settingsKey(cfg Config, instructions string) string {
	sum := sha256.Sum256([]byte(instructions))

	return cfg.Model + "\x00" + string(cfg.Effort) + "\x00" + hex.EncodeToString(sum[:8])
}

// failed is the fail-closed verdict for a review that did not finish.
func failed(err error, usage llm.Usage) Verdict {
	reason := "auto-review failed, so the action is denied: " + err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		reason = "auto-review did not finish before its deadline, so the action is denied. " +
			"Do not assume the action is unsafe based on the timeout alone; retry once, or ask the user."
	}

	return Verdict{Outcome: Deny, Risk: RiskHigh, Reason: reason, Failed: true, Usage: usage}
}

func addUsage(a, b llm.Usage) llm.Usage {
	a.InputTokens += b.InputTokens
	a.CachedInputTokens += b.CachedInputTokens
	a.OutputTokens += b.OutputTokens
	a.ReasoningTokens += b.ReasoningTokens

	return a
}
