package claude

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errClientGone = errors.New("client connection is gone")

// goneClientWriter refuses every write the way a disconnected client does. It
// still flushes, so a helper that only checked the flush error would report the
// frame as sent.
type goneClientWriter struct {
	gin.ResponseWriter
}

func (w *goneClientWriter) Write([]byte) (int, error) {
	return 0, errClientGone
}

func (w *goneClientWriter) WriteString(string) (int, error) {
	return 0, errClientGone
}

// countingStreamBody counts the bytes the scanner took from the upstream, so a
// test can tell whether a stopped stream left the rest of it unread.
type countingStreamBody struct {
	reader io.Reader
	read   atomic.Int64
}

func (b *countingStreamBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.read.Add(int64(n))
	return n, err
}

func (b *countingStreamBody) Close() error { return nil }

// TestClaudeStreamHandlerStopsWhenTheClientIsGone is the acceptance case of the
// Claude adaptor write path. The connection is gone, so the first frame it fails
// to write must stop the stream: the handler returns the failure to the
// controller and the rest of the upstream stays unread.
func TestClaudeStreamHandlerStopsWhenTheClientIsGone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	var stream strings.Builder
	for range 400 {
		stream.WriteString(claudeTextChunk(strings.Repeat("x", 300)))
	}
	upstream := &countingStreamBody{reader: strings.NewReader(stream.String())}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Writer = &goneClientWriter{ResponseWriter: c.Writer}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       upstream,
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
	}
	info.SetEstimatePromptTokens(10)

	_, apiErr := ClaudeStreamHandler(c, resp, info)

	require.NotNil(t, apiErr, "a refused write must reach the controller instead of ending as a success")
	assert.Less(t, upstream.read.Load(), int64(stream.Len())/2,
		"the upstream stops being read once the client is gone")
	require.NotNil(t, info.StreamStatus)
	assert.True(t, info.StreamStatus.HandlingFailed())
	assert.Equal(t, relaycommon.StreamCancelSourceWriteError, info.StreamStatus.Observation().CancelSource)
}
