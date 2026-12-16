package embedded

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"testing"
)

// Measure body preparation only. Network and server costs are covered by
// the local provider and resume benchmarks. Hide bytes.Reader.WriteTo so the
// input behaves like the multi-part reader from the Responses adapter.
func BenchmarkProviderBody(b *testing.B) {
	for _, size := range []int{64 << 10, 4 << 20} {
		body := madeUpBody(size)
		for _, mode := range []string{"zstd", "guardian", "compact"} {
			b.Run(fmt.Sprintf("%s/%dKiB", mode, size>>10), func(b *testing.B) {
				req, err := http.NewRequestWithContext(b.Context(), http.MethodPost, "http://localhost/responses", nil)
				if err != nil {
					b.Fatal(err)
				}
				req.ContentLength = int64(len(body))
				req.GetBody = func() (io.ReadCloser, error) {
					return io.NopCloser(struct{ io.Reader }{bytes.NewReader(body)}), nil
				}
				call := &modelCall{kind: kindTurn, guardianMarkers: mode == "guardian"}
				if mode == "compact" {
					call.remote = &remoteCall{}
				}
				var sink bodyCounter
				transport := zstdTransport{base: &sink}
				b.SetBytes(int64(len(body)))
				b.ReportAllocs()
				for b.Loop() {
					req.Body, _ = req.GetBody()
					if mode == "zstd" {
						resp, err := transport.RoundTrip(req)
						if err != nil {
							b.Fatal(err)
						}
						_ = resp.Body.Close()

						continue
					}
					changed, err := call.rewriteBody(req)
					if err != nil {
						b.Fatal(err)
					}
					sink.size = changed.ContentLength
					_ = changed.Body.Close()
				}
				b.ReportMetric(float64(sink.size), "wire-B/op")
			})
		}
	}
}

type bodyCounter struct{ size int64 }

func (c *bodyCounter) RoundTrip(req *http.Request) (*http.Response, error) {
	n, err := io.Copy(io.Discard, req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	c.size = n

	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
}
