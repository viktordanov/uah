package models

// The profile table: one row for each model family, sorted by family. To
// change how uah treats a model, change its row here; to add a model, add a
// row. internal/models/README.md ("Model profiles") says how. Each row
// names its source, so the next reader can check it.
//
// A row matches every model ID that its family starts (see ProfileFor):
// "gpt-6.2" matches gpt-6.2-astra. The longest family wins, so "gpt-" is
// only the fallback for OpenAI models that no other row names, such as a
// newer generation.
//
// Sources:
//   - Codex: codex-rs/core/src/context_manager/history.rs (the estimate:
//     4 bytes a token, encrypted reasoning at 3/4 of its length less 650).
//   - E1: docs/design/compaction-strategies.md#results (gpt-6.2-astra,
//     measured 2026-12-02 with tools/compactprobe).
//   - Q4: docs/design/compaction-quality/research.md, "Q4: Model
//     generation decides whether reasoning items cost anything", from
//     OpenAI's reasoning guide
//     (https://developers.openai.com/api/docs/guides/reasoning); not
//     measured by uah.
//   - B3: the fix of B3 on the Bugs list (docs/ledger/BUGS-VIEW.md),
//     fix/compaction-bugs 1eaf0e40: on gpt-6.2-astra, the median of the
//     usage's per-item attribution on the owner's six sessions is 32 bytes
//     of encrypted content for each reasoning token. The estimate uses it
//     only when the response's reported reasoning tokens are missing.
//   - B1: B1's live test, docs/design/compaction-quality/b1-live.md
//     (gpt-6.2-astra, 2026-12-03): deleting whole model responses also
//     makes the server drop every later reasoning item.
//   - E1 on gpt-6.3: ledger item 167, docs/ledger/167-gpt-6-3/README.md
//     (gpt-6.3-astra, 2026-12-12, 11 requests with tools/compactprobe).
//
// EditsInPlace is measured only on gpt-6.2 (E1, B1) and gpt-6.3 (E1). On
// the rows before them, true is assumed from Q4's "GPT-6.2 and later".
//
// BytesPerToken is Codex's 4 on every row. ReasoningBytesPerToken is 0
// (Codex's estimate from the length) except on gpt-6.2, gpt-6.3, and
// "gpt-", the later models.
var profiles = []Profile{
	// The default, for models that no row names (other providers, too):
	// Codex's estimate and what uah did before the table (edits in place,
	// all reasoning counted). Source: Codex.
	{Family: "", BytesPerToken: 4, EditsInPlace: true, ReplaysReasoning: true},

	// OpenAI models that no row below names, such as gpt-6.4, gpt-6.10, or
	// gpt-7: as gpt-6.2 and gpt-6.3, the newest measured. Source: Q4 ("GPT-6.2 and
	// later"); ReasoningBytesPerToken from B3 (six sessions, used only when
	// a response's reported reasoning tokens are missing).
	{Family: "gpt-", BytesPerToken: 4, ReasoningBytesPerToken: 32, EditsInPlace: false, ReplaysReasoning: true},

	// GPT-4 (gpt-4o, gpt-4.1): older models, kept out of the "gpt-" row;
	// the default's values. Source: Codex (as the default).
	{Family: "gpt-4", BytesPerToken: 4, EditsInPlace: true, ReplaysReasoning: true},

	// GPT-5 to GPT-5.5 (gpt-5, gpt-5-codex, gpt-5.1-codex-max, gpt-5.4,
	// gpt-5.5): reasoning.context is current_turn, so the server drops the
	// reasoning of earlier turns (turn_boundary). Source: Q4.
	{Family: "gpt-5", BytesPerToken: 4, EditsInPlace: true, ReplaysReasoning: false},

	// GPT-5.6: reasoning.context is all_turns, so earlier reasoning goes to
	// the model. Source: Q4.
	{Family: "gpt-5.6", BytesPerToken: 4, EditsInPlace: true, ReplaysReasoning: true},

	// GPT-6 (gpt-6-astra, gpt-6-sol, gpt-6-luna). The trailing dash keeps
	// gpt-6.1 and later out of this row. E0 measured the estimate at 0.9 of
	// the reported input here. Source: assumed as GPT-5.6 and GPT-6.1 (Q4
	// does not name GPT-6).
	{Family: "gpt-6-", BytesPerToken: 4, EditsInPlace: true, ReplaysReasoning: true},

	// GPT-6.1 (gpt-6.1-sol): all_turns. The trailing dash keeps gpt-6.10
	// out of this row. Source: Q4.
	{Family: "gpt-6.1-", BytesPerToken: 4, EditsInPlace: true, ReplaysReasoning: true},

	// GPT-6.2 (gpt-6.2-astra): any change before a reasoning item makes the
	// server drop every later reasoning item (prefix_mismatch), whether an
	// output edited in place (E1) or whole model responses deleted (B1), so
	// no elision shape keeps the reasoning. Old reasoning counts as input,
	// about one token for each reasoning token it took to make. Source: E1,
	// B1. E0 measured the
	// estimate at 1.42 of the reported input here; per item, Codex's
	// estimate of reasoning is about 5 times the tokens the server
	// attributes. Source: E1; ReasoningBytesPerToken from B3 (six
	// sessions, used only when a response's reported reasoning tokens are
	// missing).
	{Family: "gpt-6.2", BytesPerToken: 4, ReasoningBytesPerToken: 32, EditsInPlace: false, ReplaysReasoning: true},

	// GPT-6.3 (gpt-6.3-astra): as gpt-6.2. E1 repeated: an output stubbed
	// in place made the server drop both later reasoning items
	// (prefix_mismatch), and deleting whole call and output pairs kept
	// them. Old reasoning counts as input, 825 tokens for the 823 it took
	// to make. B1's deletion of whole model responses was not repeated.
	// ReasoningBytesPerToken is gpt-6.2's (B3), not measured here: three
	// items gave 14, 18, and 52 bytes a token (about 2,600 bytes plus 9 a
	// token), too few to replace six sessions. Source: E1 on gpt-6.3.
	{Family: "gpt-6.3", BytesPerToken: 4, ReasoningBytesPerToken: 32, EditsInPlace: false, ReplaysReasoning: true},

	// gpt-daybreak-*: the generation is not known, so the default's values,
	// as fix/compaction-bugs had them. Not measured. Source: Codex (as the
	// default).
	{Family: "gpt-daybreak", BytesPerToken: 4, EditsInPlace: true, ReplaysReasoning: true},

	// gpt-oss (open weights, served by Ollama, OpenRouter, or Fireworks):
	// kept out of the "gpt-" row; the default's values. Source: Codex (as
	// the default).
	{Family: "gpt-oss", BytesPerToken: 4, EditsInPlace: true, ReplaysReasoning: true},
}
