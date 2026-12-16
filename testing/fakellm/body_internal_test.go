package fakellm

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"
)

func TestLightCountsWithoutKeepingTheBody(t *testing.T) {
	s := Server{Light: true}
	text := strings.Repeat("line\n", 20000)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/responses", strings.NewReader(text))
	req.ContentLength = -1 // A chunked request has no length to trust.
	body, sent, status, err := s.readBody(req)
	require.NoError(t, err)
	require.Zero(t, status)
	require.Equal(t, len(text), sent)
	require.Nil(t, body)

	req.Body = io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
	_, _, status, err = s.readBody(req)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.Equal(t, http.StatusBadRequest, status)
}
