package main_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestCompactionEval_ChainRejectsMaxCaseTokens: the chained replay has no
// cases to skip, so the bound would not hold; the combination is refused
// before any replay.
func TestCompactionEval_ChainRejectsMaxCaseTokens(t *testing.T) {
	r := uah(t, "compaction", "eval", "--chain", "--max-case-tokens", "1000", t.TempDir())
	assert.Equal(t, 2, r.code)
	assert.Contains(t, r.stderr, "--max-case-tokens does not apply to --chain")
}
