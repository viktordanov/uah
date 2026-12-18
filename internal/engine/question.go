package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// QuestionToolName is Codex's question tool: the agent asks the user one to
// three short questions, each with a few options, and waits for the
// answers (codex-rs core/src/tools/handlers/request_user_input_spec.rs).
const QuestionToolName = "request_user_input"

// QuestionPlanType is the remote job plan an answered request_user_input
// call runs as. The plan keeps the questions and the answers, and the
// completed job returns the answers to the model.
const QuestionPlanType = "uah.request_user_input"

// OtherAnswer is the label of the choice the client adds to every
// question, as Codex's TUI adds it ("None of the above"): the user answers
// in their own words, in a note.
const OtherAnswer = "None of the above"

// NotePrefix starts an answer the user typed, as Codex's TUI sends a note.
const NotePrefix = "user_note: "

// QuestionOption is one choice of a question. Preview is uah's addition
// to Codex's schema: an optional monospace text (code, an ASCII layout, a
// config) the picker shows beside the options.
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	Preview     string `json:"preview,omitempty"`
}

// Question is one of a request_user_input call's questions.
type Question struct {
	ID       string           `json:"id"`
	Header   string           `json:"header"`
	Question string           `json:"question"`
	Options  []QuestionOption `json:"options"`
}

// Answer is the user's answer to one question: the chosen option's label,
// then a note they typed (NotePrefix), as Codex's RequestUserInputAnswer.
// An empty list is a question left unanswered.
type Answer struct {
	Answers []string `json:"answers"`
}

// Answers are the answers by question ID.
type Answers map[string]Answer

// QuestionRequest is a request_user_input call: its ID and its questions,
// and, for a subagent's call, the agent that asks.
type QuestionRequest struct {
	CallID    string
	Questions []Question
	// AgentID is the main agent's subagent that asks, or whose own
	// subagent asks: the agent the user can open to read the transcript
	// ("": the main agent asks).
	AgentID string
	// AgentPath are the nicknames from that subagent down to the one that
	// asks, such as Ada, Rex for Ada's subagent Rex.
	AgentPath []string
}

// AskUser shows the questions to the user and waits for the answers, with
// no time limit. It returns ctx's error when ctx ends first, such as when
// the user interrupts the run, ErrQuestionsSkipped when the user skipped a
// subagent's questions, and ErrNoUser when no user can answer.
type AskUser func(ctx context.Context, q QuestionRequest) (Answers, error)

// ErrQuestionsSkipped is a subagent's questions that the user skipped
// (esc): the subagent gets QuestionSkipped and continues.
var ErrQuestionsSkipped = errors.New("the user skipped the questions")

// ErrNoUser is questions no user can answer, such as a subagent's in a
// session that a script drives.
var ErrNoUser = errors.New("no user can answer in this session")

// QuestionSkipped is the call's result when the user skipped the questions.
const QuestionSkipped = "the user skipped the question"

// QuestionResult is the tool's result for the model: Codex's
// RequestUserInputResponse, {"answers":{"<id>":{"answers":[...]}}}.
func QuestionResult(a Answers) string {
	if a == nil {
		a = Answers{}
	}
	out, _ := json.Marshal(struct { //nolint:errchkjson // strings only
		Answers Answers `json:"answers"`
	}{a})

	return string(out)
}

// QuestionPlan is the plan of an answered call's job. Skipped is a
// subagent's questions the user skipped: the result is QuestionSkipped.
type QuestionPlan struct {
	Questions []Question `json:"questions"`
	Answers   Answers    `json:"answers"`
	Skipped   bool       `json:"skipped,omitempty"`
	// Stamp is AnswerOrigin of the call the user answered, set only when
	// the user answered (AskUser), for the call's arguments and the plan's
	// Result: the result carries it, so the
	// auto-reviewer trusts the answers. A plan from before it has none.
	Stamp string `json:"stamp,omitempty"`
}

// answerOrigin prefixes AnswerOrigin.
const answerOrigin = "user-answer:"

// AnswerOrigin stamps the result of a request_user_input call the user
// answered (llm.ToolResult.Origin) with a digest of the call's arguments
// and the result's text, so the stamp vouches for the answers only beside
// that very question, and only for that very text: a result shortened or
// rewritten after it was stamped is not the user's.
func AnswerOrigin(arguments, result string) string {
	h := sha256.New()
	for _, s := range []string{arguments, result} {
		h.Write([]byte(strconv.Itoa(len(s)) + ":" + s))
	}

	return answerOrigin + hex.EncodeToString(h.Sum(nil)[:16])
}

// IsAnswerOrigin reports whether origin is an answer's stamp, for any
// question: only the question tool's result translator writes one.
func IsAnswerOrigin(origin string) bool {
	return strings.HasPrefix(origin, answerOrigin)
}

// AnsweredBy reports whether a result's Origin says the user answered the
// call with these arguments with this text.
func AnsweredBy(origin, arguments, result string) bool {
	return strings.HasPrefix(origin, answerOrigin) && origin == AnswerOrigin(arguments, result)
}

// Result is the plan's result for the model.
func (p QuestionPlan) Result() string {
	if p.Skipped {
		return QuestionSkipped
	}

	return QuestionResult(p.Answers)
}

// QuestionsAnswered is what the user answered to a request_user_input
// call. The embedded engine adds it to the run's stream when the session
// stores the call's result, and session.Load adds it to a loaded
// transcript, from the same stored result.
type QuestionsAnswered struct {
	At        time.Time
	CallID    string
	Questions []Question
	Answers   Answers
	// Skipped is a subagent's questions the user skipped.
	Skipped bool
}

func (e QuestionsAnswered) OccurredAt() time.Time { return e.At }

// QuestionsFromItem reads a session item, one line of the session file as
// the runner writes it, and returns the answers when the item completes a
// request_user_input call.
func QuestionsFromItem(line []byte) (QuestionsAnswered, bool) {
	if !bytes.Contains(line, []byte(QuestionPlanType)) {
		return QuestionsAnswered{}, false
	}
	var item struct {
		RecordedAt time.Time
		Kind       string
		Data       struct {
			CallID     string
			Operations []struct {
				Type, Status string
				State        struct {
					Plan struct {
						Type string
						Data json.RawMessage
					}
				}
			}
		}
	}
	if json.Unmarshal(line, &item) != nil || item.Kind != toolCallStatus {
		return QuestionsAnswered{}, false
	}
	for _, op := range item.Data.Operations {
		if op.Type != remoteJob || op.Status != opCompleted || op.State.Plan.Type != QuestionPlanType {
			continue
		}
		var p QuestionPlan
		if json.Unmarshal(op.State.Plan.Data, &p) == nil {
			return QuestionsAnswered{At: item.RecordedAt, CallID: item.Data.CallID, Questions: p.Questions, Answers: p.Answers, Skipped: p.Skipped}, true
		}
	}

	return QuestionsAnswered{}, false
}
