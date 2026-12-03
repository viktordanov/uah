package evalrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/sessionfile"
)

// ProbeCut is where a strategy is probed: its session, cut right after the
// strategy's compaction at a round (M2). Records live in their own files.
type ProbeCut struct {
	Name     string `json:"name"`
	Session  string `json:"session"`
	Strategy string `json:"strategy"`
	Kind     string `json:"kind"`
	Round    int    `json:"round"`
	// Point is the index in the replayed history of the request where the
	// strategy compacted, and Seq and At the session item the cut ends
	// with: the item before that request's turn.
	Point int       `json:"point"`
	Seq   uint64    `json:"seq"`
	At    time.Time `json:"at"`
	// RawTokens is the estimate of the raw history before the cut, and
	// ViewTokens of the request the probe follows, the probe left out:
	// items only, as a probe run sends no tools.
	RawTokens  int64 `json:"raw_tokens"`
	ViewTokens int64 `json:"view_tokens"`
	// Model is the session's model, which its probes use.
	Model string `json:"model"`
	// Method is how the record compacted (elide, local, remote).
	Method string `json:"method,omitempty"`
	// Skipped says why the cut has no probes: the strategy is not on this
	// branch, the session has fewer rounds, or the raw history does not fit.
	Skipped string `json:"skipped,omitempty"`
}

// Case is a session's cut point, shared by the strategies that cut there:
// its references are built once.
func (c ProbeCut) Case() string { return fmt.Sprintf("%.8s-%d", c.Session, c.Seq) }

// Prepared is what Prepare found for a session: its history and its cuts,
// with the records by cut name.
type Prepared struct {
	Session string
	History []llm.Item
	Cuts    []ProbeCut
	Records map[string]compaction.Record
}

// PrepareOptions are a preparation's sources.
type PrepareOptions struct {
	// Lab holds the session copies; Scratch is where captures go.
	Lab, Scratch string
	Summaries    *Summaries
	// Prompted gives the summaries of a strategy with its own prompt (S3's
	// Codex prompt).
	Prompted func(prompt string) *Summaries
	Remote   RemoteFor
	Window   int64
	Progress io.Writer
}

// Prepare captures a session's history, replays the plan's chained
// strategies up to its highest round (M1), and finds each strategy's cut
// at each round, with the session item it follows, checked by capturing
// the cut again: the request it gives must be the replayed history up to
// the point.
func Prepare(ctx context.Context, plan Plan, id string, opts PrepareOptions) (Prepared, error) {
	if opts.Window == 0 {
		opts.Window = compaction.DefaultContextWindow
	}
	start := time.Now()
	history, est, err := CaptureHistory(ctx, opts.Scratch, opts.Lab, id)
	if err != nil {
		return Prepared{}, fmt.Errorf("session %.8s: %w", id, err)
	}
	prep := Prepared{Session: id, History: history, Records: map[string]compaction.Record{}}
	var chained []Chained
	for _, name := range plan.Strategies {
		s, _ := probeStrategy(name)
		if c, ok := chainedFor(s); ok && s.Kind == kindChained {
			chained = append(chained, c)
		}
	}
	chains, err := ReplayHistory(ctx, id, history, est, ChainOptions{Summaries: opts.Summaries, Strategies: chained, Window: opts.Window, MaxRounds: slices.Max(plan.roundsFor(id)), Remote: opts.Remote, Prompted: opts.Prompted, Concurrency: plan.Concurrency})
	if err != nil {
		return Prepared{}, err
	}
	byChain := map[string]Chain{}
	for _, c := range chains {
		byChain[c.Strategy] = c
	}
	first := firstPoint(history, compaction.AutoLimit(opts.Window, compaction.DefaultAutoPercent), est)
	model := plan.modelFor(opts.Lab, id)
	for _, k := range plan.roundsFor(id) {
		for _, name := range plan.Strategies {
			s, _ := probeStrategy(name)
			c := ProbeCut{Name: cutName(id, s.ID, k), Session: id, Strategy: s.ID, Kind: s.Kind, Round: k, Model: model}
			switch {
			case s.Kind != kindChained && k != controlRound:
				continue // the controls run at the first round only
			case s.Kind != kindChained:
				c.control(history, first, opts.Window, est)
			default:
				chained, _ := chainedFor(s)
				chain := byChain[chained.Name]
				prep.standIn(&c, plan, chain)
				if err := prep.chained(&c, s, chain, est); err != nil {
					return Prepared{}, err
				}
			}
			if c.Point > 0 {
				c.RawTokens = est.Tokens(history[:c.Point])
			}
			prep.Cuts = append(prep.Cuts, c)
		}
	}
	if err := prep.locate(ctx, opts); err != nil {
		return Prepared{}, err
	}
	if opts.Progress != nil {
		fmt.Fprintf(opts.Progress, "session %.8s: %d items, %d cuts, %s\n", id, len(history), len(prep.Cuts), time.Since(start).Round(time.Second))
	}

	return prep, nil
}

// control sets a control's cut: the first compaction's point, where S0
// sends the raw history when it fits the window, and S00 nothing of it.
func (c *ProbeCut) control(history []llm.Item, first int, window int64, est compaction.Estimator) {
	c.Point = first
	if first == 0 {
		c.Skipped = "the session never reaches the limit"

		return
	}
	if c.Kind == kindEmpty {
		return
	}
	c.ViewTokens = est.Tokens(history[:first])
	if c.ViewTokens+est.Tokens([]llm.Item{probeItem(Probes[ProbeGoal])}) > window {
		c.Skipped = "the raw history does not fit the window"
	}
}

// standIn moves a cut to the last round the chain reaches, when the plan
// asks for it (Plan.LastReached), the planned round is past it, and no
// other cut probes that round.
func (p *Prepared) standIn(c *ProbeCut, plan Plan, chain Chain) {
	n := len(chain.Rounds)
	if !plan.LastReached || n == 0 || n >= c.Round || slices.Contains(plan.roundsFor(p.Session), n) {
		return
	}
	name := cutName(p.Session, c.Strategy, n)
	if slices.ContainsFunc(p.Cuts, func(o ProbeCut) bool { return o.Name == name }) {
		return
	}
	c.Round, c.Name = n, name
}

// chained sets a chained strategy's cut at its round from its chain, and
// keeps the round's record.
func (p *Prepared) chained(c *ProbeCut, s ProbeStrategy, chain Chain, est compaction.Estimator) error {
	if _, ok := chainedFor(s); !ok {
		c.Skipped = "the strategy is not on this branch"

		return nil
	}
	if len(chain.Rounds) < c.Round {
		c.Skipped = fmt.Sprintf("the session has %d rounds", len(chain.Rounds))

		return nil
	}
	r := chain.Rounds[c.Round-1]
	c.Point = r.Point
	p.Records[c.Name] = *r.Record
	view, err := compaction.Apply(p.History[:r.Point], *r.Record)
	if err != nil {
		return fmt.Errorf("cut %s: %w", c.Name, err)
	}
	c.ViewTokens = est.Tokens(view)
	c.Method = method(*r.Record)
	if r.Record.Stats != nil {
		c.Method = string(r.Record.Stats.Strategy)
	}

	return nil
}

// method names how a record without stats compacts.
func method(rec compaction.Record) string {
	switch {
	case len(rec.Remote) > 0:
		return string(compaction.StrategyRemote)
	case rec.Summary != "":
		return string(compaction.StrategyLocal)
	default:
		return string(compaction.StrategyElide)
	}
}

// firstPoint is the request point where the first compaction happens: the
// first whose request, estimated as the chained replay does (est), reaches
// the limit with something to cover (0: none). Every strategy compacts
// there first.
func firstPoint(history []llm.Item, limit int64, est compaction.Estimator) int {
	for _, p := range requestPoints(history) {
		if est.Request(history[:p]) >= limit && compaction.Coverable(history[:p]) > 0 {
			return p
		}
	}

	return 0
}

// probeItem is a probe as the user's message.
func probeItem(text string) llm.Item {
	return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: text}}
}

// locate finds the session item each cut follows and checks it: a capture
// of the session cut there must give the history up to the point.
func (p *Prepared) locate(ctx context.Context, opts PrepareOptions) error {
	_, page, err := sessionfile.Read(filepath.Join(opts.Lab, p.Session+".session.jsonl"), 0, 0)
	if err != nil {
		return fmt.Errorf("failed to read session %.8s: %w", p.Session, err)
	}
	checked := map[int]sessionfile.Item{}
	for i := range p.Cuts {
		c := &p.Cuts[i]
		if c.Skipped != "" {
			continue
		}
		if it, ok := checked[c.Point]; ok {
			c.Seq, c.At = it.Sequence, it.RecordedAt

			continue
		}
		it, err := itemBefore(page.Items, p.History[c.Point])
		if err != nil {
			return fmt.Errorf("cut %s: %w", c.Name, err)
		}
		got, err := CaptureWithin(ctx, opts.Scratch, opts.Lab, p.Session, Point{Seq: it.Sequence, At: it.RecordedAt}, chainCaptureTimeout)
		if err != nil {
			return fmt.Errorf("cut %s: %w", c.Name, err)
		}
		if err := samePrefix(got, p.History[:c.Point]); err != nil {
			return fmt.Errorf("cut %s at item %d: %w", c.Name, it.Sequence, err)
		}
		checked[c.Point] = it
		c.Seq, c.At = it.Sequence, it.RecordedAt
	}

	return nil
}

// samePrefix checks that a capture is want and the capture's message,
// the system message apart. Configuration updates are left out: the
// builder puts a pending one at the next request, after the capture's
// message, where the session had it before its next response.
func samePrefix(got, want []llm.Item) error {
	got, want = withoutUpdates(withoutCapture(got)), withoutUpdates(want)
	if len(got) != len(want) {
		return fmt.Errorf("the capture has %d items, the replay %d", len(got), len(want))
	}
	// The system message names the capture's scratch workspace, so it
	// differs from capture to capture; from the next item on, only the
	// capture's own image store may.
	for i := 1; i < len(got); i++ {
		x, err := sameItemKey(got[i])
		if err != nil {
			return err
		}
		y, err := sameItemKey(want[i])
		if err != nil {
			return err
		}
		if !bytes.Equal(x, y) {
			return fmt.Errorf("the capture differs from the replay at item %d (%s against %s)", i, got[i].Type, want[i].Type)
		}
	}

	return nil
}

// statePath is a path into the image store of a capture's or a probe
// run's own state directory: a view_image output names the image it
// stored there, so each capture renders it under its own scratch
// directory, and the store's place is all that differs.
var statePath = regexp.MustCompile(`(?:/[^\s/"':]+)+/images/`)

// withoutStatePaths is s with each image store path as "<state>/images/".
func withoutStatePaths(s []byte) []byte {
	return statePath.ReplaceAll(s, []byte("<state>/images/"))
}

// sameItemKey is an item's JSON with the image store paths made the same,
// for comparing two captures' items.
func sameItemKey(it llm.Item) ([]byte, error) {
	data, err := json.Marshal(it)
	if err != nil {
		return nil, fmt.Errorf("failed to encode a history item: %w", err)
	}

	return withoutStatePaths(data), nil
}

func withoutUpdates(items []llm.Item) []llm.Item {
	return slices.DeleteFunc(slices.Clone(items), func(it llm.Item) bool { return it.Type == llm.ItemConfigurationUpdate })
}

// itemBefore is the session item before the turn whose response made next,
// the first item the model produced after a request point: found by its
// call ID, else its provider ID.
func itemBefore(items []sessionfile.Item, next llm.Item) (sessionfile.Item, error) {
	callID := ""
	if c, ok := next.Data.(llm.ToolCall); ok {
		callID = c.CallID
	}
	if callID == "" && next.ProviderID == "" {
		return sessionfile.Item{}, fmt.Errorf("the model's %s item has no ID to find it by", next.Type)
	}
	turnAt := map[string]int{}
	for i, it := range items {
		switch it.Kind {
		case sessionfile.KindTurn:
			var t sessionfile.Turn
			if it.Decode(&t) == nil {
				turnAt[t.ID] = i
			}
		case sessionfile.KindModelResponse:
			var r sessionfile.ModelResponse
			if it.Decode(&r) != nil || !madeBy(r.Response.Output, callID, next.ProviderID) {
				continue
			}
			ti, ok := turnAt[r.TurnID]
			if !ok || ti == 0 {
				return sessionfile.Item{}, fmt.Errorf("the response at item %d has no turn before it", it.Sequence)
			}

			return items[ti-1], nil
		}
	}

	return sessionfile.Item{}, errors.New("no response made the item after the point")
}

func madeBy(outputs []sessionfile.Output, callID, providerID string) bool {
	for _, o := range outputs {
		if providerID != "" && o.ProviderID == providerID {
			return true
		}
		if callID != "" && o.Type == sessionfile.OutputToolCall {
			var c sessionfile.ToolCall
			if o.Decode(&c) == nil && c.CallID == callID {
				return true
			}
		}
	}

	return false
}

// WriteProbeSession puts a cut's session under state/sessions, as M2 has
// it: the session file cut after the cut's item (Cut), the rewinds made by
// then, its settings file, and the record, when there is one, as the
// compaction log's only line. The record is dated just after the cut, so
// no rewind it follows sets it aside.
func WriteProbeSession(lab, state string, c ProbeCut, rec *compaction.Record) error {
	dir := filepath.Join(state, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("failed to make %s: %w", dir, err)
	}
	if err := Cut(filepath.Join(lab, c.Session+".session.jsonl"), filepath.Join(dir, c.Session+".session.jsonl"), c.Seq); err != nil {
		return err
	}
	if err := copyRewinds(lab, dir, c.Session, c.At); err != nil {
		return err
	}
	if err := copySettings(lab, dir, c.Session, c.Seq); err != nil {
		return err
	}
	if rec == nil {
		return nil
	}
	r := *rec
	r.At = c.At.Add(time.Millisecond)

	return compaction.OpenLog(dir, c.Session).Append(r)
}

// copySettings copies the session's settings file with its last sequence
// set to the cut's.
func copySettings(from, to, id string, seq uint64) error {
	data, err := os.ReadFile(filepath.Join(from, id+".uah.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to read the session's settings: %w", err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("failed to parse the session's settings: %w", err)
	}
	if _, ok := m["last_sequence"]; ok {
		m["last_sequence"] = json.RawMessage(strconv.FormatUint(seq, 10))
	}
	if data, err = json.Marshal(m); err != nil {
		return fmt.Errorf("failed to encode the session's settings: %w", err)
	}

	return os.WriteFile(filepath.Join(to, id+".uah.json"), data, 0o600)
}

// FindSession is the one session in lab whose ID starts with prefix.
func FindSession(lab, prefix string) (string, error) {
	_, ids, err := Sessions(lab)
	if err != nil {
		return "", err
	}
	var found []string
	for _, id := range ids {
		if strings.HasPrefix(id, prefix) {
			found = append(found, id)
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("%d sessions in the lab start with %q", len(found), prefix)
	}

	return found[0], nil
}

// expectedView is the request a probe run on the cut should send: the
// history up to the cut, rewritten with the record, then the probe.
func expectedView(history []llm.Item, c ProbeCut, rec *compaction.Record, probe string) ([]llm.Item, error) {
	view := slices.Clone(history[:c.Point])
	if rec != nil {
		var err error
		if view, err = compaction.Apply(view, *rec); err != nil {
			return nil, err
		}
	}

	return append(view, probeItem(probe)), nil
}
