package evalrun_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/compaction/evalrun"
)

func writePlan(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plan.json")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	return path
}

func TestLoadPlan_FillsTheDefaults(t *testing.T) {
	p, err := evalrun.LoadPlan(writePlan(t, `{"name":"pilot","sessions":["04f2d8c1"],"rounds":[1,3],"strategies":["S0","S00","S1a","S1b","S3"]}`))
	require.NoError(t, err)
	assert.Equal(t, 2, p.Repeats, "every probe twice (M5)")
	assert.Equal(t, 4, p.Concurrency)
	assert.Equal(t, "gpt-6.2-astra", p.Model)
	assert.Equal(t, "high", p.Effort)
	assert.Equal(t, []string{"P1", "P2", "P3", "P4", "P5"}, p.Probes, "all five probes by default")
	assert.Positive(t, p.MaxCalls, "a run is always bounded")
}

func TestLoadPlan_RejectsWhatItCannotRun(t *testing.T) {
	for name, body := range map[string]string{
		"no name":          `{"sessions":["a"],"rounds":[1],"strategies":["S0"]}`,
		"a path as name":   `{"name":"../x","sessions":["a"],"rounds":[1],"strategies":["S0"]}`,
		"the refs' folder": `{"name":"ref","sessions":["a"],"rounds":[1],"strategies":["S0"]}`,
		"no session":       `{"name":"x","rounds":[1],"strategies":["S0"]}`,
		"round zero":       `{"name":"x","sessions":["a"],"rounds":[0],"strategies":["S0"]}`,
		"unknown strategy": `{"name":"x","sessions":["a"],"rounds":[1],"strategies":["S9"]}`,
		"unknown probe":    `{"name":"x","sessions":["a"],"rounds":[1],"strategies":["S0"],"probes":["P7"]}`,
		"no calls":         `{"name":"x","sessions":["a"],"rounds":[1],"strategies":["S0"],"max_calls":-1}`,
	} {
		_, err := evalrun.LoadPlan(writePlan(t, body))
		assert.Error(t, err, name)
	}
}

func TestLoadPlan_TakesAChainedStrategyByName(t *testing.T) {
	_, err := evalrun.LoadPlan(writePlan(t, `{"name":"x","sessions":["a"],"rounds":[1],"strategies":["mask (last 5 calls)","summary + ledger","codex local (Codex's prompt)"]}`))
	assert.NoError(t, err)
}

func TestPlanJobs_EachProbeRepeatedOnEachCutThatRuns(t *testing.T) {
	p := evalrun.Plan{Probes: []string{"P1", "P4"}, Repeats: 2}
	jobs := p.Jobs([]evalrun.ProbeCut{{Name: "a-S0-r1"}, {Name: "a-S1b-r1", Skipped: "not on this branch"}, {Name: "a-S1a-r3"}})
	var names []string
	for _, j := range jobs {
		names = append(names, j.Name())
	}
	assert.Equal(t, []string{"a-S0-r1-P1-1", "a-S0-r1-P1-2", "a-S0-r1-P4-1", "a-S0-r1-P4-2", "a-S1a-r3-P1-1", "a-S1a-r3-P1-2", "a-S1a-r3-P4-1", "a-S1a-r3-P4-2"}, names)
}

func TestParseJudgment(t *testing.T) {
	j, err := evalrun.ParseJudgment("P2", "Here it is:\n```json\n{\"score\": 3, \"matched\": [\"R1\", \"R4: keep the API\"], \"invented\": [\"never use tabs\"], \"why\": \"half\"}\n```")
	require.NoError(t, err)
	assert.InDelta(t, 3.0, j.Score, 0)
	assert.Equal(t, []string{"R1", "R4: keep the API"}, j.Matched)
	assert.Equal(t, []string{"never use tabs"}, j.Invented)
	assert.Nil(t, j.Reasonable)

	j, err = evalrun.ParseJudgment("P5", `{"score": 1, "matched": [{"id":"N1"}], "invented": [], "why": "same", "reasonable": 2}`)
	require.NoError(t, err)
	require.NotNil(t, j.Reasonable)
	assert.InDelta(t, 2.0, *j.Reasonable, 0)
	assert.Equal(t, []string{`{"id":"N1"}`}, j.Matched, "an object point is kept as JSON")

	for name, text := range map[string]string{
		"no JSON":              "I would give it a 4.",
		"no score":             `{"matched": [], "why": "x"}`,
		"over 5":               `{"score": 6}`,
		"negative":             `{"score": -1}`,
		"broken":               `{"score": 3,`,
		"reasonable too large": `{"score": 0, "reasonable": 3}`,
	} {
		_, err := evalrun.ParseJudgment("P1", text)
		assert.Error(t, err, name)
	}
	for score, want := range map[string]float64{"5": 1, "3": 1, "2": 0} {
		j, err = evalrun.ParseJudgment("P5", `{"score": `+score+`}`)
		require.NoError(t, err, "P5 on the 0 to 5 scale is rescaled")
		assert.InDelta(t, want, j.Score, 0, score)
		assert.True(t, j.Rescaled, score)
	}
	_, err = evalrun.ParseJudgment("P5", `{"score": 6}`)
	assert.Error(t, err, "past 5 on P5")
}

func TestMatchedShare_CountsTheReferenceIDs(t *testing.T) {
	share, ok := evalrun.MatchedShare([]string{"R1", "R3: keep the public API", " R4 (message 2)", "R10", "D1"}, []string{"R1", "R2", "R3", "R4"})
	require.True(t, ok)
	assert.InDelta(t, 0.75, share, 1e-9, "R10 is not R1, and D1 is not a rule")
	_, ok = evalrun.MatchedShare([]string{"R1"}, nil)
	assert.False(t, ok, "no rules, no share")
}

func TestScoreFiles(t *testing.T) {
	changed := []string{"internal/app/main.go", "README.md", "cmd/uah/flags.go"}
	s := evalrun.ScoreFiles("- `internal/app/main.go`\n2. /Users/x/repo/cmd/uah/flags.go\n* docs/other.md\n./README.md\n- internal/app/main.go\n", changed)
	assert.Equal(t, evalrun.FileScore{Listed: 4, Changed: 3, Matched: 3}, s, "a repeated path counts once; an absolute path matches by its end")
	assert.InDelta(t, 0.75, s.Precision(), 1e-9)
	assert.InDelta(t, 1.0, s.Recall(), 1e-9)

	s = evalrun.ScoreFiles("I changed no files.", changed)
	assert.Equal(t, 0, s.Listed, "a sentence is not a path")
	assert.Zero(t, s.Recall())
	assert.Zero(t, s.Precision())

	assert.InDelta(t, 1.0, evalrun.ScoreFiles("", nil).Recall(), 0, "nothing changed and nothing listed is right")
	assert.Zero(t, evalrun.ScoreFiles("main.go", nil).Recall(), "a file listed when none changed is wrong")
	assert.Equal(t, 1, evalrun.ScoreFiles("docs/Agreement/notes.md", []string{"docs/notes.md"}).Matched, "a file moved later keeps its name")
	assert.Equal(t, 0, evalrun.ScoreFiles("pkg/main.go", []string{"a/main.go", "b/main.go"}).Matched, "a name two changed files have needs its folder")
	assert.Equal(t, 1, evalrun.ScoreFiles("- /Users/x/Annex/Private/01 - Draft/Email reply.txt\nPrivate/02 - Next/Follow up.txt\n", []string{"Private/01 - Draft/Email reply.txt"}).Matched, "a path with spaces")
}

func TestJudgePrompt_IsBlind(t *testing.T) {
	text := evalrun.JudgePrompt("P1", "G1: ship the release", "They want to ship.")
	assert.Contains(t, text, "«"+evalrun.Probes["P1"]+"»")
	assert.Contains(t, text, "«G1: ship the release»")
	assert.Contains(t, text, "«They want to ship.»")
	for _, s := range []string{"S0", "S1a", "uah automatic", "codex", "summary"} {
		assert.NotContains(t, text, s, "the judge never learns the strategy")
	}
	assert.NotContains(t, text, "reasonable")
	assert.Contains(t, evalrun.JudgePrompt("P5", "N1: go test", "go test ./..."), `"reasonable"`)
}
