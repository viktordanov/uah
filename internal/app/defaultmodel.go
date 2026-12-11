package app

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/session"
)

// DefaultCodexModel is the default model on openai-codex and openai: Codex
// rust-v0.177.1 ranks gpt-6.3-astra first in its catalog, and the owner
// pinned it (ledger item 167). OpenAI rolls a new model out by account, so
// a login whose list lacks it gets the first model of codexFallbacks that
// the list has.
const DefaultCodexModel = "gpt-6.3-astra"

// PreviousCodexModel is the default before gpt-6.3-astra, for a login
// whose list lacks it: Codex rust-v0.159.1 ranked gpt-6.1-sol first.
const PreviousCodexModel = "gpt-6.1-sol"

// FallbackCodexModel is openai-codex's model before gpt-6.1-sol, for a
// login whose list has neither, and without a list.
const FallbackCodexModel = "gpt-6-sol"

// codexFallbacks are the defaults in order: the first that the provider's
// list has is the default.
var codexFallbacks = []string{DefaultCodexModel, PreviousCodexModel}

// fallbackModels are the providers with a default model and the model each
// gets while its list has none of codexFallbacks: gpt-6-sol on
// openai-codex, and on openai the runner's default, gpt-6-astra, which led
// Codex's catalog at rust-v0.156.1.
var fallbackModels = map[string]string{CodexProvider: FallbackCodexModel, models.ProviderOpenAI: "gpt-6-astra"}

// DefaultModel is the provider's default model for its list: the first of
// codexFallbacks that the list has, when the list came from the provider,
// else the provider's fallback. The bundled list cannot say what a login
// has.
func DefaultModel(provider string, c models.Catalog) string {
	if c.Authoritative() {
		for _, id := range codexFallbacks {
			if _, ok, _ := c.Lookup(id); ok {
				return id
			}
		}
	}

	return fallbackModels[provider]
}

// SettleModel picks the default model from the provider's list when
// nothing named the model; a named model stays. Off openai-codex the
// session's model also reviews, unless review.model names another.
func (r *Resolved) SettleModel(c models.Catalog) {
	if !r.DefaultModel {
		return
	}
	old := r.Settings.Model
	r.Settings.Model = DefaultModel(r.Settings.Provider, c)
	if r.Settings.Provider != CodexProvider && r.Review.Model == old {
		r.Review.Model = r.Settings.Model
	}
}

// modelNotices are the warnings about the model's settings that its
// catalog entry does not take: the effort and model_verbosity.
func modelNotices(c models.Catalog, r Resolved) []string {
	var notices []string
	for _, notice := range []string{effortNotice(c, r.Settings), verbosityNotice(c, r.Settings.Model, r.Verbosity)} {
		if notice != "" {
			notices = append(notices, notice)
		}
	}

	return notices
}

// effortNotice warns when the model's catalog entry does not list the
// effort, such as ultra on gpt-6-luna; the provider decides, so the session
// still opens.
func effortNotice(c models.Catalog, s session.Settings) string {
	if s.Effort == session.EffortPersistent {
		return "" // the session runs the model's default in its place, and says so
	}
	m, ok := c.Metadata(s.Model)
	if !ok || len(m.ReasoningLevels) == 0 || slices.Contains(m.ReasoningLevels, s.Effort) {
		return ""
	}

	return fmt.Sprintf("%s does not list effort %s (it lists %s); the provider may refuse it", s.Model, s.Effort, strings.Join(m.ReasoningLevels, ", "))
}

// advisorNotices are the warnings about the advisor: its model is set but
// the session's provider cannot run it, so it is off, the provider's list
// lacks the model, or PATH lacks its command.
func advisorNotices(c models.Catalog, r Resolved) []string {
	a := r.Advisor
	switch {
	case a.Off:
		return nil
	case len(a.Command) > 0:
		return advisorCommandNotices(a.Command[0])
	case a.Model == "":
		return nil
	case !embedded.AdvisorProvider(r.Settings.Provider):
		return []string{fmt.Sprintf("advisor.model is set, but the advisor needs the %s provider and this session uses %s; the advisor is off", CodexProvider, r.Settings.Provider)}
	}
	if err := c.Check(a.Model); err != nil {
		return []string{fmt.Sprintf("advisor.model: %v; the advisor's calls may fail", err)}
	}

	return nil
}

// advisorCommandNotices warns when the advisor's command is a program
// name that PATH does not have; its calls would fail, and the agent go on
// without advice. A path is not checked.
func advisorCommandNotices(program string) []string {
	if strings.ContainsRune(program, filepath.Separator) {
		return nil
	}
	if _, err := exec.LookPath(program); err != nil {
		return []string{fmt.Sprintf("advisor.command: %s is not in PATH; the advisor's calls will fail", program)}
	}

	return nil
}
