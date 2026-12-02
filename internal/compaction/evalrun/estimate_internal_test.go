package evalrun

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// TestEstimates_At: a request's tools count what the last response before
// it reported, as the engine knows them, else the tools' estimate.
func TestEstimates_At(t *testing.T) {
	tools := []llm.Tool{{Type: llm.ToolFunction, Name: "Bash", Description: "Run a command."}}
	e := estimates{model: "gpt-6.2-astra", reasoned: compaction.Reasoned{"rs_1": 9}, tools: []toolsAt{{seq: 10, tokens: 8_000}, {seq: 20, tokens: 8_500}}}
	assert.Equal(t, compaction.Estimator{Model: "gpt-6.2-astra", Reasoned: e.reasoned, Tools: compaction.ToolTokens(tools)}, e.at(9, tools))
	assert.Equal(t, int64(8_000), e.at(10, tools).Tools)
	assert.Equal(t, int64(8_500), e.at(99, tools).Tools)
}

// TestReadEstimates_Fixture: the fixture session, recorded on fakellm,
// reports no tool tokens and has no sidecar.
func TestReadEstimates_Fixture(t *testing.T) {
	_, ids, err := Sessions("testdata/sessions")
	require.NoError(t, err)
	e, err := readEstimates(t.Context(), "testdata/sessions", ids[0])
	require.NoError(t, err)
	assert.Empty(t, e.model)
	assert.Empty(t, e.tools)
	assert.NotNil(t, e.reasoned)
}
