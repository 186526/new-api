package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusedWriteBody counts the bytes the scanner took from the upstream.
type refusedWriteBody struct {
	reader io.Reader
	read   int
}

func (b *refusedWriteBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.read += n
	return n, err
}

func (b *refusedWriteBody) Close() error { return nil }

// TestStreamHandlerStopsAtTheFirstRefusedWrite is the acceptance case at the
// scanner level: a writer that refuses every byte, a dataHandler written the way
// the Claude adaptor writes it (return the write error, stop the stream on it),
// and three upstream frames. The frame the client could not receive must be the
// last one the handler is called for, instead of every frame being handled and
// the stream ending as a success.
//
// The bytes the scanner read are not the measure here: it reads on its own
// goroutine and hands frames through a buffered channel, so three frames are all
// taken from the upstream before the handler runs. The bound on the upstream is
// checked on a long stream by TestClaudeStreamHandlerStopsWhenTheClientIsGone.
func TestStreamHandlerStopsAtTheFirstRefusedWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	body := claudeTextChunk("one") + claudeTextChunk("two") + claudeTextChunk("three")
	upstream := &refusedWriteBody{reader: strings.NewReader(body)}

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
	claudeInfo := &ClaudeResponseInfo{}
	handlerCalls := 0
	stopped := false

	var handlerErr *types.NewAPIError
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		handlerCalls++
		handlerErr = HandleStreamResponseData(c, info, claudeInfo, data, resp)
		if handlerErr != nil {
			sr.Stop(handlerErr)
			stopped = sr.IsStopped()
		}
	})

	require.NotNil(t, handlerErr, "a refused write must not end as a delivered frame")
	assert.True(t, stopped, "the handler stops the stream on the frame it could not write")
	assert.Equal(t, 1, handlerCalls, "no later frame is handled after the stop")
	assert.True(t, info.StreamStatus.HandlingFailed())
	assert.Equal(t, relaycommon.StreamCancelSourceWriteError, info.StreamStatus.Observation().CancelSource)
}
