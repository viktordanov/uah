package fakellm

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/coder/websocket"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

func TestLightCountsWithoutKeepingTheBody(t *testing.T) {
	s := Server{Light: true}
	text := strings.Repeat("line\n", 20000)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/responses", strings.NewReader(text))
	req.ContentLength = -1 // A chunked request has no length to trust.
	body, sent, status, err := s.readBody(req, &Arrival{})
	require.NoError(t, err)
	require.Zero(t, status)
	require.Equal(t, len(text), sent)
	require.Nil(t, body)

	req.Body = io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
	_, _, status, err = s.readBody(req, &Arrival{})
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.Equal(t, http.StatusBadRequest, status)
}

func TestLightComparesSameSizeBodies(t *testing.T) {
	s := New(t)
	s.Light, s.HashBodies = true, true
	for _, msg := range []string{"first", "other"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/responses", strings.NewReader(msg))
		require.NoError(t, err)
		req.ContentLength = -1
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusOK, resp.StatusCode)
	}
	a := s.Arrivals()
	require.Len(t, a, 2)
	require.Equal(t, a[0].Bytes, a[1].Bytes)
	require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte("first"))), a[0].BodySHA256)
	require.NotEqual(t, a[0].BodySHA256, a[1].BodySHA256)
}

func TestHashUsesCompressedHTTPBody(t *testing.T) {
	s := Server{Light: true, HashBodies: true}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	require.NoError(t, err)
	payload := []byte("compressed body")
	wire := enc.EncodeAll(payload, nil)
	require.NoError(t, enc.Close())
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/responses", bytes.NewReader(wire))
	req.Header.Set("Content-Encoding", "zstd")
	var a Arrival
	body, sent, status, err := s.readBody(req, &a)
	require.NoError(t, err)
	require.Zero(t, status)
	require.Equal(t, len(wire), sent)
	require.Equal(t, payload, body)
	require.Equal(t, fmt.Sprintf("%x", sha256.Sum256(wire)), a.BodySHA256)
}

func TestSocketHashesTheMessageBeforeExpandingInput(t *testing.T) {
	s := New(t)
	s.Light, s.WebSocket, s.HashBodies = true, true, true
	c, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(s.URL, "http")+"/responses", nil)
	require.NoError(t, err)
	defer c.CloseNow()
	for _, msg := range []string{
		`{"type":"response.create","input":[{"type":"message","role":"user","content":"first"}]}`,
		`{"type":"response.create","previous_response_id":"resp-1","input":[]}`,
	} {
		require.NoError(t, c.Write(t.Context(), websocket.MessageText, []byte(msg)))
		_, _, err = c.Read(t.Context())
		require.NoError(t, err)
		a := s.Arrivals()
		require.NotEmpty(t, a)
		require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte(msg))), a[len(a)-1].BodySHA256)
	}
}
