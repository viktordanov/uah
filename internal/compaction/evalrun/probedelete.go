package evalrun

import "github.com/viktordanov/uah/internal/compaction"

// deleteElision is rules with elision that deletes whole calls and their
// outputs (B1, on fix/compaction-bugs); false on a branch without that
// shape, where S1b is skipped. Once the fix is merged, this becomes:
//
//	rules.Shape = compaction.ShapeDelete
//	return rules, true
func deleteElision(rules compaction.Elision) (compaction.Elision, bool) {
	return rules, false
}
