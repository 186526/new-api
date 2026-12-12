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

// TestClaudeErrorEventIsAStrictProtocolTerminal covers an Anthropic error event
// on a stream whose protocol terminal was declared before it started. The error
// event is the upstream's own end of the stream, so a strict stream that ended
// on one is not reported as missing its terminal; the outcome is still a
// failure, which is what the performance metrics read.
func TestClaudeErrorEventIsAStrictProtocolTerminal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	body := claudeTextChunk("before-the-error") + claudeErrorEvent("api_error", "Overloaded")
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
	}
	claudeInfo := &ClaudeResponseInfo{}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if err := HandleStreamResponseData(c, info, claudeInfo, data, resp); err != nil {
			sr.Stop(err)
		}
	}, helper.WithProtocolTerminalRequired())

	require.NotNil(t, info.StreamStatus)
	assert.False(t, info.StreamStatus.MissingTerminal(),
		"the error event is the protocol terminal, so nothing is missing")
	assert.True(t, info.StreamStatus.ResponseFailed(),
		"the stream still failed, which is what the metrics read")
	assert.False(t, info.StreamStatus.Complete())
}
