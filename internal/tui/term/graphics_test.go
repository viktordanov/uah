package term

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The terminals that draw kitty's Unicode placeholders are told from their
// environment, as Codex tells them; never inside a multiplexer, and never
// below true colour, since the colour is the image's ID.
func TestPlaceholdersFor(t *testing.T) {
	cases := []struct {
		name    string
		env     []string
		profile colorprofile.Profile
		want    bool
	}{
		{"kitty", []string{"TERM=xterm-kitty", "KITTY_WINDOW_ID=1"}, colorprofile.TrueColor, true},
		{"kitty over ssh", []string{"TERM=xterm-kitty"}, colorprofile.TrueColor, true},
		{"ghostty", []string{"TERM=xterm-ghostty", "TERM_PROGRAM=ghostty"}, colorprofile.TrueColor, true},
		{"ghostty by program", []string{"TERM=xterm-256color", "TERM_PROGRAM=ghostty"}, colorprofile.TrueColor, true},
		{"iTerm2 3.6", []string{"TERM=xterm-256color", "TERM_PROGRAM=iTerm.app", "TERM_PROGRAM_VERSION=3.6.9"}, colorprofile.TrueColor, true},
		{"iTerm2 3.10", []string{"TERM_PROGRAM=iTerm.app", "TERM_PROGRAM_VERSION=3.10.0"}, colorprofile.TrueColor, true},
		{"iTerm2 4", []string{"TERM_PROGRAM=iTerm.app", "TERM_PROGRAM_VERSION=4.0.0beta1"}, colorprofile.TrueColor, true},
		{"iTerm2 3.5", []string{"TERM_PROGRAM=iTerm.app", "TERM_PROGRAM_VERSION=3.5.14"}, colorprofile.TrueColor, false},
		{"iTerm2 without a version", []string{"TERM_PROGRAM=iTerm.app"}, colorprofile.TrueColor, false},
		{"iTerm2 over ssh", []string{"TERM=xterm-256color", "LC_TERMINAL=iTerm2", "LC_TERMINAL_VERSION=3.6.2"}, colorprofile.TrueColor, true},
		{"iTerm2 3.5 over ssh", []string{"LC_TERMINAL=iTerm2", "LC_TERMINAL_VERSION=3.5.0"}, colorprofile.TrueColor, false},
		{"tmux in kitty", []string{"TERM=tmux-256color", "TMUX=/tmp/tmux,1,0", "KITTY_WINDOW_ID=1"}, colorprofile.TrueColor, false},
		{"tmux in iTerm2", []string{"TERM_PROGRAM=tmux", "LC_TERMINAL=iTerm2", "LC_TERMINAL_VERSION=3.6.9"}, colorprofile.TrueColor, false},
		{"screen in ghostty", []string{"TERM=screen-256color", "STY=1.pts", "TERM_PROGRAM=ghostty"}, colorprofile.TrueColor, false},
		{"zellij in kitty", []string{"TERM=xterm-kitty", "ZELLIJ=0"}, colorprofile.TrueColor, false},
		{"kitty at 256 colours", []string{"TERM=xterm-kitty"}, colorprofile.ANSI256, false},
		{"kitty without colour", []string{"TERM=xterm-kitty", "NO_COLOR=1"}, colorprofile.Ascii, false},
		{"vscode started from kitty", []string{"TERM=xterm-256color", "TERM_PROGRAM=vscode", "KITTY_WINDOW_ID=1"}, colorprofile.TrueColor, false},
		{"WezTerm", []string{"TERM=xterm-256color", "TERM_PROGRAM=WezTerm"}, colorprofile.TrueColor, false},
		{"Apple Terminal", []string{"TERM=xterm-256color", "TERM_PROGRAM=Apple_Terminal"}, colorprofile.TrueColor, false},
		{"xterm", []string{"TERM=xterm-256color"}, colorprofile.TrueColor, false},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, placeholdersFor(c.env, c.profile), c.name)
	}
}

// withGraphics runs the harness on a terminal that draws images, with
// cells 10x20 pixels.
func withGraphics(o *Options) { o.graphics = &GraphicsMsg{CellWidth: 10, CellHeight: 20} }

const testSeq = "\x1b_Ga=T,f=100,i=7,U=1,c=2,r=1,q=2;AAAA\x1b\\"

// The model hears that the terminal draws images after the window's size;
// an image goes to the terminal between frames, then the model gets its
// message; leaving the terminal deletes it.
func TestLoopSendsImagesAndDeletesThemOnLeave(t *testing.T) {
	h := startHarnessWith(t, counter{}, withGraphics)
	h.waitFor("the first frame", func() bool { return h.log.viewCount() == 1 })
	log := h.log.all()
	size, graphics := index(log, "update term.WindowSizeMsg"), index(log, "update term.GraphicsMsg")
	require.GreaterOrEqual(t, graphics, 0, "the model hears of images: %v", log)
	assert.Less(t, size, graphics, "after the size")

	h.p.Send(PutImage(7, testSeq, countMsg{}))
	h.waitFor("the message after it", func() bool { return contains(h.log.all(), "update term.countMsg") })
	out := h.out.String()
	assert.Contains(t, out, testSeq)
	assert.NotContains(t, out, "count 1", "sent before the frame that shows it")

	require.NoError(t, h.stop())
	out = h.out.String()
	del := strings.LastIndex(out, "\x1b_Ga=d,d=I,i=7,q=2\x1b\\")
	require.Positive(t, del, "deleted on leave")
	assert.Less(t, del, strings.LastIndex(out, altScreenOff), "before the alt screen goes")
}

// A terminal without images gets no image, and no word of graphics; the
// model still gets its message.
func TestLoopSendsNoImageToATerminalWithout(t *testing.T) {
	h := startHarness(t, counter{})
	h.waitFor("the first frame", func() bool { return h.log.viewCount() == 1 })
	h.p.Send(PutImage(7, testSeq, countMsg{}))
	h.waitFor("the message", func() bool { return contains(h.log.all(), "update term.countMsg") })
	require.NoError(t, h.stop())
	assert.NotContains(t, h.out.String(), "\x1b_G")
	assert.False(t, contains(h.log.all(), "update term.GraphicsMsg"))
}

// The images go with the alt screen when an editor runs, and come back
// after it, before the redraw that shows them.
func TestLoopSendsImagesAgainAfterExec(t *testing.T) {
	h := startHarnessWith(t, counter{}, withGraphics)
	h.waitFor("the first frame", func() bool { return h.log.viewCount() == 1 })
	h.p.Send(PutImage(7, testSeq, nil))
	h.p.Send(PutImage(9, strings.ReplaceAll(testSeq, "i=7", "i=9"), nil))
	h.p.Send(PutImage(7, strings.ReplaceAll(testSeq, "c=2", "c=3"), countMsg{})) // sent again, resized
	h.waitFor("the images", func() bool { return contains(h.log.all(), "update term.countMsg") })
	h.settle()
	run := &fakeEditor{}
	h.p.Send(cmdMsg{cmd: Exec(run, func(err error) Msg { return editedMsg{err} })})
	h.waitFor("the callback", func() bool { return contains(h.log.all(), "update term.editedMsg") })
	h.clock.advance(time.Second)
	h.waitFor("the redraw", func() bool { return h.log.viewCount() >= 2 })
	h.settle()
	out := h.out.String()
	ran := strings.Index(out, "editor ran")
	require.Positive(t, ran)
	before, after := out[:ran], out[ran:]
	assert.Contains(t, before, "\x1b_Ga=d,d=I,i=7,q=2\x1b\\\x1b_Ga=d,d=I,i=9,q=2\x1b\\", "deleted before the editor")
	resent := strings.ReplaceAll(testSeq, "c=2", "c=3") + strings.ReplaceAll(testSeq, "i=7", "i=9")
	at := strings.Index(after, resent)
	require.Positive(t, at, "each image's last sequence, again: %q", after)
	assert.Less(t, at, strings.Index(after, "\x1b[2J"), "before the redraw")
	require.NoError(t, h.stop())
}

// imageFails is an output whose next write of an image fails, once armed.
type imageFails struct {
	output
	armed atomic.Bool
}

func (f *imageFails) Write(b []byte) (int, error) {
	if strings.Contains(string(b), "\x1b_Ga=T") && f.armed.CompareAndSwap(true, false) {
		return 0, errBroken
	}

	return f.output.Write(b)
}

// editorThen is an editor that runs then after it writes.
type editorThen struct {
	fakeEditor
	then func()
}

func (e *editorThen) Run() error {
	err := e.fakeEditor.Run()
	e.then()

	return err
}

// Images that fail to come back after Exec are sent with the next frame,
// before its cells.
func TestLoopSendsImagesWithTheFrameWhenTheyFailAfterExec(t *testing.T) {
	out := &imageFails{}
	h := startHarnessWith(t, counter{}, func(o *Options) { withGraphics(o); o.Out = out })
	h.waitFor("the first frame", func() bool { return h.log.viewCount() == 1 })
	h.p.Send(PutImage(7, testSeq, countMsg{}))
	h.waitFor("the image", func() bool { return contains(h.log.all(), "update term.countMsg") })
	h.settle()
	h.p.Send(cmdMsg{cmd: Exec(&editorThen{then: func() { out.armed.Store(true) }}, func(err error) Msg { return editedMsg{err} })})
	h.waitFor("the callback", func() bool { return contains(h.log.all(), "update term.editedMsg") })
	h.clock.advance(time.Second)
	h.waitFor("the redraw", func() bool { return h.log.viewCount() >= 2 })
	h.settle()
	require.False(t, out.armed.Load(), "the replay failed")
	after := out.String()[strings.Index(out.String(), "editor ran"):]
	at := strings.Index(after, testSeq)
	require.Positive(t, at, "sent with the frame: %q", after)
	assert.Less(t, at, strings.Index(after, "\x1b[2J"), "before the frame's cells")
	require.NoError(t, h.stop())
}

// Images the model drops are deleted at once, and neither sent again
// after Exec nor deleted again on leave; an ID never sent is not deleted.
func TestLoopDropsImages(t *testing.T) {
	h := startHarnessWith(t, counter{}, withGraphics)
	h.waitFor("the first frame", func() bool { return h.log.viewCount() == 1 })
	h.p.Send(PutImage(7, testSeq, nil))
	h.p.Send(PutImage(9, strings.ReplaceAll(testSeq, "i=7", "i=9"), nil))
	h.p.Send(DropImages(7, 8))
	h.p.Send(countMsg{})
	h.waitFor("the drop", func() bool { return contains(h.log.all(), "update term.countMsg") })
	out := h.out.String()
	assert.Contains(t, out, "\x1b_Ga=d,d=I,i=7,q=2\x1b\\")
	assert.NotContains(t, out, "i=8", "never sent")

	h.settle()
	h.p.Send(cmdMsg{cmd: Exec(&fakeEditor{}, func(err error) Msg { return editedMsg{err} })})
	h.waitFor("the callback", func() bool { return contains(h.log.all(), "update term.editedMsg") })
	require.NoError(t, h.stop())
	out = h.out.String()
	after := out[strings.Index(out, "editor ran"):]
	assert.NotContains(t, after, testSeq, "7 is not sent again")
	assert.Contains(t, after, strings.ReplaceAll(testSeq, "i=7", "i=9"))
	assert.Equal(t, 1, strings.Count(out, "\x1b_Ga=d,d=I,i=7,"), "deleted once")
}

type imageFailedMsg struct{}

// An image whose write fails is not kept, and the model hears of it, so
// it can be sent again; the next one goes out as usual.
func TestLoopReportsAFailedImageWrite(t *testing.T) {
	out := &failing{}
	h := startHarnessWith(t, counter{}, func(o *Options) { withGraphics(o); o.Out = out })
	h.waitFor("the first frame", func() bool { return h.log.viewCount() == 1 })
	failed := func(error) Msg { return imageFailedMsg{} }
	out.fail.Store(true)
	h.p.Send(PutImageOr(7, testSeq, countMsg{}, failed))
	h.waitFor("the failure", func() bool { return contains(h.log.all(), "update term.imageFailedMsg") })
	assert.False(t, contains(h.log.all(), "update term.countMsg"))

	out.fail.Store(false)
	h.p.Send(PutImageOr(9, strings.ReplaceAll(testSeq, "i=7", "i=9"), countMsg{}, failed))
	h.waitFor("the next image", func() bool { return contains(h.log.all(), "update term.countMsg") })
	require.NoError(t, h.stop())
	assert.NotContains(t, out.String(), "i=7,q=2", "7 was not kept, so it is not deleted")
	assert.Contains(t, out.String(), "\x1b_Ga=d,d=I,i=9,q=2\x1b\\")
}

// PutImage without a failure message still hands the model Then when the
// write fails, and does not keep the image.
func TestLoopKeepsNoImageThatFailedToWrite(t *testing.T) {
	out := &failing{}
	h := startHarnessWith(t, counter{}, func(o *Options) { withGraphics(o); o.Out = out })
	h.waitFor("the first frame", func() bool { return h.log.viewCount() == 1 })
	out.fail.Store(true)
	h.p.Send(PutImage(7, testSeq, countMsg{}))
	h.waitFor("then", func() bool { return contains(h.log.all(), "update term.countMsg") })
	out.fail.Store(false)
	require.NoError(t, h.stop())
	assert.NotContains(t, out.String(), "i=7,q=2", "not kept, so not deleted")
}

func TestVersionAtLeast(t *testing.T) {
	for v, want := range map[string]bool{
		"3.6": true, "3.6.0": true, "3.6.9": true, "3.7beta2": true, "3.10.1": true, "4": true,
		"3.5.99": false, "3": false, "2.9": false, "": false, "x.6": false, "3.x": false,
	} {
		assert.Equal(t, want, versionAtLeast(v, 3, 6), v)
	}
}

func index(log []string, s string) int {
	for i, l := range log {
		if l == s {
			return i
		}
	}

	return -1
}
