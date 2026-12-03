package evalrun

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/images"
)

// fixtureSessions holds the synthetic fixture session.
const fixtureSessions = "testdata/sessions"

// remoteWindow compacts the fixture session (about 11k tokens) once and
// leaves the remote compaction's history under the window once stubbed;
// chainWindow (chain_test.go's 8,000) compacts it three times.
const remoteWindow = 10_000

// TestProbeSession_SendsTheRecordsView is M2 offline: for each strategy's
// cut of the fixture session, the session cut after its item with the
// record as its compaction log, opened on the embedded engine, sends the
// expected view: the history up to the cut rewritten by the record, then
// the probe. S2's item comes from a fake endpoint.
func TestProbeSession_SendsTheRecordsView(t *testing.T) {
	ctx := context.Background()
	_, ids, err := Sessions(fixtureSessions)
	require.NoError(t, err)
	f, err := StartFakeModel(ctx)
	require.NoError(t, err)
	t.Cleanup(f.Close)
	remote, err := embedded.NewLabRemote("openai-codex", f.URL, "gpt-6.2-astra", llm.ReasoningEffort("high"), "test", envFunc(FakeCodexEnv(t.TempDir())))
	require.NoError(t, err)
	t.Cleanup(func() { _ = remote.Close() })
	plan := Plan{Name: "t", Rounds: []int{1, 2}, Strategies: []string{"S0", "S00", "S1a", "S1b", "S2", "S3"}, Probes: []string{ProbeGoal}, Repeats: 1}
	prep, err := Prepare(ctx, plan, ids[0], PrepareOptions{Lab: fixtureSessions, Scratch: t.TempDir(), Summaries: &Summaries{}, Remote: remote.For, Window: remoteWindow})
	require.NoError(t, err)
	later := Plan{Name: "t", Rounds: []int{2, 3}, Strategies: []string{"S1a", "S3"}, Probes: []string{ProbeGoal}, Repeats: 1}
	more, err := Prepare(ctx, later, ids[0], PrepareOptions{Lab: fixtureSessions, Scratch: t.TempDir(), Summaries: &Summaries{}, Remote: remote.For, Window: 8_000})
	require.NoError(t, err)
	for _, c := range more.Cuts {
		c.Name += "-small"
		prep.Cuts = append(prep.Cuts, c)
		if r, ok := more.Records[strings.TrimSuffix(c.Name, "-small")]; ok {
			prep.Records[c.Name] = r
		}
	}

	byName := map[string]ProbeCut{}
	for _, c := range prep.Cuts {
		byName[c.Name] = c
	}
	prefix := ids[0][:8]
	assert.Empty(t, byName[prefix+"-S1b-r1"].Skipped, "S1b deletes whole calls")
	assert.NotContains(t, byName, prefix+"-S0-r2", "the controls run at the first round only")
	first := byName[prefix+"-S0-r1"]
	require.Empty(t, first.Skipped)
	for _, s := range []string{"S1a", "S2", "S3"} {
		assert.Equal(t, first.Point, byName[prefix+"-"+s+"-r1"].Point, "%s compacts first where the raw history reaches the limit", s)
	}
	assert.Equal(t, "remote", byName[prefix+"-S2-r1"].Method)
	assert.Contains(t, []string{"elide", "remote"}, byName[prefix+"-S1a-r1"].Method, "S1a elides, else asks the provider, as a session on openai-codex does")

	probed := 0
	for _, c := range prep.Cuts {
		if c.Skipped != "" || c.Kind == kindEmpty {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			var rec *compaction.Record
			if r, ok := prep.Records[c.Name]; ok {
				rec = &r
			}
			require.Equal(t, c.Kind == kindChained, rec != nil)
			require.Positive(t, c.Seq)
			state := t.TempDir()
			require.NoError(t, WriteProbeSession(fixtureSessions, state, c, rec))
			if rec != nil {
				recs, _, err := compaction.OpenLog(filepath.Join(state, "sessions"), c.Session).Records()
				require.NoError(t, err)
				require.Len(t, recs, 1, "the record is the log's only line")
				assert.True(t, recs[0].At.After(c.At), "dated after the cut, so no earlier rewind sets it aside")
			}
			ws := filepath.Join(state, "workspace")
			require.NoError(t, os.MkdirAll(ws, 0o700))
			require.NoError(t, stubSkill(ws))
			got, _, err := capture(ctx, state, ws, c.Session, time.Minute)
			require.NoError(t, err)
			want, err := expectedView(prep.History, c, rec, probeMessage)
			require.NoError(t, err)
			got, want = withoutUpdates(got), withoutUpdates(want)
			require.Len(t, got, len(want), "the engine applied the record")
			a, err := compaction.Hash(got[1:])
			require.NoError(t, err)
			b, err := compaction.Hash(want[1:])
			require.NoError(t, err)
			assert.Equal(t, b, a, "the request is the record's view, then the probe")
			assert.Less(t, c.ViewTokens, c.RawTokens+1)
		})
		probed++
	}
	assert.Equal(t, 9, probed, "S0, S1a, S1b, S2 and S3 at round 1, and S1a and S3 at rounds 2 and 3 in a smaller window")
}

// TestReplayHistory_StopsAfterMaxRounds: a live replay pays only for the
// rounds the probes need, and each round keeps its point and record.
func TestReplayHistory_StopsAfterMaxRounds(t *testing.T) {
	_, ids, err := Sessions(fixtureSessions)
	require.NoError(t, err)
	history, est, err := CaptureHistory(context.Background(), t.TempDir(), fixtureSessions, ids[0])
	require.NoError(t, err)
	chains, err := ReplayHistory(context.Background(), ids[0], history, est, ChainOptions{Strategies: OnlyChained(ChainStrategies(), []string{"summary + ledger"}), Window: 8_000, MaxRounds: 2})
	require.NoError(t, err)
	require.Len(t, chains, 1)
	require.Len(t, chains[0].Rounds, 2)
	for _, r := range chains[0].Rounds {
		require.NotNil(t, r.Record)
		view, err := compaction.Apply(history[:r.Point], *r.Record)
		require.NoError(t, err, "round %d's record applies to the history up to its point", r.K)
		assert.Equal(t, r.Floor, est.Request(view))
	}
}

func TestParseStream(t *testing.T) {
	out := []byte(`{"type":"session_opened"}
{"type":"compaction_started","trigger":"auto"}
{"type":"model_responded","usage":{"input":1000,"cached_input":200,"output":30,"reasoning":10}}
{"type":"assistant_message","text":"thinking aloud","final":false}
{"type":"assistant_message","text":"the answer","final":true}
not json
{"type":"run_finished"}
`)
	a := parseStream(out)
	assert.Equal(t, "the answer", a.Text)
	assert.Equal(t, Tokens{Input: 1000, Cached: 200, Output: 30, Reasoning: 10}, a.Usage)
	assert.Equal(t, 1, a.Requests)
	assert.Equal(t, 1, a.Compactions)
	assert.False(t, a.Valid(), "a run that compacted is not a probe of the record")

	a = parseStream([]byte(`{"type":"runner_error","message":"status 400"}` + "\n"))
	assert.Equal(t, "status 400", a.Error)
	assert.False(t, a.Valid())

	stale := `{"type":"compacted","trigger":"auto","error":"the history does not match"}` + "\n" +
		`{"type":"model_responded","usage":{"input":200000}}` + "\n" + `{"type":"assistant_message","text":"answer","final":true}` + "\n"
	a = parseStream([]byte(stale))
	assert.Contains(t, a.Error, "the saved compaction did not apply")
	assert.False(t, a.Valid(), "a run that set its record aside answered from the whole history")
}

func TestParseTransformations_ReadsTheEnginesLogLines(t *testing.T) {
	log := []byte(`time=2026-12-02T10:00:00Z level=INFO msg="opened the session"
time=2026-12-02T10:00:01Z level=WARN msg="the provider changed the request's input" kind=turn model=gpt-6.2-astra removed=3 changes="reasoning removed prefix_mismatch: 3"
time=2026-12-02T10:00:02Z level=INFO msg="the provider changed the request's input" kind=direct model=gpt-6-astra removed=1 changes="reasoning removed turn_boundary: 1"
`)
	got := parseTransformations(log)
	assert.Equal(t, []Transformation{
		{Kind: "turn", Model: "gpt-6.2-astra", Removed: 3, Changes: "reasoning removed prefix_mismatch: 3", Counts: []InputCount{{Type: "reasoning", Action: "removed", Reason: "prefix_mismatch", Count: 3}}},
		{Kind: "direct", Model: "gpt-6-astra", Removed: 1, Changes: "reasoning removed turn_boundary: 1", Counts: []InputCount{{Type: "reasoning", Action: "removed", Reason: "turn_boundary", Count: 1}}},
	}, got)
	assert.Equal(t, 4, Answer{Transformations: got}.Removed())
	assert.Empty(t, parseTransformations([]byte("level=INFO msg=other\n")))
}

func TestPlan_SessionModelsAndRounds(t *testing.T) {
	lab := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(lab, "b2d7-1.uah.json"), []byte(`{"settings":{"model":"gpt-6.2-astra"}}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(lab, "04f2-1.uah.json"), []byte(`{"settings":{"model":"gpt-6-astra"}}`), 0o600))
	p := Plan{Model: "judge-model", Rounds: []int{1, 2}, SessionRounds: map[string][]int{"04f2": {1, 3}}, ProbeModels: map[string]string{"c28a": "gpt-6.2-astra"}}
	assert.Equal(t, "gpt-6.2-astra", p.modelFor(lab, "b2d7-1"), "a session is probed with its own model")
	assert.Equal(t, "gpt-6-astra", p.modelFor(lab, "04f2-1"))
	assert.Equal(t, "gpt-6.2-astra", p.modelFor(lab, "c28a-1"), "the plan can name it")
	assert.Equal(t, "judge-model", p.modelFor(lab, "ffff-1"), "no settings file: the plan's model")
	assert.Equal(t, []int{1, 3}, p.roundsFor("04f2-1"))
	assert.Equal(t, []int{1, 2}, p.roundsFor("b2d7-1"))

	q := p
	q.ProbeModels = map[string]string{"c28a": "gpt-6-astra"}
	assert.False(t, p.sameCuts(q), "another model gives other cuts")
	q = p
	q.Repeats, q.MaxCalls = 3, 500
	assert.True(t, p.sameCuts(q), "more repeats or calls keep the cuts")
}

func TestProbeStrategies_AreProductionAndCodex(t *testing.T) {
	s, ok := probeStrategy("S1a")
	require.True(t, ok)
	c, ok := chainedFor(s)
	require.True(t, ok)
	assert.Equal(t, ProductionStub, c.Name)
	s, ok = probeStrategy(ProductionDelete)
	require.True(t, ok, "S1b by its name")
	assert.Equal(t, "S1b", s.ID)
	_, ok = chainedFor(s)
	assert.True(t, ok, "S1b deletes whole calls")
	s, _ = probeStrategy("S3")
	c, ok = chainedFor(s)
	require.True(t, ok)
	assert.Equal(t, compaction.CodexPrompt, c.Prompt, "S3 is Codex's local summary with Codex's prompt")
}

func TestProductionChained_FailsWithoutTheRemote(t *testing.T) {
	_, _, err := chainProduction(compaction.DefaultElision, 0)(context.Background(), nil, nil, Env{})
	assert.Error(t, err)
}

func TestParseCounts(t *testing.T) {
	assert.Equal(t, []InputCount{
		{Type: "reasoning", Action: "removed", Reason: "prefix_mismatch", Count: 3},
		{Type: "message", Action: "removed", Count: 1},
	}, parseCounts("reasoning removed prefix_mismatch: 3; message removed : 1; garbage"))
	a := Answer{Transformations: []Transformation{{Counts: parseCounts("reasoning removed prefix_mismatch: 3")}, {Counts: parseCounts("reasoning removed prefix_mismatch: 2")}}}
	assert.Equal(t, map[string]int{"reasoning removed prefix_mismatch": 5}, a.ChangeCounts())
}

func TestNeedsRemote_ForTheProductionStrategies(t *testing.T) {
	for _, s := range []string{"S1a", "S1b", "S2"} {
		assert.True(t, (&probeRun{plan: Plan{Strategies: []string{"S0", s}}}).needsRemote(), s)
	}
	assert.False(t, (&probeRun{plan: Plan{Strategies: []string{"S0", "S00", "S3"}}}).needsRemote())
}

// imageResult is a view_image output that names the image in a state
// directory's image store, as a capture renders it.
func imageResult(state, file string) llm.Item {
	return llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "uah_image_1", Output: []llm.ToolResultOutput{{
		Kind: llm.ToolResultText, Value: "Viewed " + state + "/images/" + file + ": 640x480",
	}}}}
}

// TestSamePrefix_OnlyTheCapturesStateMayDiffer: two captures of a session
// render a view_image output under their own scratch state directory, so
// that path may differ; the image, or anything else, may not.
func TestSamePrefix_OnlyTheCapturesStateMayDiffer(t *testing.T) {
	system := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "system"}}
	user := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "look at it"}}
	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "uah_image_1", Name: "ViewImage", Arguments: `{"path":"a.png"}`}}
	capture := func(state, file string) []llm.Item {
		return []llm.Item{system, user, call, imageResult(state, file), probeItem(probeMessage)}
	}
	replay := capture("/tmp/scratch/case-12345", "ab12.png")[:4]
	require.NoError(t, samePrefix(capture("/tmp/scratch/case-987654321", "ab12.png"), replay), "another capture's state directory")
	require.NoError(t, samePrefix(capture("/var/folders/x/T/probe-1/state", "ab12.png"), replay), "a probe run's state directory")
	assert.Error(t, samePrefix(capture("/tmp/scratch/case-1", "cd34.png"), replay), "another image")
	other := capture("/tmp/scratch/case-1", "ab12.png")
	other[1] = llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "look at this"}}
	assert.Error(t, samePrefix(other, replay), "any other difference")
}

func TestSameJSON_IgnoresOnlyTheStatePath(t *testing.T) {
	a := json.RawMessage(`{"type":"function_call_output","output":"Viewed /tmp/a/case-1/images/x.png: 1x1"}`)
	b := json.RawMessage(`{"output":"Viewed /Users/me/lab/probes/v1/work/state/images/x.png: 1x1","type":"function_call_output"}`)
	assert.True(t, sameJSON(a, b))
	assert.False(t, sameJSON(a, json.RawMessage(`{"type":"function_call_output","output":"Viewed /tmp/a/case-1/images/y.png: 1x1"}`)))
}

// TestPastedImages_KeepTheirIDWhenEarlierItemsGo: a session gives the
// model a pasted image as a ViewImage call whose ID comes from the image
// and its message, not their place in the request (B6), so a compaction
// that removes earlier items keeps the ID. The history a record covers
// keeps the image's tag line (the capture's RawImages), and the expected
// request is rewritten after Apply, as the engine does.
func TestPastedImages_KeepTheirIDWhenEarlierItemsGo(t *testing.T) {
	img := images.Image{Label: images.Label(1), Ref: strings.Repeat("a", 64) + ".png", Width: 2, Height: 2}
	system := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "system"}}
	pasted := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: images.Join("see [Image #1]", []images.Image{img})}}
	first := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "first"}}
	callIDs := func(items []llm.Item) []string {
		var out []string
		for _, it := range items {
			if c, ok := it.Data.(llm.ToolCall); ok {
				out = append(out, c.CallID)
			}
		}

		return out
	}
	before := embedded.WithPastedImages(llm.Request{Input: []llm.Item{system, first, pasted}}, "/lab/state").Input
	after := embedded.WithPastedImages(llm.Request{Input: []llm.Item{system, pasted}}, "/lab/state").Input
	require.Len(t, callIDs(before), 1)
	assert.True(t, strings.HasPrefix(callIDs(before)[0], "uah_image_"))
	assert.Equal(t, callIDs(before), callIDs(after), "the same image keeps its ID once items before it are gone (B6)")
}

func TestShellChanged(t *testing.T) {
	for cmd, want := range map[string][]string{
		`echo hi > notes.txt`:                                  {"notes.txt"},
		`go test ./... 2>&1 | tee out.log`:                     {"out.log"},
		`rtk proxy sh -c 'mv "a b.txt" docs/ && rm -f old.md'`: {"a b.txt", "docs/a b.txt", "old.md"},
		`cp src.go dst.go; touch new.go`:                       {"dst.go", "new.go"},
		`cp -r a.go b.go lib/`:                                 {"lib/a.go", "lib/b.go"},
		`sed -i '' 's/x/y/' main.go`:                           {"main.go"},
		`git mv a.go b.go`:                                     {"a.go", "b.go"},
		`cat x > /dev/null; echo $HOME > $OUT; ls *.go`:        nil,
		`go build ./... >> build.log 2> err.log`:               {"build.log"},
		`python3 -c 'from pathlib import Path; Path("a/b.go").write_text(x); open("c.txt", "w")'`: {"a/b.go", "c.txt"},
	} {
		assert.Equal(t, want, ShellChanged(cmd), cmd)
	}
}

func TestSearchMiss(t *testing.T) {
	assert.True(t, searchMiss(`rtk proxy sh -c 'cd x && rg -n foo'`, 1), "a search that found nothing")
	assert.True(t, searchMiss(`grep -q bar file.txt`, 1))
	assert.False(t, searchMiss(`grep -q bar file.txt`, 2), "grep's error")
	assert.False(t, searchMiss(`go test ./...`, 1))
}

// TestPrepare_LastReachedStandsIn: a round the replay does not reach is
// probed at the last round it reaches, once.
func TestPrepare_LastReachedStandsIn(t *testing.T) {
	_, ids, err := Sessions(fixtureSessions)
	require.NoError(t, err)
	plan := Plan{Name: "t", Rounds: []int{1, 6, 9}, LastReached: true, Strategies: []string{"S3"}, Probes: []string{ProbeGoal}, Repeats: 1}
	prep, err := Prepare(context.Background(), plan, ids[0], PrepareOptions{Lab: fixtureSessions, Scratch: t.TempDir(), Summaries: &Summaries{}, Window: 8_000})
	require.NoError(t, err)
	var rounds []int
	skipped := 0
	for _, c := range prep.Cuts {
		if c.Skipped != "" {
			skipped++

			continue
		}
		rounds = append(rounds, c.Round)
	}
	require.Len(t, rounds, 2)
	assert.Equal(t, 1, rounds[0])
	assert.Greater(t, rounds[1], 1, "the last round reached stands in for 6")
	assert.Less(t, rounds[1], 6)
	assert.Equal(t, 1, skipped, "and only once: 9 is skipped")
}

func TestSummaryOf_DropsTheAnalysis(t *testing.T) {
	assert.Equal(t, "1. Primary request", SummaryOf("<analysis>thinking</analysis>\n<summary>\n1. Primary request\n</summary>"))
	assert.Equal(t, "before after", SummaryOf("before <analysis>thinking</analysis>after"))
	assert.Equal(t, StubSummary, SummaryOf(StubSummary))
}

func TestReload_SkillsAndRecentFiles(t *testing.T) {
	call := func(id, name, args string) llm.Item {
		return llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: id, Name: name, Arguments: args}}
	}
	result := func(id, text string) llm.Item {
		return llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: id, Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}}}}
	}
	items := []llm.Item{
		call("s1", "SkillUse", `{"name":"go-testing"}`), result("s1", "skill body"),
		call("b1", "Bash", `{"command":"cat docs/notes.md"}`), result("b1", "notes content"),
		call("b2", "Bash", `{"command":"cat big.go"}`), result("b2", strings.Repeat("x", 4*reloadFileTokens+8)),
		call("b3", "Bash", `{"command":"echo hi > out.txt"}`), result("b3", ""),
		call("s2", "SkillUse", `{"name":"go-testing"}`), result("s2", "skill body again"),
	}
	got := Reload(items)
	assert.Equal(t, 1, strings.Count(got, "<skill "), "a skill once, its last body")
	assert.Contains(t, got, "skill body again")
	assert.Contains(t, got, "<file path=\"docs/notes.md\">\nnotes content\n</file>")
	assert.Contains(t, got, `<file path="big.go"/>`, "a file over the budget comes back as its path")
	assert.Contains(t, got, `<file path="out.txt"/>`, "a file never read comes back as its path")
	assert.Empty(t, Reload(nil))
}

// TestClaudeCodeStyle_KeepsEveryUserMessage: S5 covers everything but
// the pending turn and keeps every earlier user message, however long.
func TestClaudeCodeStyle_KeepsEveryUserMessage(t *testing.T) {
	_, ids, err := Sessions(fixtureSessions)
	require.NoError(t, err)
	history, est, err := CaptureHistory(context.Background(), t.TempDir(), fixtureSessions, ids[0])
	require.NoError(t, err)
	chains, err := ReplayHistory(context.Background(), ids[0], history, est, ChainOptions{Strategies: []Chained{claudeCodeChained()}, Window: 8_000, MaxRounds: 2})
	require.NoError(t, err)
	require.NotEmpty(t, chains[0].Rounds)
	for _, r := range chains[0].Rounds {
		view, err := compaction.Apply(history[:r.Point], *r.Record)
		require.NoError(t, err)
		users := func(items []llm.Item) int {
			n := 0
			for _, it := range items {
				if compaction.IsUserMessage(it) && !compaction.IsHeartbeat(it) {
					n++
				}
			}

			return n
		}
		assert.Equal(t, users(history[:r.Point])+1, users(view), "round %d: every user message, and the summary message", r.K)
		assert.Contains(t, r.Record.Summary, standingNote)
		assert.Equal(t, compaction.Coverable(history[:r.Point]), r.Record.Covered, "everything but the pending turn")
	}
}

// fakeUAH is a stand-in uah binary: it answers a probe only when its
// configuration and state exist from its own directory, its provider and
// endpoint are pinned, and no routing variable reached it.
const fakeUAH = `#!/bin/sh
while [ $# -gt 0 ]; do
  case "$1" in
    --config) cfg=$2; shift;;
    --state-dir) st=$2; shift;;
    --provider) prov=$2; shift;;
    --base-url) base=$2; shift;;
  esac
  shift
done
fail() { printf '{"type":"error","message":"%s"}\n' "$1"; exit 1; }
[ -f "$cfg" ] || fail "no config"
[ -d "$st" ] || fail "no state"
[ "$prov" = openai-codex ] || fail "provider $prov"
[ "$base" = "$WANT_BASE" ] || fail "base url $base"
[ -z "$UAH_LLM_PROVIDER$UAH_LLM_BASE_URL" ] || fail "routing env inherited"
printf '{"type":"model_responded","usage":{}}\n{"type":"assistant_message","text":"ok","final":true}\n'
`

// TestExecRun_PinsTheRunFromRelativePaths: relative --bin and --lab paths
// still work after the run moves into its workspace, and the run goes to
// openai-codex (or V1's endpoint) whatever UAH_LLM_PROVIDER and
// UAH_LLM_BASE_URL say.
func TestExecRun_PinsTheRunFromRelativePaths(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("fakeuah", []byte(fakeUAH), 0o700))
	require.NoError(t, os.MkdirAll("lab", 0o700))
	require.NoError(t, WriteProbeConfig(filepath.Join("lab", "config.toml")))
	t.Setenv("UAH_LLM_PROVIDER", "openai")
	t.Setenv("UAH_LLM_BASE_URL", "http://elsewhere.invalid")
	ex := Exec{Bin: "./fakeuah", Config: filepath.Join("lab", "config.toml"), Model: "m", Effort: "low"}
	c := ProbeCut{Kind: kindEmpty}

	t.Setenv("WANT_BASE", providerBaseURL(probeProvider))
	a, err := ex.Run(t.Context(), "lab", filepath.Join("lab", "work-live"), c, nil, "probe")
	require.NoError(t, err)
	assert.Empty(t, a.Error)
	assert.True(t, a.Valid())

	ex.BaseURL = "http://127.0.0.1:1/fake"
	t.Setenv("WANT_BASE", ex.BaseURL)
	a, err = ex.Run(t.Context(), "lab", filepath.Join("lab", "work-v1"), c, nil, "probe")
	require.NoError(t, err)
	assert.Empty(t, a.Error, "V1 keeps its explicit fake endpoint")
}

// overflowAdapter answers every request with a context overflow.
type overflowAdapter struct{ calls int }

func (a *overflowAdapter) Respond(context.Context, llm.Request, llm.RequestOptions) (llm.Response, error) {
	a.calls++

	return llm.Response{}, errors.New("context_length_exceeded")
}

// TestCharged_ChargesEachSummaryRequest: Summarize retries an overflowing
// context with less of it, and each retry is a request the budget pays
// for; the one over the budget is not sent.
func TestCharged_ChargesEachSummaryRequest(t *testing.T) {
	b := &budget{path: filepath.Join(t.TempDir(), "calls.count"), max: 2}
	inner := &overflowAdapter{}
	var view []llm.Item
	for i := range 20 {
		view = append(view, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: fmt.Sprintf("message %d %s", i, strings.Repeat("x", 1000))}})
	}
	call := compaction.SummaryCall{Adapter: charged(inner, b.take), Model: "m", Window: 1_000_000}
	_, err := compaction.Summarize(t.Context(), call, view)
	require.ErrorIs(t, err, errBudget)
	assert.Equal(t, 2, inner.calls, "a request per charge, none past the budget")
	assert.Equal(t, 2, b.used())
}

// TestProbeV3_NothingJudgedJudgesNothing: with answers but no first
// judgments, V3 has no sample, and judges none of the answers (a nil
// sample is not every job).
func TestProbeV3_NothingJudgedJudgesNothing(t *testing.T) {
	lab := t.TempDir()
	require.NoError(t, os.CopyFS(filepath.Join(lab, "sessions"), os.DirFS(fixtureSessions)))
	_, ids, err := Sessions(fixtureSessions)
	require.NoError(t, err)
	// No calls: a judgment would fail on the budget instead of the network.
	plan := Plan{Name: "v3", Sessions: []string{ids[0][:8]}, Rounds: []int{1}, Strategies: []string{"S3"}, Probes: []string{ProbeGoal}, Repeats: 1, Concurrency: 1}
	dir := ProbeDir(lab, plan)
	cut := ProbeCut{Name: cutName(ids[0], "S3", 1), Session: ids[0], Strategy: "S3", Kind: kindChained, Round: 1}
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "answers"), 0o700))
	require.NoError(t, writeJSON(filepath.Join(dir, fmt.Sprintf("cuts-%.8s.json", ids[0])), []ProbeCut{cut}))
	job := plan.Jobs([]ProbeCut{cut})[0]
	require.NoError(t, writeJSON(filepath.Join(dir, "answers", job.Name()+".json"), Answer{Job: job, Text: "an answer", Requests: 1}))

	require.NoError(t, ProbeV3(t.Context(), plan, ProbeOptions{Lab: lab}))
	entries, _ := os.ReadDir(filepath.Join(dir, "judgments-v3"))
	assert.Empty(t, entries)
}

// TestRefName_KeysTheReferenceByItsInputs: plans whose references would
// differ (tail budget, model, effort) do not share a reference file, the
// defaults keep the case's name, and a reference built with other settings
// is not reused.
func TestRefName_KeysTheReferenceByItsInputs(t *testing.T) {
	c := ProbeCut{Session: "a5ad5bba-0726", Seq: 42}
	plan := Plan{}
	plan.fill()
	assert.Equal(t, c.Case(), plan.RefName(c), "the defaults keep the name references had")
	names := map[string]bool{plan.RefName(c): true}
	for _, change := range []func(*Plan){
		func(p *Plan) { p.TailTokens = 20_000 },
		func(p *Plan) { p.Model = "gpt-6-luna" },
		func(p *Plan) { p.Effort = "low" },
	} {
		other := plan
		change(&other)
		assert.False(t, names[other.RefName(c)], "settings %+v share a reference", other.refInputs())
		names[other.RefName(c)] = true
	}

	other := plan
	other.TailTokens = 20_000
	saved := Reference{Case: c.Case(), Inputs: &RefInputs{TailTokens: plan.TailTokens, Model: plan.Model, Effort: plan.Effort}}
	_, _, err := CompleteReference(t.Context(), other, saved, nil, 0, nil)
	assert.ErrorContains(t, err, "other settings")
}

// bigRemote is a remote compaction whose item is far larger than its
// placeholder: the call's output is out tokens.
type bigRemote struct{ out int64 }

func (b bigRemote) CompactRemote(context.Context, []llm.Item) (jsontext.Value, llm.Usage, error) {
	return jsontext.Value(`{"type":"compaction","encrypted_content":"x"}`), llm.Usage{OutputTokens: b.out}, nil
}

// TestReplayHistory_PricesTheRemoteItem: after a remote compaction the
// replay's floor, and the running estimate after it (Verify), count the
// provider's item, not the short placeholder the view holds, as the
// record's own stats do.
func TestReplayHistory_PricesTheRemoteItem(t *testing.T) {
	_, ids, err := Sessions(fixtureSessions)
	require.NoError(t, err)
	history, est, err := CaptureHistory(context.Background(), t.TempDir(), fixtureSessions, ids[0])
	require.NoError(t, err)
	const item = 3_000
	chains, err := ReplayHistory(context.Background(), ids[0], history, est, ChainOptions{
		Strategies: []Chained{RemoteChained()}, Window: remoteWindow, Verify: true,
		Remote: func([]llm.Item, *compaction.Record) compaction.RemoteCompactor { return bigRemote{out: item} },
	})
	require.NoError(t, err)
	require.Len(t, chains, 1)
	require.NotEmpty(t, chains[0].Rounds)
	r := chains[0].Rounds[0]
	view, err := compaction.Apply(history[:r.Point], *r.Record)
	require.NoError(t, err)
	assert.Equal(t, est.Request(view)+compaction.RemoteItemExtra(*r.Record, item), r.Floor)
	assert.Greater(t, r.Floor, est.Request(view)+item/2, "the item counts")
}

// TestReplayHistory_HoldsTheConcurrency: with a concurrency of one, the
// strategies replay one at a time, so no two summary calls overlap.
func TestReplayHistory_HoldsTheConcurrency(t *testing.T) {
	_, ids, err := Sessions(fixtureSessions)
	require.NoError(t, err)
	history, est, err := CaptureHistory(context.Background(), t.TempDir(), fixtureSessions, ids[0])
	require.NoError(t, err)
	var mu sync.Mutex
	open, most, calls := 0, 0, 0
	sums := &Summaries{Live: func(context.Context, []llm.Item) (compaction.Summary, error) {
		mu.Lock()
		open, calls = open+1, calls+1
		most = max(most, open)
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		open--
		mu.Unlock()

		return compaction.Summary{Text: "summary"}, nil
	}}
	_, err = ReplayHistory(context.Background(), ids[0], history, est, ChainOptions{
		Strategies: OnlyChained(ChainStrategies(), []string{"summary + ledger", "codex (summary)"}), Window: 8_000, MaxRounds: 2, Summaries: sums, Concurrency: 1,
	})
	require.NoError(t, err)
	assert.Greater(t, calls, 1)
	assert.Equal(t, 1, most)
}

// TestRemoteItemTokens_CarriedThroughAnElisionPass: an elision pass on
// top of a remote compaction keeps the item, with stats of its own (no
// call output), so the replay keeps pricing the item at the remote call's
// output; a new item takes its own call's, and a record without one none.
func TestRemoteItemTokens_CarriedThroughAnElisionPass(t *testing.T) {
	remote := compaction.Record{Remote: jsontext.Value(`{"encrypted_content":"a"}`), Stats: &compaction.Stats{Strategy: compaction.StrategyRemote, SummaryTokens: 3_000}}
	item := remoteItemTokens(nil, remote, 0)
	assert.Equal(t, int64(3_000), item)

	elided := remote
	elided.Stats = &compaction.Stats{Strategy: compaction.StrategyElide}
	item = remoteItemTokens(&remote, elided, item)
	assert.Equal(t, int64(3_000), item, "the pass keeps the item and its weight")

	again := compaction.Record{Remote: jsontext.Value(`{"encrypted_content":"b"}`), Stats: &compaction.Stats{Strategy: compaction.StrategyRemote, SummaryTokens: 500}}
	assert.Equal(t, int64(500), remoteItemTokens(&elided, again, item))
	assert.Zero(t, remoteItemTokens(&again, compaction.Record{Summary: "s"}, 500))
}
