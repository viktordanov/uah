<!-- memoria:section id="overview" files="persistent.go adapt.go" -->
# Persistent mode texts

`internal/persistent` is Codex's persistent mode (effort `persistent`) as data: the developer messages that turn it on and off, the turn's time budget and its renewal, the parser that tells them apart in a history, what a compaction keeps of them, and the changes that fit the catalog's text to uah's tools. It does no I/O and imports no uah package. The session decides when to send them ([sessions](../session/README.md#persistent-mode)), the engine sends the effort as `disabled`, and the [design record](../../docs/design/persistent-mode.md) has Codex's behavior, checked at `main` d5532b08a1, and the decisions.

<!-- memoria:export id="summary" -->
At effort `persistent`, on a model whose catalog entry has the mode (gpt-6.3-astra), the root session's requests send effort `disabled`, and Codex's developer messages tell the model: the instructions when the mode turns on, a removal notice when it turns off, and each run's time budget with a deadline 24 hours away, renewed every 12 hours. A compaction keeps them, a resume knows them, and subagents never run the mode.
<!-- /memoria:export -->

| Function | Gives |
| --- | --- |
| `ModeMessage(instructions, replace)` | `<persistent_mode>` with the instructions, after Codex's replacement notice when `replace` |
| `RemovalMessage()` | `<persistent_mode>` with Codex's removal notice |
| `Budget.Message(deadline)` | the budget's instructions in `<developer_instructions>`, then the deadline template with `{{ deadline }}` set |
| `Budget.Renewal(deadline)` | the renewal: the deadline message and "This replaces the previous task deadline." |
| `BudgetOffNotice` | "The previous reasoning budget and deadline no longer apply." |
| `FormatDeadline(t)` | `2006-01-02 15:04:05 UTC`, as Codex formats it |
| `Parse(text)` | which of these a developer message is (`Kind`), with the instructions |
| `Kept(texts)` | of the developer messages a compaction covers, the instructions in force and the last budget, in full form |
| `Adapt(instructions, budget)` | the catalog's text with Codex's tool names replaced or removed (see the design record's table) |

Tests (`persistent_test.go`): each message's exact text, the parser on each, what a compaction keeps after on, off, replaced, and renewed, and the adaptations applied to the bundled gpt-6.3-astra entry and to Codex's built-in template's slots.
<!-- /memoria:section -->
