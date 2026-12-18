# A subagent's questions, and PR #12

Research for ledger item 162, 2026-12-03. No product code changed. Paths are from branch `ledger/162-prompts-below-root` (1eaf9988).

1. [Today](#today)
2. [The design](#the-design)
3. [PR #12](#pr-12)
4. [For the owner](#for-the-owner)

## Today

**A subagent's approval reaches the user through its parent.**

- The manager gives each child session its own approver: `opts.Ask = m.askFor(c)` (`internal/agents/manager.go:309`). The session uses it in place of its own ask (`askOverride`, `internal/session/approvals.go:88`).
- `askFor` (`internal/agents/ask.go:14`) calls the parent's ask, `m.parents[c.parent].Ask` (line 17). It puts `agent <nickname>: ` before the justification (line 27). The prompt ends when the child is interrupted or closed (`c.asks`, line 25). While it is open, the child's stall clock stops (`m.asking`, lines 28 and 37, read at `internal/agents/child.go:545`).
- The parent's ask is the parent run's `AskAnytime` (`internal/engine/embedded/tools.go:231`, `engine.AgentParent.Ask` at `internal/engine/subagents.go:111`). That is the parent session's `askFunc(true)` (`internal/session/runs.go:32`). "Anytime" means that the prompt stays open after the parent's run ends (`internal/session/approvals.go:174`).
- A nested child asks the same way. Its parent is a child session, whose ask is that child's `askFor`. So the prompt goes up one level at a time to the root session, and gets one `agent <nickname>: ` per level.
- The TUI shows the approval in the panel above the composer (`internal/tui/render/screen.go:331`). The agent view gives way to it: the session's screen shows while an approval or a question waits (`internal/tui/render/screen.go:53`).

**A subagent's `request_user_input` is refused in two places.**

- A plain child is not offered the tool (`offersQuestions`, `internal/engine/embedded/questiontool.go:117`). It can only ask its parent, in its final answer ([questions](questions.md#the-design), item 2). Since 1.24.3 it is offered the tool, for its parent's prompt cache, and its call is refused.
- A child started with `fork_context` is offered the tool. Thus its tools stay its parent's, and its first request keeps the parent's prompt cache. A call is refused with Codex's text, "request_user_input can only be used by the root thread" (`questiontool.go:41` and `:151`, with `root` set at `tools.go:92`). This copies Codex, which refuses every thread but the root ([questions](questions.md#what-codex-does)).

**The root agent's question.**

- The translator calls `engine.Options.AskUser` (`questiontool.go:160`). In an interactive session this is `Session.askUser` (`internal/session/questions.go:70`). It emits `QuestionsAsked` and waits for `AnswerQuestions`, with no time limit.
- The answers return as the call's result, through a remote job that completes at once (`questiontool.go:164`). The session file keeps the questions and the answers.
- The TUI queues questions in `State.Questions` and shows the first one as a picker (`internal/tui/state/questions.go:81`). Approvals show before questions (`screen.go:331-334`). Esc interrupts the run (`internal/tui/state/questions.go:162-169`).
- A question is a run's prompt only. The session cancels it at once when no run is live (`internal/session/questions.go:99-103`). It also cancels every question when the run ends (`declinePending`, `internal/session/approvals.go:200`).
- `uah exec` does not offer the tool: `askUser` is false when the session is not interactive (`internal/app/setup.go:144`). A non-interactive session refuses a call with `questionNoUser` (`questiontool.go:48`).

## The design

Ask a child's questions the way the child's approvals are asked: through the parent, up to the root session, with the asking agent named.

**The path.**

1. `engine.AgentParent` gets an `AskUser` field next to `Ask`. The parent run fills it with an "anytime" version of the session's `askUser`.
2. The manager gives each child a question asker, `m.questionsFor(c)`, next to `askFor(c)`. It calls the parent's `AskUser`, uses `c.asks` and `m.asking` as `askFor` does, and adds the child to the request.
3. `session.Options` gets an override for `AskUser`, as `Options.Ask` overrides the approver. Today a child's session has the root's `Interactive` flag. Without the override, its question goes into the child's own stream, where nobody answers it.
4. The engine offers the tool to every child whose session has an asker, and removes the root-only refusal. `/review`'s reviewer still does not get the tool (its scope leaves it out).
5. The answers return to the asking child's call only. No change is necessary for this: the child's translator waits for its own answers, and its session file keeps them.

**Who asks.** `engine.QuestionRequest` and `session.QuestionsAsked` get the asking agent: its ID and its nickname path (`Ada › Rex` for a grandchild). Use a field, not text in the header. The header has a 12-character limit, and the answers must stay as the user gave them. Each level adds its child's nickname to the front of the path. The picker shows the path in its frame: `? Migration · agent Ada`. When the user answers, the main transcript gets one line, as an approval does: `Ada asked: Migration → Rename in place`.

**The session.** A child's question must stay open after the parent's run ends, as approvals do since review finding 1 in [subagents](subagents.md#validation). Questions get the `anytime` flag that approvals have. `onQuestions` accepts an anytime question when no run is live. `declinePending` cancels only the run's own questions, unless the session closes.

**Cases.**

- **Several subagents ask at once.** `State.Questions` is already a queue. The picker shows one set of questions at a time, oldest first. Approvals still go first. No new mechanism is necessary.
- **The user types, or another view is open.** Nothing moves the user. The panel shows above the composer, and the draft stays. In the agent view, the session's screen shows the panel, as it does for an approval. The picker's keys already reach the picker while a view is open (`questionIntent`, `internal/tui/bubble/keys.go:198`).
- **Esc on a child's question.** Esc interrupts the asking child only, not the root run. The interrupt ends the question through `c.asks`, and the call gets Codex's cancelled text. The child stays `interrupted`, and `send_input` or a message in its view starts it again. Today esc interrupts the root run, which stops every child too.
- **`uah exec`.** The parent's `AskUser` is nil. Then the child is not offered the tool, as its parent is not. A non-interactive session that offers the tool refuses a child's call at once with `questionNoUser`, as it refuses the root's.
- **Nested subagents.** The chain is the approval chain. A grandchild asks its parent's asker, which asks the root. Interrupting or closing any agent on the path ends the question.
- **Timeouts.** None, as for the root's question and for approvals. The child's stall clock stops while it asks (`m.asking`), because the user's time is not the child's. A parent that calls `wait_agent` gets `running` when its timeout ends, as for a child that waits for an approval.

**What changes for the model.** A plain child gets one more tool. Its tool list then matches its parent's, which can help the prompt cache. The system prompt does not change: a child's prompt is its parent's, and hunk 4 already says "When the `request_user_input` tool is available" (`internal/instructions/codex.go:43`). This is a deliberate difference from Codex, which refuses every thread but the root. Record it in [questions](questions.md) when it is built.

## PR #12

[PR #12](https://github.com/viktordanov/uah/pull/12), "Let PostToolUse hooks request an agent view switch", by mwotton: open, +259 −41, 16 files.

**The author's problem.** A user asks the main agent to start a child, to work with that child directly. The child starts, but the user must find it and open its view with `/agents <name>`.

**The author's design.**

- A new hook output on a successful `PostToolUse`: `hookSpecificOutput.agentFocus`. From the root session, `{"target": "<child ID>"}` asks to open a working direct child. From the viewed child, `{}` asks to go back to the main view. The plugin gives the tool that the hook matches.
- The session emits a transient event, `AgentFocusRequested`. The agents' watch log does not keep it, so reopening a view does not switch again.
- The TUI decides. It switches only when the composer is empty and no approval, question, picker, or search is open (`canChangeAgentFocus`). It examines this again when the watch opens. An intent counter (`watchIntent`, `watchPending`) stops a slow open from undoing what the user did meanwhile.

**What to take.**

- The rule that the TUI decides, and never moves a user who types or answers a prompt.
- A focus request is transient, never replayed from a log or a loaded session.
- The intent counter for an asynchronous open. Any switch that our own design adds has the same race.
- The problem itself: a handoff to a child is a real use. The child's start line or toast can show the key that opens its view.

**What not to take, and why.**

- **Hook output as the control channel for the screen.** The hooks copy Claude Code's protocol, and `agentFocus` is not part of it. A hook result that changes the layout is a new kind of output, and it binds the hook protocol to one client. The model also gets no way to request the switch, unless a plugin adds an MCP tool for the hook to match.
- **The two shapes of one field.** `target` from the root and `{}` from a child are two requests with different rules, checked in `addSpecific` by `ParentSessionID`. A request in the wrong shape is dropped without a message.
- **The size.** About 260 lines, mostly in the shell's watch logic, for one switch that the user can do with one key (alt+→).

If the owner wants a switch that a program requests, add it as a session event from one source that the TUI already trusts, with the same rules that PR #12 uses. Do not add it as hook output.

**PR #12 and a child's questions.** They touch the same place, the agent view, but solve different problems. A child's question needs no automatic jump: the session's screen already shows the panel above any view. A jump would also break PR #12's own rule, because the user can be in the middle of a draft. One small link is useful: a key in the question's panel that opens the asking agent's view, to read its transcript before the answer. The panel stays on top while the question waits, so the user returns to it with no extra key. That key is the user's action, not a request from a hook.

## For the owner

1. **Children ask the user directly.** Do you accept the difference from Codex, whose subagents never ask?
2. **Esc on a child's question** interrupts only that child. The other choice is to cancel the question and let the child continue with its own judgment.
3. **PR #12.** Do you want a handoff switch at all? If yes, use a session event that the TUI trusts, not hook output. If no, the key hint on the child's start line is enough.
