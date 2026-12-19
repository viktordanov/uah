package term

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/colorprofile"
)

// FrameRate is the most frames a second the screen is drawn. A change
// after a pause draws at once; changes that come faster are drawn
// together, one frame per 1/FrameRate.
const FrameRate = 30

// Options say where a program runs. The zero value runs on the process's
// terminal.
type Options struct {
	// In and Out are the terminal (default os.Stdin and os.Stdout).
	In  io.Reader
	Out io.Writer
	// Width and Height, when set, fix the screen's size and make the
	// program headless, for tests and tools/perf: no raw mode, no signals,
	// and no resizes.
	Width, Height int
	// Env is the environment that names the terminal: TERM, COLORTERM,
	// NO_COLOR (default os.Environ()).
	Env []string
	// Profile is the colour profile the output is downsampled to (default:
	// detected from Out and Env); styles below true colour are converted.
	Profile colorprofile.Profile
	// SyncInMultiplexer asks tmux or screen about synchronized output
	// (mode 2026) too. It is off by default: inside one, the mode makes
	// the multiplexer send its whole pane to its clients on every frame.
	SyncInMultiplexer bool
	// KeepBlanks writes a row's trailing blanks as spaces, instead of
	// dropping them or erasing to the row's end on their background (EL),
	// for a terminal that erases without the background in force.
	KeepBlanks bool
	// StatusApp, when set, sends the view's Status records (OSC 7501) as
	// this program's, such as "uah".
	StatusApp string

	// clock is the time source (default the real one); loop tests fake it.
	clock clock
	// endOnEOF makes a headless program end when its input ends, as one
	// on a terminal does; for tests.
	endOnEOF bool
	// graphics makes a headless terminal draw images with this cell size;
	// for tests.
	graphics *GraphicsMsg
}

// Program runs a model on a terminal: one goroutine owns the model, takes
// input, resizes, and command results in order, and draws a frame when
// something changed, at most FrameRate a second. While nothing happens it
// sleeps: no timer runs.
type Program struct {
	model Model
	opts  Options
	// msgs carries command results and Send's messages to the loop.
	msgs chan Msg
	// done is closed when Run returns, so commands still running drop
	// their results.
	done     chan struct{}
	doneOnce sync.Once
	ctx      context.Context

	term   *terminal
	screen *Screen
	clock  clock
	// dirty is set when an update ran since the last frame; last is when
	// the last frame was drawn.
	dirty bool
	last  time.Time
	// invalidate retires the displayed view when Exec gives up the screen.
	invalidate func()
	quit       bool
	// What the terminal was last told.
	mouse bool
	title string
	// cursorStyle is the DECSCUSR set (0: the terminal's own), and
	// cursorColor the OSC 12 colour ("": the terminal's own).
	cursorStyle int
	cursorColor string
	// status is each status record's last report, by ID (status.go).
	status map[string]string
	// panicked is a command's panic, re-raised on the loop.
	panicked any
	// fatal ends the loop with an error: the terminal could not be taken
	// back after Exec, or frames keep failing to write.
	fatal error
	// stopped is set when a stop signal or the context ended Run while a
	// program ran on the released terminal.
	stopped bool
	// writeFails counts the frames that failed to write in a row; resend
	// makes the next frame send the modes again after one did.
	writeFails int
	resend     bool
	// graphics is what the terminal draws beyond text, when it shows
	// images (graphicsOK); images are the images sent (graphics.go).
	graphics   GraphicsMsg
	graphicsOK bool
	images     sentImages
	// replay makes the next frame send the images again first: writing
	// them after Exec failed.
	replay bool
}

// NewProgram returns a program that runs model.
func NewProgram(model Model, opts Options) *Program {
	if opts.clock == nil {
		opts.clock = realClock{}
	}
	if opts.Env == nil {
		opts.Env = os.Environ()
	}
	if opts.In == nil {
		opts.In = os.Stdin
	}
	if opts.Out == nil {
		opts.Out = os.Stdout
	}

	return &Program{model: model, opts: opts, msgs: make(chan Msg, 256), done: make(chan struct{}), clock: opts.clock}
}

// Run runs model until it quits or ctx ends, and returns the model as it
// was last.
func Run(ctx context.Context, model Model, opts Options) (Model, error) {
	return NewProgram(model, opts).Run(ctx)
}

// Send gives the model a message, as a command's result would. It does
// nothing once the program ended.
func (p *Program) Send(msg Msg) {
	select {
	case p.msgs <- stampInput(msg):
	case <-p.done:
	}
}

// Quit ends the program after one last frame.
func (p *Program) Quit() { p.Send(QuitMsg{}) }

// Run runs the program until the model quits, ctx ends, or the process is
// told to stop (SIGTERM, SIGHUP, SIGINT); each leaves the terminal as it
// found it, a panic too, which Run raises again after the terminal is
// restored.
func (p *Program) Run(ctx context.Context) (final Model, err error) {
	ctx, cancel := context.WithCancel(ctx)
	p.ctx = ctx
	defer cancel()
	defer p.doneOnce.Do(func() { close(p.done) })

	t, err := openTerminal(p.opts)
	if err != nil {
		return p.model, err
	}
	p.term = t
	defer func() {
		if r := recover(); r != nil {
			_ = t.leave(p.restore())
			p.sendLeaveStatus(fmt.Sprint("uah stopped: ", r))
			panic(r)
		}
	}()
	if err := t.enter(); err != nil {
		_ = t.leave("")

		return p.model, err
	}
	w, h := t.size()
	p.graphics, p.graphicsOK = t.graphics()
	p.screen = NewScreen(w, h)
	p.screen.keepBlanks = p.opts.KeepBlanks
	if err := t.startInput(ctx); err != nil {
		_ = t.leave("")

		return p.model, err
	}

	err = p.loop(w, h) //nolint:contextcheck // the loop runs on p.ctx, made from ctx above
	if lerr := t.leave(p.restore()); err == nil {
		err = lerr
	}
	failure := ""
	if err != nil { // the loop's, or leaving's
		failure = "uah stopped: " + err.Error()
	}
	p.sendLeaveStatus(failure)

	return p.model, err
}

// loop is the event loop: it waits for the next input, signal, command
// result, or the frame timer, takes whatever else is already waiting, and
// then draws or arms the timer.
func (p *Program) loop(w, h int) error {
	p.update(WindowSizeMsg{Width: w, Height: h})
	if p.graphicsOK {
		p.update(p.graphics)
	}
	p.exec(p.model.Init())
	var (
		frame <-chan time.Time
		stop  func()
	)
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	for !p.quit {
		if p.dirty && frame == nil {
			if wait := time.Second/FrameRate - p.clock.Since(p.last); wait > 0 {
				frame, stop = p.clock.Timer(wait)
			} else {
				frame, stop = p.drawFrame()
			}
		}
		if p.fatal != nil {
			return p.fatal
		}
		select {
		case <-p.ctx.Done():
			return nil
		case msg := <-p.term.input:
			p.handle(msg)
		case <-p.term.winch:
			p.resize()
		case sig := <-p.term.stop:
			if p.term.stops(sig) {
				return nil
			}
		case msg := <-p.msgs:
			p.handle(msg)
		case <-frame:
			frame, stop = p.drawFrame()
		}
		p.drain()
		if p.stopped {
			return nil
		}
		if p.panicked != nil {
			panic(p.panicked)
		}
		if p.fatal != nil {
			return p.fatal
		}
	}
	p.draw()

	return nil
}

// drawFrame draws a frame and returns the timer for the next try when it
// failed to write: a failed frame is tried again a frame later, however
// long it took, so failing slow output cannot spin.
func (p *Program) drawFrame() (<-chan time.Time, func()) {
	p.draw()
	if p.dirty && p.fatal == nil {
		return p.clock.Timer(time.Second / FrameRate)
	}

	return nil, nil
}

// drain takes the input and results already waiting, so a burst (a
// paste, a wheel spin, a batch of events) costs one frame.
func (p *Program) drain() {
	for range 256 {
		// Nothing more runs once the program is ending: a second queued
		// Exec, say, after a stop signal ended the first.
		if p.quit || p.stopped || p.fatal != nil || p.panicked != nil || p.ctx.Err() != nil {
			return
		}
		select {
		case msg := <-p.term.input:
			p.handle(msg)
		case msg := <-p.msgs:
			p.handle(msg)
		default:
			return
		}
	}
}

// handle runs the loop's own messages and gives the rest to the model.
func (p *Program) handle(msg Msg) {
	// A resize can be ready alongside a key, including during drain.
	// Retire the displayed approval before the model sees the key.
	if _, key := msg.(KeyPressMsg); key {
		select {
		case <-p.term.winch:
			p.resize()
		default:
		}
	}
	switch msg := msg.(type) {
	case nil:
	case QuitMsg:
		p.quit = true
	case BatchMsg:
		for _, c := range msg {
			p.exec(c)
		}
	case multiMsg:
		for _, m := range msg {
			p.handle(m)
		}
	case modeReportMsg:
		p.term.onModeReport(msg, p.screen)
	case setClipboardMsg:
		_ = p.term.write(oscClipboard(string(msg)))
	case ImageMsg:
		p.putImage(msg)
	case dropImagesMsg:
		p.dropImages(msg)
	case execMsg:
		p.runExec(msg)
	case inputEndMsg:
		// After the keys read before it, which came first on the queue.
		p.fatal = fmt.Errorf("failed to read the terminal: %w", msg.err)
	case panicMsg:
		p.panicked = msg.String()
	default:
		p.update(msg)
	}
}

func (p *Program) update(msg Msg) {
	var cmd Cmd
	p.model, cmd = p.model.Update(msg)
	p.dirty = true
	p.exec(cmd)
}

// panicMsg is a command's panic and its stack, raised again on the loop so
// the terminal is restored before the program dies.
type panicMsg struct {
	value any
	stack []byte
}

func (m panicMsg) String() string {
	return fmt.Sprintf("%v [recovered in a command]\n\n%s", m.value, m.stack)
}

// exec runs a command in a goroutine of its own and sends its result to
// the loop.
func (p *Program) exec(cmd Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		var msg Msg
		func() {
			defer func() {
				if r := recover(); r != nil {
					msg = panicMsg{value: r, stack: debug.Stack()}
				}
			}()
			msg = cmd()
		}()
		if msg == nil {
			return
		}
		select {
		case p.msgs <- stampInput(msg):
		case <-p.done:
		}
	}()
}

func (p *Program) resize() {
	// SIGWINCH can coalesce a round trip to the original size. The
	// terminal may have lost cells even when the sampled grid matches.
	w, h := p.term.newSize()
	p.screen.Resize(w, h)
	p.update(WindowSizeMsg{Width: w, Height: h})
	p.regraph() // a new font size may keep the grid and change the cell
}

// runExec runs a program with the terminal released: the input stops, the
// terminal leaves the alt screen and its modes, and after the program it
// enters them again and the whole screen is drawn.
//
// The program's error goes to its callback; failing to release the
// terminal or take it back ends the loop, which then restores what it
// can.
func (p *Program) runExec(msg execMsg) {
	if p.invalidate != nil {
		p.invalidate()
		p.invalidate = nil
	}
	if err := p.term.release(p.restore()); err != nil {
		p.fatal = fmt.Errorf("failed to release the terminal: %w", err)

		return
	}
	// Keys typed before the program started are neither its nor, after
	// it, the TUI's.
	p.term.dropInput()
	msg.cmd.SetStdin(p.term.in)
	msg.cmd.SetStdout(p.term.out)
	msg.cmd.SetStderr(p.term.out)
	stopped, err := p.runReleased(msg.cmd)
	if p.panicked != nil {
		p.term.reset()

		return
	}
	if stopped {
		// The program's modes may be left on the terminal, so its first
		// ones are restored; Run then ends.
		p.stopped = true
		p.term.reset()

		return
	}
	if rerr := p.term.reacquire(p.ctx); rerr != nil {
		p.fatal = fmt.Errorf("failed to take the terminal back: %w", rerr)

		return
	}
	// The images went with the alt screen when it was released. If they
	// fail to write, the next frame sends them again, before its cells.
	p.replay = p.term.write(p.images.replay()) != nil
	// The terminal may have been resized while it was released, so its
	// size is read again and resize invalidates the screen.
	p.resize()
	p.mouse, p.title, p.cursorStyle, p.cursorColor = false, "", 0, ""
	if msg.fn != nil {
		p.update(msg.fn(err))
	} else {
		p.dirty = true
	}
}

// runReleased runs c on the released terminal. A stop signal (SIGTERM,
// SIGHUP; SIGINT is the program's ctrl+c) or the end of Run's context
// ends the context c gets through ExecContext, which kills it, and
// stopped is set; a program without one is not waited for then.
func (p *Program) runReleased(c ExecCommand) (bool, error) {
	stopped := false
	ctx, cancel := context.WithCancel(p.ctx)
	defer cancel()
	cc, killable := c.(ExecContext)
	if killable {
		cc.SetContext(ctx)
	}
	// A panic in the program comes back on done and is raised again on
	// the loop, so Run restores the terminal and its callers' deferred
	// calls run. A program not waited for after a stop (one without
	// ExecContext) is detached: its later panic is dropped, as Run has
	// ended.
	type result struct {
		err      error
		panicked any
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- result{panicked: panicMsg{value: r, stack: debug.Stack()}.String()}
			}
		}()
		done <- result{err: c.Run()}
	}()
	ended := p.ctx.Done()
	for {
		select {
		case res := <-done:
			if res.panicked != nil {
				p.panicked = res.panicked
			}
			// The context may have ended the program before this select
			// saw it end.
			return stopped || p.ctx.Err() != nil, res.err
		case sig := <-p.term.stop:
			if !p.term.stops(sig) {
				continue
			}
		case <-ended:
			ended = nil
		}
		stopped = true
		cancel()
		if !killable {
			return true, nil
		}
	}
}

// restore is what leaving the terminal resets beyond its modes: the
// title, and the cursor's style and colour, when the program set them.
func (p *Program) restore() string {
	var b strings.Builder
	if p.title != "" {
		b.WriteString(oscTitle(""))
	}
	if p.cursorStyle != 0 {
		b.WriteString("\x1b[0 q")
	}
	if p.cursorColor != "" {
		b.WriteString(cursorColor(""))
	}
	b.WriteString(p.images.deletes())

	return b.String()
}

// draw builds the view and writes what changed: the terminal's modes, its
// title, and the rows.
func (p *Program) draw() {
	p.dirty = false
	p.last = p.clock.Now()
	v := p.model.View()
	p.invalidate = v.OnDrawFailed
	var pre strings.Builder
	if p.replay {
		pre.WriteString(p.images.replay())
	}
	if p.resend {
		p.resend = false
		p.mouse, p.title, p.cursorStyle, p.cursorColor = !v.Mouse, "\x00", -1, "\x00"
		for id := range p.status {
			p.status[id] = "" // no report is empty: each is sent again
		}
	}
	if v.Mouse != p.mouse {
		p.mouse = v.Mouse
		pre.WriteString(mouseMode(v.Mouse))
	}
	if v.WindowTitle != p.title {
		p.title = v.WindowTitle
		pre.WriteString(oscTitle(v.WindowTitle))
	}
	status := p.status
	if p.opts.StatusApp != "" {
		status = p.writeStatus(&pre, v.Status)
	}
	if c := v.Cursor; c != nil {
		// The shape and colour stay while the cursor hides.
		if style := c.style(); style != p.cursorStyle {
			p.cursorStyle = style
			pre.WriteString("\x1b[" + strconv.Itoa(style) + " q")
		}
		if col := hexColor(c.Color); col != p.cursorColor {
			p.cursorColor = col
			pre.WriteString(cursorColor(col))
		}
	}
	frame := p.screen.frame(strings.Split(v.Content, "\n"), v.Cursor, v.Sixel)
	if pre.Len() == 0 && frame == nil {
		p.status = status
		if v.OnDraw != nil {
			v.OnDraw()
		}

		return
	}
	if err := p.term.writeFrame(pre.String(), frame); err != nil {
		// The terminal may show part of the frame: the next one draws it
		// all and sends the modes again; frames that keep failing end
		// the program.
		p.screen.Invalidate()
		if v.OnDrawFailed != nil {
			v.OnDrawFailed()
		}
		p.resend, p.dirty = true, true
		if p.writeFails++; p.writeFails >= maxWriteFails {
			p.fatal = err
		}

		p.status = mayHaveSent(p.status, status)

		return
	}
	p.writeFails, p.replay = 0, false
	p.status = status
	if v.OnDraw != nil {
		v.OnDraw()
	}
}

// maxWriteFails is how many frames in a row may fail to write before the
// program ends.
const maxWriteFails = 3

// clock is the loop's time: the frame budget and its one-shot timer.
type clock interface {
	Now() time.Time
	Since(t time.Time) time.Duration
	// Timer fires once after d; stop cancels it.
	Timer(d time.Duration) (<-chan time.Time, func())
}

type realClock struct{}

func (realClock) Now() time.Time                  { return time.Now() }
func (realClock) Since(t time.Time) time.Duration { return time.Since(t) }

func (realClock) Timer(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTimer(d)

	return t.C, func() { t.Stop() }
}
