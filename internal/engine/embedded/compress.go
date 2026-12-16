package embedded

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/zstd"
)

// zstdTransport sends each request body compressed with zstd at level 3,
// as Codex does for the ChatGPT backend (http-client/src/request.rs,
// core/src/client.rs responses_request_compression). A long session's
// request is megabytes of JSON; requests of four real sessions (1 to 4 MB)
// came out 1.4 to 2.6 times smaller, at 150 to 300 MB/s on an M4 Max
// (BenchmarkZstd), since their images and encrypted reasoning, a quarter
// to four fifths of the bytes, are compressed already.
//
// A backend that answers 415 to a compressed body, or 400 where the same
// body uncompressed is not, cannot read it: the attempt is sent again
// uncompressed, and no later request of the process is compressed.
type zstdTransport struct{ base http.RoundTripper }

// zstdOff is set once a backend could not read a compressed body.
var zstdOff atomic.Bool

// A stream encoder owns one request at a time. Return it without the
// destination so a large body does not stay live for the next turn.
var bodyEncoders = sync.Pool{New: func() any {
	// Limit the history window. Most requests are short, and even a cold
	// multi-megabyte encode should not allocate an 8 MiB dictionary twice.
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault),
		zstd.WithWindowSize(2<<20), zstd.WithLowerEncoderMem(true), zstd.WithEncoderConcurrency(1))
	if err != nil {
		panic(err) // the options are constant
	}

	return enc
}}

// Compress directly from the adapter's replayable reader. Only the
// compressed bytes have to be contiguous for the outgoing request.
func compressBody(body io.Reader, length int64) ([]byte, error) {
	var out bytes.Buffer
	if length > 0 {
		out.Grow(int(min(length/2, 4<<20)))
	}
	enc := bodyEncoders.Get().(*zstd.Encoder) //nolint:forcetypeassert // the pool holds only encoders
	enc.ResetContentSize(&out, length)
	_, err := enc.ReadFrom(body)
	if closeErr := enc.Close(); err == nil {
		err = closeErr
	}
	enc.Reset(nil)
	bodyEncoders.Put(enc)
	if err != nil {
		return nil, fmt.Errorf("failed to compress the request body: %w", err)
	}

	return out.Bytes(), nil
}

func (t zstdTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if zstdOff.Load() || req.Body == nil || req.Body == http.NoBody || req.GetBody == nil || req.Header.Get("Content-Encoding") != "" {
		return t.base.RoundTrip(req)
	}
	compressed, err := compressBody(req.Body, req.ContentLength)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.Header.Set("Content-Encoding", "zstd")
	clone.Body, clone.ContentLength = io.NopCloser(bytes.NewReader(compressed)), int64(len(compressed))
	clone.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(compressed)), nil }
	c, _ := req.Context().Value(callKey{}).(*modelCall)
	c.sent(int64(len(compressed)))
	resp, err := t.base.RoundTrip(clone)
	if err != nil || resp.StatusCode != http.StatusUnsupportedMediaType && resp.StatusCode != http.StatusBadRequest {
		return resp, err // a transport returns its base's errors unchanged
	}
	// Only a foreground call may retry in plaintext or change the
	// process-wide compression policy.
	if preparingSummary(req.Context()) {
		return resp, nil
	}
	discard(resp)
	plain := req.Clone(req.Context())
	plain.Body, err = req.GetBody()
	if err != nil {
		return nil, fmt.Errorf("reopen uncompressed request: %w", err)
	}
	c.sent(plain.ContentLength)
	retry, err := t.base.RoundTrip(plain)
	if resp.StatusCode == http.StatusUnsupportedMediaType || err == nil && retry.StatusCode != resp.StatusCode {
		if zstdOff.CompareAndSwap(false, true) {
			c.note(compressionOff{Diag: "request_compression_off", At: time.Now(), Status: resp.StatusCode})
		}
	}

	return retry, err
}

// compressionOff is the diagnostics line written when a backend could not
// read a compressed body.
type compressionOff struct {
	Diag   string    `json:"diag"`
	At     time.Time `json:"at"`
	Status int       `json:"status"`
}

func discard(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
}

// sent records the bytes the attempt puts on the wire for its body.
func (c *modelCall) sent(n int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.a.SentBytes = n
}

// note writes a diagnostics line of its own.
func (c *modelCall) note(v any) {
	if c == nil || c.diag == nil {
		return
	}
	if line, err := json.Marshal(v); err == nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		_, _ = c.diag.Write(append(line, '\n'))
	}
}
