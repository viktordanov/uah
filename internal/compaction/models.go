package compaction

import "github.com/viktordanov/uah/internal/models"

// The facts about models that compaction depends on, read from the model
// profile (internal/models/profiles.go, item 165): a change to a model's
// behavior is one row there.

// EditsInPlaceSafe reports whether earlier history may change without
// losing the model's reasoning: whether the provider keeps the reasoning
// items after an input item that changed or was removed since an earlier
// request. On gpt-6.2-astra it does not: an output stubbed in place
// (experiment E1, docs/design/compaction-strategies.md) and a deletion of
// whole model responses (B1's live test,
// docs/design/compaction-quality/b1-live.md) both make the server
// remove every later reasoning item (input_transformations, reason
// prefix_mismatch), so no elision shape keeps them there. gpt-6.2 and
// later are taken to behave so; gpt-6.2-astra was checked, and
// gpt-6.3-astra with E1 (ledger item 167).
func EditsInPlaceSafe(model string) bool {
	return models.ProfileFor(model).EditsInPlace
}

// ReasoningBytesPerToken is how many bytes of a reasoning item's
// encrypted content stand for one reasoning token on the model, for an
// item whose response's reasoning tokens are not known (Estimator); 0
// keeps Codex's estimate from the length. On gpt-6.2-astra the median is
// 32 bytes for each token the provider counts (the usage's per-item
// attribution on the owner's sessions); Codex's estimate there is about 5
// times too high. gpt-6-astra keeps Codex's: there it is about 1.4 times
// too high, and every reasoning item uah sends has its response's count.
func ReasoningBytesPerToken(model string) float64 {
	return models.ProfileFor(model).ReasoningBytesPerToken
}
