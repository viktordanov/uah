package render

import (
	"cmp"
	"container/list"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

// Cache keeps the rendered lines of finished items per width.
type Cache struct {
	approval *approvalLayout // only the current approval
	// styles are the theme's styles the frames draw with.
	styles      *Styles
	entries     map[string]cacheEntry
	order       *list.List // most recently drawn first
	layoutBytes int
	heights     map[string]itemHeight
	layout      layoutKey
	pin         promptPin
	itemCount   int // a transcript cut can retire old height records
	// maxScroll is the estimated distance at the loaded top, or -1
	// when the last frame did not reach the first visible row.
	maxScroll  int
	pastTop    int
	pastBottom int
	coldTop    bool
	first      string
	// The session and its agent view share one layout budget.
	parent  *Cache
	view    *Cache
	viewID  string
	viewGen int
	// rows are the transcript lines the last frame's window showed, one
	// per row from screen row top, with window its lines (selection.go).
	rows   []state.TextPos
	window []string
	top    int
	// bottom is the transcript line on the window's bottom row and scrolled
	// the lines below it, which the shell reports back while the window is
	// pinned (Anchor); pill is where the new-output pill was drawn
	// (overlay.go).
	bottom     state.TextPos
	scrolled   int
	anchorTail state.TailVersion
	tail       tailCache
	itemCursor state.ItemCursor
	pill       cells
}

// MaxScroll returns -1 unless the first loaded row is visible. At the
// top it returns the estimated distance below the frame, which can
// change independently of movement. Use Anchor for the actual row.
func (c *Cache) MaxScroll() int { return c.maxScroll }

// PastTop counts the rows clamped at the loaded beginning on the last
// frame. Unlike Scroll, it never depends on estimated item heights.
func (c *Cache) PastTop() int { return c.pastTop }

type cacheEntry struct {
	version, width, links       int
	images                      uint64 // state.Graphics.Gen: the image IDs the lines name
	reasoning, details, grouped bool
	lines                       []string
	elem                        *list.Element
	cost                        int
}

// NewCache is a render cache that draws with the theme's styles. A new
// theme means a new cache, since cached lines carry the old colors.
func NewCache(t Theme) *Cache {
	return newCache(NewStyles(t), nil)
}

// The list's elements point back to it. Keep the list separate so those
// pointers do not make a whole frame's viewport state escape with it.
func newCache(styles *Styles, parent *Cache) *Cache {
	return &Cache{parent: parent, styles: styles, entries: map[string]cacheEntry{}, order: list.New(), maxScroll: -1}
}

// Styles are the styles the cache's frames draw with.
func (c *Cache) Styles() *Styles { return c.styles }

// view is how items are drawn: the compact default or the detailed view.
type view struct {
	reasoning, details bool
	group              *state.ToolGroup
	active             *state.Item
}

// lines returns an item's lines, from the cache when the item is not live.
func (c *Cache) lines(it *state.Item, width int, now time.Time, v view) []string {
	if it.Live() || v.active != nil {
		lines := c.styles.itemLines(*it, width, now, v)
		c.makeRoom(0)

		return lines
	}
	if e, ok := c.entries[it.Key]; ok && e.version == it.Version && e.width == width && e.reasoning == v.reasoning && e.details == v.details && e.grouped == (v.group != nil) && e.links == c.styles.linkGen && e.images == c.styles.graphics.Gen {
		c.order.MoveToFront(e.elem)

		return e.lines
	}
	lines := c.styles.itemLines(*it, width, now, v)
	c.keep(it.Key, cacheEntry{
		version: it.Version, width: width, reasoning: v.reasoning, details: v.details, grouped: v.group != nil, links: c.styles.linkGen,
		images: c.styles.graphics.Gen, lines: lines,
	})

	return lines
}

func (st *Styles) itemLines(it state.Item, w int, now time.Time, v view) []string { //nolint:gocyclo // a dispatch switch over a closed set; see docs/documentation/architecture.md
	if v.group != nil {
		return st.groupLines(it, v, w, now)
	}
	if !v.details {
		if lines, ok := st.compactLines(it, w, now); ok {
			return lines
		}
	}
	reasoning := v.reasoning
	switch it.Kind {
	case state.KindUser:
		suffix := ""
		switch it.Input {
		case state.InputSent:
			suffix = st.dim.Render("  sending…")
		case state.InputFailed:
			suffix = st.bad.Render("  not delivered")
		case state.InputQueued, state.InputDelivered:
		}

		return append(st.userLines(it.Text, suffix, w), st.imageLines(it.Raw, w)...)
	case state.KindRun:
		return []string{st.dim.Render(runRule(it, w, now))}
	case state.KindTurn:
		if it.Pending {
			return []string{st.dim.Render(fmt.Sprintf("  turn %d  ", it.Turn)) + st.tool.Render(spin(now)) + st.dim.Render(" thinking "+clock(now.Sub(it.Started)))}
		}

		return []string{st.dim.Render(fmt.Sprintf("  turn %d  %s in · %s out · %s", it.Turn, tokens(it.In), tokens(it.Out), secs(it.Duration)))}
	case state.KindTool:
		if len(it.Diff) > 0 {
			lines := append([]string{st.toolLine(it, w, now), diffIndent + st.diffSummary(it.Diff)}, st.editNote(it, w)...)

			return append(lines, st.diffBlock(it.Diff, w, 0)...)
		}

		return append(st.callLines(it, w, now), st.detailedNotes(it, w)...)
	case state.KindAgent:
		lines := st.agentLines(it, w, now)
		if v.details {
			for _, sub := range it.Sub {
				lines = append(lines, "    "+st.toolLine(sub, w-4, now))
			}
		}

		return lines
	case state.KindFinish:
		return nil // the run divider has it
	case state.KindContext:
		return st.contextLines(it.Context, w)
	case state.KindMCP:
		return st.mcpLines(it, w, v.details)
	case state.KindShell:
		return st.shellLines(it, w, now, v.details)
	case state.KindDiff:
		return st.gitDiffLines(it.GitDiff, w)
	case state.KindReview:
		return st.reviewLines(it, w, now, v.details)
	case state.KindAssistant:
		if it.Final {
			return append([]string{"", st.accent.Render("● answer")}, st.assistantLines(&it, w, "  ", "  ")...)
		}

		return st.assistantLines(&it, w, st.dim.Render("  · "), "    ")
	case state.KindReasoning:
		if !reasoning {
			return nil
		}

		return styleLines(wrapPrefixed(it.Text, w, "  ~ ", "    "), st.italic)
	case state.KindNotice:
		if it.Level == session.LevelNewSetting {
			return st.newSettingLines(it.Text, w)
		}
		// Information is plain gray text; only warnings and errors get a mark.
		style, mark, rest := st.notice, "  ", "  "
		switch it.Level {
		case session.LevelWarning:
			style, mark, rest = st.warn, "  ! ", "    "
		case session.LevelError:
			style, mark, rest = st.bad, "  ✗ ", "    "
		}
		var out []string
		i := 0
		for part := range strings.SplitSeq(it.Text, "\n") {
			prefix := rest
			if i == 0 {
				prefix = mark
			}
			out = append(out, styleLines(wrapPrefixed(part, w, prefix, rest), style)...)
			i++
		}

		return out
	}

	return nil
}

func runRule(it state.Item, w int, now time.Time) string {
	var text string
	if it.Status == core.StatusRunning {
		text = fmt.Sprintf("── run %s · running %s ", it.RunID, clock(now.Sub(it.Started)))
	} else {
		text = fmt.Sprintf("── run %s · %s · %s · %s tokens ", it.RunID, it.Status, secs(it.Wall), tokens(it.Tokens))
	}
	if pad := w - ansi.StringWidth(text); pad > 0 {
		text += strings.Repeat("─", pad)
	}

	return ansi.Truncate(text, w, "")
}

func (st *Styles) toolHeader(it state.Item, now time.Time) (string, string) {
	var mark, detail string
	switch it.Tool {
	case state.ToolCalled:
		mark, detail = st.tool.Render(spin(now)), st.dim.Render("starting")
	case state.ToolRunning:
		mark, detail = st.tool.Render(spin(now)), st.dim.Render("running "+clock(now.Sub(it.Started)))
	case state.ToolOK:
		mark, detail = st.ok.Render("✓"), st.dim.Render(it.Detail+" · "+secs(it.Duration))
	case state.ToolFailed:
		mark, detail = st.bad.Render("✗"), st.bad.Render(it.Detail)+st.dim.Render(" · "+secs(it.Duration))
	case state.ToolStopped:
		mark, detail = st.warn.Render("■"), st.warn.Render("stopped")
	}
	if it.Ended != "" && it.Tool != state.ToolFailed {
		detail += st.dim.Render(" · " + it.Ended) // how its background shell ended
	}
	if it.Told {
		detail += st.dim.Render(" · the agent was told")
	}

	return fmt.Sprintf("  %s %s  ", mark, st.tool.Render(it.Name)), detail
}

// callLines keeps the whole command in details. Long scripts and
// heredocs get the terminal width under their status, with newlines and
// indentation intact. A child agent's compact activity list still uses
// the single-line form.
func (st *Styles) callLines(it state.Item, w int, now time.Time) []string {
	if it.Command == "" {
		return []string{st.toolLine(it, w, now)}
	}
	head, detail := st.toolHeader(it, now)
	command := untab(it.DisplayCommand())
	if !strings.Contains(command, "\n") && ansi.StringWidth(head)+ansi.StringWidth(command)+2+ansi.StringWidth(detail) <= w {
		return []string{head + command + "  " + detail}
	}
	lines := []string{head + detail}
	// The code block supplies one padding column. Add the other to
	// align the command with the status mark and its copy gutter.
	for _, line := range st.markdown.LiteralCode(command, max(1, w-1)) {
		lines = append(lines, " "+line)
	}

	return lines
}

func (st *Styles) toolLine(it state.Item, w int, now time.Time) string {
	head, detail := st.toolHeader(it, now)
	room := w - ansi.StringWidth(head) - ansi.StringWidth(detail) - 2
	label := it.Label
	if it.Command != "" {
		label = oneLine(untab(it.DisplayCommand()))
	}

	return head + ansi.Truncate(label, max(room, 8), "…") + "  " + detail
}

// detailedNotes are a call's second lines in the detailed view: as in the
// compact view, under the call's text, but whole, wrapped to the width.
func (st *Styles) detailedNotes(it state.Item, w int) []string {
	indent := strings.Repeat(" ", 2+1+1+ansi.StringWidth(it.Name)+2) // "  ✓ Bash  "
	var out []string
	for _, n := range st.toolNotes(it) {
		out = append(out, styleLines(wrapPrefixed(cmp.Or(n.full, n.text), w, indent, indent), n.style)...)
	}

	return out
}

// wrapPrefixed wraps text to width w with first and continuation prefixes.
// newSettingWidth is the widest a new setting's note wraps, so it reads as
// a short block rather than lines across a wide terminal.
const newSettingWidth = 96

// newSettingLines draw a setting new since the last run: its name after a
// ✦ in the accent, which catches the eye, then what it does and how to set
// it in the notices' gray, no wider than newSettingWidth.
func (st *Styles) newSettingLines(text string, w int) []string {
	w = min(w, newSettingWidth)
	head, body, _ := strings.Cut(text, "\n")
	out := styleLines(wrapPrefixed(head, w, "  ✦ ", "    "), st.accent.Bold(true))
	for part := range strings.SplitSeq(body, "\n") {
		out = append(out, styleLines(wrapPrefixed(part, w, "    ", "    "), st.notice)...)
	}

	return out
}

func wrapPrefixed(text string, w int, first, rest string) []string {
	text = untab(text)
	width := max(w-ansi.StringWidth(first), 10)
	var out []string
	for para := range strings.SplitSeq(strings.TrimRight(text, "\n"), "\n") {
		for line := range strings.SplitSeq(ansi.Wrap(para, width, ""), "\n") {
			prefix := rest
			if len(out) == 0 {
				prefix = first
			}
			out = append(out, prefix+line)
		}
	}
	if len(out) == 0 {
		out = []string{first}
	}

	return out
}

func styleLines(lines []string, style interface{ Render(...string) string }) []string {
	for i, l := range lines {
		lines[i] = style.Render(l)
	}

	return lines
}

func spin(now time.Time) string { return spinner[(now.UnixMilli()/100)%int64(len(spinner))] }

func clock(d time.Duration) string {
	d = max(d, 0).Round(time.Second)
	if d >= time.Hour {
		return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
	}

	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

func secs(d time.Duration) string {
	if d >= 2*time.Minute {
		return clock(d)
	}

	return fmt.Sprintf("%.1fs", d.Seconds())
}

// tokens formats a count as 834, 12.4k, or 1.2M.
func tokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}

	return strconv.FormatInt(n, 10)
}
