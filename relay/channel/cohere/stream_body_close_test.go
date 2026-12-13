package cohere

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingBody reports how often the upstream body was closed, so a test can
// assert the idle connection was released instead of held.
type countingBody struct {
	io.Reader
	mu     sync.Mutex
	closes int
}

func (b *countingBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closes++
	return nil
}

func (b *countingBody) closeCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closes
}

// refusingWriter answers every write with io.ErrClosedPipe and never reports
// the client gone, so only the write error can stop the stream.
type refusingWriter struct {
	*httptest.ResponseRecorder
}

func (*refusingWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (*refusingWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (*refusingWriter) WriteHeaderNow()                 {}
func (w *refusingWriter) Status() int                   { return w.ResponseRecorder.Code }
func (w *refusingWriter) Size() int                     { return w.ResponseRecorder.Body.Len() }
func (w *refusingWriter) Written() bool                 { return w.ResponseRecorder.Code != 0 }
func (*refusingWriter) Flush()                          {}
func (*refusingWriter) CloseNotify() <-chan bool        { return make(chan bool) }
func (*refusingWriter) Pusher() http.Pusher             { return nil }
func (*refusingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijacking is not supported")
}

// A client that left before the first frame makes streamWriteError report no
// error, so the conditional close that used to follow the loop never ran and
// the upstream body stayed open. The defer covers both exits.
func TestCohereStreamHandlerClosesTheUpstreamBodyOnEveryExit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name     string
		canceled bool
		wantErr  bool
	}{
		{name: "canceled request", canceled: true, wantErr: false},
		{name: "live request", canceled: false, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			if tc.canceled {
				cancel()
			}

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
			c.Writer = &refusingWriter{ResponseRecorder: recorder}

			body := &countingBody{Reader: strings.NewReader(`{"text":"hi","is_finished":false}` + "\n")}
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: body}

			_, apiErr := cohereStreamHandler(c, newCohereRelayInfo(), resp)

			assert.Equal(t, 1, body.closeCount(), "the upstream body is released on every exit")
			assert.Empty(t, recorder.Body.String(), "no frame reaches a writer that refuses every write")
			if tc.wantErr {
				require.NotNil(t, apiErr, "a write error in a live request is reported")
				assert.True(t, types.IsSkipRetryError(apiErr), "bytes already sent cannot be retried")
			} else {
				assert.Nil(t, apiErr, "a client that left settles as a delivered request")
			}
		})
	}
}
