package models

import "strings"

// Profile is how uah treats one model family: how it counts the tokens of
// a request, and which changes to the history the provider accepts
// without a loss. The values are in one table (profiles.go), so that a
// change for a model is one edit there. The context window comes from the
// catalog, not from the table.
type Profile struct {
	// Family is the model ID prefix of the table row, such as "gpt-6.2";
	// "" for the default row.
	Family string
	// Window is the context window in tokens: the catalog's value, else
	// DefaultWindow. ProfileFor leaves it 0; Manager.Profile and
	// BundledProfile fill it.
	Window int64
	// WindowKnown is true when Window came from a catalog.
	WindowKnown bool
	// BytesPerToken is the bytes of text in one token, for estimates.
	BytesPerToken int64
	// ReasoningBytesPerToken is the bytes of a reasoning item's encrypted
	// content that stand for one reasoning token, for an item whose
	// response's reasoning tokens are not known. 0 keeps Codex's estimate
	// from the length (3/4 of it, less 650 bytes, at BytesPerToken).
	ReasoningBytesPerToken float64
	// EditsInPlace is true when earlier history may change without losing
	// the model's reasoning: an old tool output replaced by a stub, or
	// whole items deleted. When it is false, any change before a reasoning
	// item loses it: on gpt-6.2 an edit in place (E1) and a deletion of
	// whole model responses (B1) both make the server drop every later
	// reasoning item (prefix_mismatch).
	EditsInPlace bool
	// ReplaysReasoning is true when the reasoning items of earlier turns
	// go to the model and count as input. When it is false, the server
	// drops them at the turn boundary.
	ReplaysReasoning bool
}

// DefaultWindow is the context window of a model that no catalog knows,
// as Codex assumes for an unknown model.
const DefaultWindow = 272_000

// ProfileFor is the table row for the model ID. It finds the row as the
// catalog finds a model's metadata, but ignores case: the exact family,
// else the longest family that starts the ID, else the same after one
// simple namespace (openai/gpt-6.2-astra → gpt-6.2). A model that no row
// matches gets the default row. Window is 0: use Manager.Profile or
// BundledProfile for it.
func ProfileFor(model string) Profile {
	if i := match(strings.ToLower(model), families); i >= 0 {
		return profiles[i]
	}

	return DefaultProfile()
}

// families are the table's families, in its order, for match.
var families = func() []string {
	keys := make([]string, len(profiles))
	for i, p := range profiles {
		keys[i] = p.Family
	}

	return keys
}()

// DefaultProfile is the row for a model that no other row matches.
func DefaultProfile() Profile {
	for _, p := range profiles {
		if p.Family == "" {
			return p
		}
	}
	panic("models: the profile table has no default row")
}

// TokensForBytes is the tokens that n bytes of text take, rounded up.
func (p Profile) TokensForBytes(n int64) int64 {
	if n <= 0 {
		return 0
	}

	return (n + p.BytesPerToken - 1) / p.BytesPerToken
}

// Profile is the model's profile with its context window from the session
// provider's last catalog, else the bundled one, else DefaultWindow.
func (m *Manager) Profile(model string) Profile {
	return withWindow(model, m.Window)
}

// BundledProfile is the model's profile with its context window from the
// catalog shipped with uah, for callers without a provider's list.
func BundledProfile(model string) Profile {
	return withWindow(model, BundledWindow)
}

func withWindow(model string, window func(string) (int64, bool)) Profile {
	p := ProfileFor(model)
	p.Window, p.WindowKnown = window(model)
	if !p.WindowKnown {
		p.Window = DefaultWindow
	}

	return p
}
