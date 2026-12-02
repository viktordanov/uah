package compaction

import (
	"strconv"
	"strings"
)

// The facts about models that compaction depends on. They are here, in
// one place, until item 165 (the model profile) gives them: replace these
// functions with the profile's answers, and nothing else in the package
// changes.

// EditsInPlaceSafe reports whether the model's provider keeps the
// reasoning items after an input item that changed since an earlier
// request. On gpt-6.2-astra it does not: an output stubbed in place makes
// the server remove every later reasoning item (input_transformations,
// reason prefix_mismatch), so elision there should delete whole items
// (ShapeDelete), which keeps them (experiment E1,
// docs/design/compaction-strategies.md). gpt-6.2 and later are taken to
// behave so; only gpt-6.2-astra was checked.
//
// Item 165 replaces this function.
func EditsInPlaceSafe(model string) bool {
	return !gptAtLeast(model, 6, 2)
}

// gptAtLeast reports whether model is an OpenAI GPT model of version
// major.minor or later, such as gpt-6.2-astra or gpt-7, with or without a
// provider's prefix (openai/gpt-6.2).
func gptAtLeast(model string, major, minor int) bool {
	name := strings.ToLower(model[strings.LastIndex(model, "/")+1:])
	rest, ok := strings.CutPrefix(name, "gpt-")
	if !ok {
		return false
	}
	version, _, _ := strings.Cut(rest, "-")
	majorText, minorText, _ := strings.Cut(version, ".")
	gotMajor, err := strconv.Atoi(majorText)
	if err != nil {
		return false
	}
	gotMinor := 0
	if minorText != "" {
		if gotMinor, err = strconv.Atoi(minorText); err != nil {
			return false
		}
	}

	return gotMajor > major || gotMajor == major && gotMinor >= minor
}
