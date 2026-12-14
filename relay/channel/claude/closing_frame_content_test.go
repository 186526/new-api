package claude

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusingContentWriter delivers every frame until one carries the payload the
// test named, then cancels the request context and refuses that write. A client
// that hangs up on a frame looks like this to the helper: the context was live
// when the frame was rendered and is done by the time the write fails.
type refusingContentWriter struct {
	gin.ResponseWriter
	cancel  context.CancelFunc
	payload string
	matched bool
}

func (w *refusingContentWriter) Write(p []byte) (int, error) { return w.write(p) }

func (w *refusingContentWriter) WriteString(s string) (int, error) { return w.write([]byte(s)) }

func (w *refusingContentWriter) write(p []byte) (int, error) {
	if strings.Contains(string(p), w.payload) {
		w.matched = true
		w.cancel()
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(p)
}

// claudeStreamWithAPendingToolCall is a stream whose only answer is a tool call:
// the block opens, its input arrives and the block closes, and the upstream ends
// without naming a stop reason. The conversion therefore has to write the call
// in its finalize frame, in the same candidate as the STOP that concludes the
// answer.
func claudeStreamWithAPendingToolCall() string {
	return claudeStreamPrefix() +
		claudeEvent("content_block_start",
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"read_file","input":{}}}`) +
		claudeEvent("content_block_delta",
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a\"}"}}`) +
		claudeEvent("content_block_stop", `{"type":"content_block_stop","index":0}`)
}

// newClaudeGeminiFinalizeCase runs ClaudeStreamHandler for a Gemini client with
// the writer the test supplies.
func newClaudeGeminiFinalizeCase(t *testing.T, stream string, writer func(gin.ResponseWriter, context.CancelFunc) gin.ResponseWriter) (*httptest.ResponseRecorder, *gin.Context, *relaycommon.RelayInfo, *types.NewAPIError) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
	c.Writer = writer(c.Writer, cancel)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatGemini,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
	}
	info.SetEstimatePromptTokens(10)
	_, apiErr := ClaudeStreamHandler(c, resp, info)
	return recorder, c, info, apiErr
}

// claudeConsumeLogStatus is the status the consume log publishes for this
// request, read the way the log's generator reads it.
func claudeConsumeLogStatus(c *gin.Context, info *relaycommon.RelayInfo) string {
	entry := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"]
	if entry == nil {
		return "<none>"
	}
	return entry.(map[string]any)["status"].(string)
}

// TestClaudeGeminiFinalizeFrameThatCarriesAToolCallRefunds is the Claude lane's
// side of the rule the OpenAI lane pins in
// TestGeminiFunctionCallClosingFrameRefundsAndReadsError: the frame a Gemini
// client reads after a tool call closes without a stop reason holds the call
// itself in the same candidate as its STOP. A client that hangs up on it never
// read the call it asked for, so the request is refunded and the stream reads
// as a failure rather than a settled answer.
func TestClaudeGeminiFinalizeFrameThatCarriesAToolCallRefunds(t *testing.T) {
	var writer *refusingContentWriter
	recorder, c, info, apiErr := newClaudeGeminiFinalizeCase(t, claudeStreamWithAPendingToolCall(),
		func(w gin.ResponseWriter, cancel context.CancelFunc) gin.ResponseWriter {
			writer = &refusingContentWriter{ResponseWriter: w, cancel: cancel, payload: `"functionCall"`}
			return writer
		})
	require.NotNil(t, writer)
	require.True(t, writer.matched, "the refusal fired on the frame carrying the call")

	require.NotNil(t, apiErr, "the refused frame carried the call the client never read")
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
	assert.True(t, info.StreamStatus.HandlingFailed(),
		"the refused frame was the answer, so the departure is this relay's loss")
	assert.False(t, info.StreamStatus.Complete(), "the answer was cut at the call")
	assert.Zero(t, recorder.Body.Len(), "the tool-call frame never reached the client")
	assert.False(t, info.StreamStatus.DeliveredTerminal(),
		"nothing ending the answer was delivered")
	assert.Equal(t, "error", claudeConsumeLogStatus(c, info),
		"the log reads the cut the way the bank does")
}
