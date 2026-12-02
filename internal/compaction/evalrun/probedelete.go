package evalrun

import "github.com/viktordanov/uah/internal/compaction"

// deleteElision is rules with elision that deletes whole calls and their
// outputs (B1's ShapeDelete), for S1b.
func deleteElision(rules compaction.Elision) (compaction.Elision, bool) {
	return deleting(rules), true
}

// stubbing is rules with elision that stubs outputs in place (ShapeStub),
// today's default, for S1a.
func stubbing(rules compaction.Elision) compaction.Elision {
	rules.Shape = compaction.ShapeStub

	return rules
}
