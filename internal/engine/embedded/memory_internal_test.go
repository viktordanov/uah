package embedded

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestRuns_FreeAfterTheLastRun: the free heap goes back once no run is
// left, a delay after the last one ends, and not while another runs.
func TestRuns_FreeAfterTheLastRun(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		const delay = 20 * time.Millisecond
		var freed atomic.Int64
		r := &runs{free: func() { freed.Add(1) }, delay: delay}

		r.started()
		r.started()
		r.ended()
		time.Sleep(3 * delay)
		synctest.Wait()
		assert.Equal(t, int64(0), freed.Load(), "a run is still going")

		r.ended()
		time.Sleep(delay - 1)
		synctest.Wait()
		assert.Equal(t, int64(0), freed.Load(), "not before the delay")
		time.Sleep(1)
		synctest.Wait()
		assert.Equal(t, int64(1), freed.Load())

		r.started()
		r.ended()
		r.started() // before the delay: this run's end frees instead
		time.Sleep(3 * delay)
		synctest.Wait()
		assert.Equal(t, int64(1), freed.Load(), "not while a run is going")
		r.ended()
		time.Sleep(delay)
		synctest.Wait()
		assert.Equal(t, int64(2), freed.Load())
	})
}

// TestRuns_Off: an engine without ReturnMemory never frees.
func TestRuns_Off(t *testing.T) {
	t.Parallel()

	r := &runs{}
	r.started()
	r.ended()
	assert.Nil(t, r.timer)
}
