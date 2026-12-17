package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/clipperhouse/uax29/v2/graphemes"
	"github.com/google/uuid"
)

// ComputerTool is a built-in backed by a private MCP connection. In
// particular, the plugin's js tool is never in the session's tool catalog.
const ComputerTool = "computer_use"

type computerInput struct {
	boundary               string
	Action, App, Text      string
	Element, X, Y          *int
	ToX                    int `json:"to_x"`
	ToY                    int `json:"to_y"`
	Diff                   bool
	Button, Modifiers      string
	Count                  int
	Duration               int `json:"duration_ms"`
	Direction              string
	Pages                  float64
	Format, Prefix, Suffix string
	SelectionType          string `json:"selection_type"`
	Name, Value            string
}

// Build both the human prompt and the program from the same parsed values.
// Model strings are always JSON literals, never method names or source.
func (a *computerInput) prepare(args json.RawMessage, previous observedApp) (prompt string, steps []string, err error) {
	if err := a.decode(args); err != nil {
		return "", nil, fmt.Errorf("invalid computer_use arguments: %w", err)
	}
	// Screenshot-only reads advance the native diff baseline without
	// delivering a tree. A new binding or failed observation resets it too.
	a.Diff = a.Diff && previous.hasTree && previous.name == a.App
	if a.Action == actionListApps {
		return "List Mac applications", []string{`await nodeRepl.write(JSON.stringify(await cua.listApps({emit:false})))`}, nil
	}
	if a.Action == actionType {
		return fmt.Sprintf("In %q type %q", a.App, a.Text), a.typeSteps(), nil
	}
	if a.Action == actionCombined || a.Action == actionScreenshot {
		// getApp emits an older tree on initial binding, concatenated with
		// the next observation. Mark where the paired state starts.
		a.boundary = uuid.NewString()
	}
	prompt, code, err := a.script()

	return prompt, []string{code}, err
}

func (a computerInput) guard() string {
	app, _ := json.Marshal(a.App) //nolint:errchkjson // strings always encode
	return fmt.Sprintf(`if (globalThis.uahName !== %s) { throw new Error("Inspect this app first in the current run"); }`, app)
}

// Keep normal text to one native write. Split documents between grapheme
// clusters so even combining marks, emoji sequences and CRLF stay together.
// The target size is soft: never split a single oversized cluster.
func (a computerInput) typeSteps() []string {
	const target = 8 << 10
	guard := a.guard()
	var steps []string
	add := func(s string) {
		text, _ := json.Marshal(s) //nolint:errchkjson // strings always encode
		steps = append(steps, guard+fmt.Sprintf(" await uahApp.typeText(%s)", text))
	}
	start := 0
	if len(a.Text) > target {
		g := graphemes.FromString(a.Text)
		for g.Next() {
			from, end := g.Start(), g.End()
			if from > start && end-start > target {
				add(a.Text[start:from])
				start = from
			}
		}
	}
	add(a.Text[start:])

	return steps
}

func (a computerInput) observation() (prompt, code string) {
	app, _ := json.Marshal(a.App) //nolint:errchkjson // strings always encode
	// getApp emits the initial AX tree. Reuse its binding for subsequent
	// actions: element IDs refer to the most recent observation.
	bind := fmt.Sprintf("if (globalThis.uahName !== %s) { globalThis.uahApp = await cua.getApp(%s); globalThis.uahName = %s; ", app, app, app)
	options := fmt.Sprintf("{disableDiffing:%t}", !a.Diff)
	switch a.Action {
	case actionInspect:
		return fmt.Sprintf("Read %q", a.App), bind + "} else { await uahApp.getAXState(" + options + "); }"
	case actionCombined:
		return fmt.Sprintf("Read and capture %q", a.App), bind + fmt.Sprintf(`} await nodeRepl.write(%q,"cua.state"); await uahApp.getAXStateAndScreenshot(%s)`, a.boundary, options)
	default:
		return fmt.Sprintf("Read and capture %q", a.App), bind + fmt.Sprintf(`} await nodeRepl.write(%q,"cua.state"); await uahApp.getScreenshot()`, a.boundary)
	}
}

func (a computerInput) stateText(text string) string {
	if a.Action == actionScreenshot {
		// getApp may have emitted a tree before getScreenshot took
		// a different snapshot. Only the image is current.
		return ""
	}
	if a.boundary != "" {
		_, text, _ = strings.Cut(text, a.boundary)
	}

	return text
}

// Only fixed method names reach this helper. Serialize every argument,
// including options, as data rather than interpolating model text.
func (a computerInput) invoke(prompt, method string, args ...any) (string, string, error) {
	parts := make([]string, len(args))
	for i, arg := range args {
		data, err := json.Marshal(arg)
		if err != nil {
			return "", "", err
		}
		parts[i] = string(data)
	}

	if a.Action != actionClick {
		prompt = fmt.Sprintf("In %q %s", a.App, prompt)
	}

	return prompt, a.guard() + " await uahApp." + method + "(" + strings.Join(parts, ",") + ")", nil
}

func (a computerInput) script() (prompt, code string, err error) {
	if a.observes() {
		prompt, code = a.observation()
		return prompt, code, nil
	}
	switch a.Action {
	case actionClick, actionScroll:
		return a.pointer()
	case actionDrag:
		return a.invoke(fmt.Sprintf("drag (%d,%d) to (%d,%d)", *a.X, *a.Y, a.ToX, a.ToY), "drag", [2]int{*a.X, *a.Y}, [2]int{a.ToX, a.ToY})
	case actionKey:
		if len(a.Text) > 256 {
			return "", "", errors.New("provide a key chord of 1 to 256 bytes")
		}
		key := macChord(a.Text)
		prompt = fmt.Sprintf("press %q", a.Text)
		if a.Duration > 0 {
			return a.invoke(fmt.Sprintf("%s for %d ms", prompt, a.Duration), "pressKey", key, map[string]int{"durationMs": a.Duration})
		}

		return a.invoke(prompt, "pressKey", key)
	case actionPaste:
		if a.Format == "" {
			a.Format = "text"
		}
		return a.invoke(fmt.Sprintf("paste %s %q", a.Format, a.Text), "paste", a.Text, map[string]string{fieldFormat: a.Format})
	case actionSet:
		return a.invoke(fmt.Sprintf("set element %d to %q", *a.Element, a.Value), "setValue", *a.Element, a.Value)
	case actionSecondary:
		return a.invoke(fmt.Sprintf("perform %q on element %d", a.Name, *a.Element), "performSecondaryAction", *a.Element, a.Name)
	case actionSelect:
		return a.selectText()
	default:
		return "", "", errors.New("unknown computer_use action")
	}
}

func (a computerInput) selectText() (prompt, code string, err error) {
	opts := map[string]string{}
	prompt = fmt.Sprintf("select %q in element %d", a.Text, *a.Element)
	if a.SelectionType != "" {
		opts["selectionType"] = a.SelectionType
		prompt += " (" + a.SelectionType + ")"
	}
	if a.Prefix != "" {
		opts["prefix"] = a.Prefix
		prompt += fmt.Sprintf(" after %q", a.Prefix)
	}
	if a.Suffix != "" {
		opts["suffix"] = a.Suffix
		prompt += fmt.Sprintf(" before %q", a.Suffix)
	}

	return a.invoke(prompt, "selectText", *a.Element, a.Text, opts)
}

func (a computerInput) pointer() (prompt, code string, err error) {
	var target any
	var at string
	switch {
	case a.Element != nil && a.X == nil && a.Y == nil:
		target = *a.Element
		at = fmt.Sprintf("element %d", *a.Element)
	case a.Element == nil && a.X != nil && a.Y != nil:
		target = [2]int{*a.X, *a.Y}
		at = fmt.Sprintf("(%d,%d)", *a.X, *a.Y)
	default:
		return "", "", errors.New("provide an element index or both x and y")
	}
	if a.Action == actionScroll {
		if a.Pages == 0 {
			a.Pages = 1
		}
		return a.invoke(fmt.Sprintf("scroll %s %g pages at %s", a.Direction, a.Pages, at), "scroll", target, a.Direction, a.Pages)
	}

	return a.click(target, at)
}

func (a computerInput) click(target any, at string) (prompt, code string, err error) {
	// Reserve time for dispatch and intervals between clicks inside the
	// two-minute action deadline. Both factors are bounded by the schema.
	if a.Count*a.Duration > 90000 {
		return "", "", errors.New("total click hold time cannot exceed 90 seconds")
	}
	prompt = fmt.Sprintf("Click %s in %q", at, a.App)
	opts := map[string]any{}
	if a.Button != "" {
		opts["mouseButton"] = a.Button
		prompt += " with " + a.Button + " button"
	}
	if a.Count > 0 {
		opts["clickCount"] = a.Count
		prompt += fmt.Sprintf(" %d times", a.Count)
	}
	if a.Modifiers != "" {
		key := macChord(a.Modifiers)
		opts["key"] = key
		prompt += fmt.Sprintf(" holding %q", key)
	}
	if a.Duration > 0 {
		opts["durationMs"] = a.Duration
		prompt += fmt.Sprintf(" for %d ms each", a.Duration)
	}
	if len(opts) == 0 {
		return a.invoke(prompt, "click", target)
	}

	return a.invoke(prompt, "click", target, opts)
}

// The desktop service uses X11 key names for Mac shortcuts.
func macChord(text string) string {
	keys := strings.Split(text, "+")
	last := len(keys) - 1
	for i, k := range keys {
		if strings.EqualFold(k, "cmd") || strings.EqualFold(k, "command") {
			keys[i] = "super"
		}
	}
	if last > 0 && len(keys[last]) == 1 {
		keys[last] = strings.ToLower(keys[last])
	}

	return strings.Join(keys, "+")
}
