package term

import (
	"context"
	"io"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A reader blocked on a full queue returns once stop is closed and its
// input ends, so quitting with keys queued does not hang.
func TestReadInputStopsWithAFullQueue(t *testing.T) {
	pr, pw := io.Pipe()
	out := make(chan Msg) // never read
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- readInput(context.Background(), pr, "xterm", out, stop) }()
	go func() { _, _ = pw.Write([]byte(strings.Repeat("a", 400))) }()
	time.Sleep(50 * time.Millisecond)
	close(stop)
	_ = pw.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("readInput did not return after stop")
	}
}

// A stalled frame fills the terminal queue. The final key was already in
// the same read as the first, even if the decoder has not delivered it.
func TestReadInputTimestampsBeforeBackpressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		out := make(chan Msg, 64)
		stop := make(chan struct{})
		defer close(stop)
		done := make(chan error, 1)
		burst := strings.Repeat("x", 4095) + "y"
		next := strings.Repeat("s", 4096*8)
		input := strings.NewReader(burst + next)
		go func() { done <- readInput(t.Context(), input, "xterm", out, stop) }()
		synctest.Wait()
		require.Len(t, out, cap(out))
		assert.Positive(t, input.Len(), "a stalled frame must apply backpressure")
		time.Sleep(time.Second)
		draw := time.Now()
		time.Sleep(time.Second)
		var last KeyPressMsg
		for range burst {
			last = (<-out).(KeyPressMsg) //nolint:forcetypeassert // keys only
		}
		require.Equal(t, "y", last.String())
		assert.False(t, last.ReceivedAt.IsZero())
		assert.True(t, last.ReceivedAt.Before(draw), "queued y must not approve the new frame")
		for range next {
			<-out
		}
		require.NoError(t, <-done)
	})
}

func TestReadInputSeparateReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		out := make(chan Msg, 3)
		stop := make(chan struct{})
		defer close(stop)
		done := make(chan error, 1)
		go func() { done <- readInput(t.Context(), pr, "xterm", out, stop) }()
		first := time.Now()
		_, err := io.WriteString(pw, "xxx")
		require.NoError(t, err)
		synctest.Wait()
		time.Sleep(time.Second)
		second := time.Now()
		_, err = io.WriteString(pw, "y")
		require.NoError(t, err)
		synctest.Wait()
		time.Sleep(time.Second)
		require.NoError(t, pw.Close())
		for _, want := range []time.Time{first, first, first, second} {
			key := (<-out).(KeyPressMsg) //nolint:forcetypeassert // keys only
			assert.Equal(t, want, key.ReceivedAt)
		}
		require.NoError(t, <-done)
	})
}

// Ultraviolet can defer a short escape sequence and everything following
// it until its timeout, even across a second read and a prompt redraw.
func TestReadInputDeferredEscape(t *testing.T) {
	t.Run("short interval", func(t *testing.T) { deferredEscape(t, "", 10*time.Millisecond) })
	t.Run("stalled output", func(t *testing.T) { deferredEscape(t, strings.Repeat("a", 256), time.Second) })
	t.Run("timeout boundary after drain", func(t *testing.T) { deferredEscape(t, strings.Repeat("a", 256), 0) })
}

func deferredEscape(t *testing.T, prefix string, delay time.Duration) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		out := make(chan Msg, 64)
		stop := make(chan struct{})
		defer close(stop)
		done := make(chan error, 1)
		go func() { done <- readInput(t.Context(), pr, "xterm", out, stop) }()
		_, err := io.WriteString(pw, prefix+"\x1bby")
		require.NoError(t, err)
		synctest.Wait()
		time.Sleep(10 * time.Millisecond)
		draw := time.Now()
		if delay == 0 {
			for range prefix {
				<-out
			}
			prefix = ""
			synctest.Wait()
			delay = 50 * time.Millisecond
		}
		time.Sleep(delay)
		_, err = io.WriteString(pw, "x")
		require.NoError(t, err)
		for range prefix {
			<-out
		}
		synctest.Wait()
		time.Sleep(time.Second)
		_, err = io.WriteString(pw, "s")
		require.NoError(t, err)
		require.NoError(t, pw.Close())
		require.NoError(t, <-done)
		close(out)
		keys := make(map[string]KeyPressMsg)
		for msg := range out {
			key := msg.(KeyPressMsg) //nolint:forcetypeassert // keys only
			keys[key.String()] = key
		}
		require.Contains(t, keys, "y")
		assert.True(t, keys["y"].Ambiguous, "deferred input must never authorize a prompt")
		assert.False(t, keys["s"].Ambiguous)
		assert.True(t, keys["s"].ReceivedAt.After(draw), "new input after the timeout should work")
	})
}

func TestReadInputStandaloneKeys(t *testing.T) {
	for _, tc := range []struct {
		input, key string
		ambiguous  bool
	}{
		{"y", "y", false},
		{"\x1b[121u", "y", false},
		{"\x1b[6~", "pgdown", false},
		{"xy", "y", true},
		{"yy", "y", true},
	} {
		out := make(chan Msg, 8)
		require.NoError(t, readInput(t.Context(), strings.NewReader(tc.input), "xterm", out, make(chan struct{})))
		close(out)
		found := false
		for msg := range out {
			key := msg.(KeyPressMsg) //nolint:forcetypeassert // keys only
			if key.String() == tc.key {
				found = true
				assert.Equal(t, tc.ambiguous, key.Ambiguous, "%q", tc.input)
			}
		}
		assert.True(t, found, "%q", tc.input)
	}
}

// The keys decoded before the input ends are delivered.
func TestReadInputDeliversTheLastKeys(t *testing.T) {
	out := make(chan Msg, 16)
	err := readInput(context.Background(), strings.NewReader("abc"), "xterm", out, make(chan struct{}))
	require.NoError(t, err)
	var got []string
	for len(out) > 0 {
		key := (<-out).(KeyPressMsg) //nolint:forcetypeassert // keys only
		require.False(t, key.ReceivedAt.IsZero())
		got = append(got, key.String())
	}
	assert.Equal(t, []string{"a", "b", "c"}, got)
}

// A terminal's input that ends without a signal ends the program: it is
// reported, where a headless program's input may end.
func TestInputEndReportedOnATerminal(t *testing.T) {
	for _, tty := range []bool{true, false} {
		pr, pw := io.Pipe()
		tm := &terminal{in: pr, tty: tty, eofEnds: tty, input: make(chan Msg, 64)}
		require.NoError(t, tm.startInput(context.Background()))
		_ = pw.Close()
		<-tm.readDone
		select {
		case msg := <-tm.input:
			assert.True(t, tty, "headless input ending is no error")
			assert.ErrorIs(t, msg.(inputEndMsg).err, errTerminalGone) //nolint:forcetypeassert // the only message
		default:
			assert.False(t, tty, "a terminal's input ending is reported")
		}
	}
}

// A SIGINT stops the program only while it has the terminal and not just
// after a program it ran there, where ctrl+c sent it; other signals always
// stop it.
func TestStopSignals(t *testing.T) {
	tm := &terminal{entered: true}
	assert.True(t, tm.stops(syscall.SIGINT))
	tm.released = time.Now()
	assert.False(t, tm.stops(syscall.SIGINT), "just after the editor")
	assert.True(t, tm.stops(syscall.SIGTERM))
	tm.released = time.Now().Add(-2 * interruptGrace)
	assert.True(t, tm.stops(syscall.SIGINT))
	tm.entered = false
	assert.False(t, tm.stops(syscall.SIGINT), "while the editor runs")
	assert.True(t, tm.stops(syscall.SIGHUP))
}

func TestDropInput(t *testing.T) {
	tm := &terminal{input: make(chan Msg, 4)}
	tm.input <- KeyPressMsg{Code: KeyEnter}
	tm.input <- KeyPressMsg{Code: 'a'}
	tm.dropInput()
	assert.Empty(t, tm.input)
}
