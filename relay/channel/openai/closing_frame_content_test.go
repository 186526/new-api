package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hangingUpFinalFrameWriter cancels the request context and refuses the write,
// the way a client that hangs up on that very frame looks to the helper: the
// context was live when the helper checked it and is done by the time the write
// fails. That is the race the classification of the frame has to survive.
type hangingUpFinalFrameWriter struct {
	gin.ResponseWriter
	cancel context.CancelFunc
}

func (w *hangingUpFinalFrameWriter) Write([]byte) (int, error) {
	w.cancel()
	return 0, io.ErrClosedPipe
}

func (w *hangingUpFinalFrameWriter) WriteString(string) (int, error) {
	w.cancel()
	return 0, io.ErrClosedPipe
}

// finalFrameCase drives HandleFinalResponse for a client that hangs up on the
// frame it writes, with the stream status published in the context the way
// StreamScannerHandler publishes it.
type finalFrameCase struct {
	info   *relaycommon.RelayInfo
	status *relaycommon.StreamStatus
	err    error
	ctx    *gin.Context
}

func newFinalFrameCase(t *testing.T, format types.RelayFormat, includeUsage bool, last string) *finalFrameCase {
	t.Helper()
	gin.SetMode(gin.TestMode)
	requestCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestCtx)
	c.Writer = &hangingUpFinalFrameWriter{ResponseWriter: c.Writer, cancel: cancel}

	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)
	info := &relaycommon.RelayInfo{
		RelayFormat:        format,
		StreamStatus:       status,
		ShouldIncludeUsage: includeUsage,
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	usage := &dto.Usage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2}

	err := HandleFinalResponse(c, info, last, "chatcmpl-test", 7, "gpt-test", "", usage, false)
	return &finalFrameCase{info: info, status: status, err: err, ctx: c}
}

// consumedLogStatus is the status the consume log publishes for this request.
func (k *finalFrameCase) consumedLogStatus() string {
	return consumedLogStatus(k.ctx, k.info)
}

// consumedLogStatus reads the status the consume log publishes for one request.
func consumedLogStatus(c *gin.Context, info *relaycommon.RelayInfo) string {
	entry := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"]
	if entry == nil {
		return "<none>"
	}
	return entry.(map[string]any)["status"].(string)
}

// TestClosingFramesCarryNoAnswerTextReadOk pins the frames the helper writes
// after the last upstream chunk and cannot name by event: the repair chunk, the
// final usage chunk and the Gemini candidate frame converted from a chunk with
// no text. Each one only ends an answer the client already read, so a departure
// that refuses it is not this relay's failure: the request stays charged, and
// the consume log, the request policy and the health sample read the departure
// the way the bank does.
func TestClosingFramesCarryNoAnswerTextReadOk(t *testing.T) {
	for _, tc := range []struct {
		name   string
		format types.RelayFormat
		usage  bool
		last   string
	}{
		{"repair chunk", types.RelayFormatOpenAI, false, ""},
		{"final usage chunk", types.RelayFormatOpenAI, true, ""},
		{"gemini candidate without text", types.RelayFormatGemini, false,
			`{"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newFinalFrameCase(t, tc.format, tc.usage, tc.last)

			require.NoError(t, k.err, "the frame only closed an answer the client already read")
			assert.False(t, k.status.HandlingFailed(),
				"a departure the frame's own shape caused is not this relay's failure")
			assert.False(t, k.status.IncompleteEnd(),
				"the stream is a settled answer, not a cut")
			assert.Equal(t, "ok", k.consumedLogStatus(),
				"the log reads the departure the way the bank does")
			assert.Equal(t, perfmetrics.OutcomeIgnored,
				perfmetrics.ClassifyRelayOutcome(k.ctx.Request.Context(), k.info, nil),
				"a departure the client caused is neither a failure nor a success sample")
		})
	}
}

// TestGeminiCandidateFrameThatCarriesTextRefundsAndReadsError is the other side
// of the same rule. A Gemini candidate can carry the answer's last text in the
// same frame as its finishReason, so refusing it loses text the client never
// read: the request is refunded and the refusal is recorded, which keeps the
// log and the bank on the same side of the loss.
func TestGeminiCandidateFrameThatCarriesTextRefundsAndReadsError(t *testing.T) {
	last := `{"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"the last words"},"finish_reason":"stop"}]}`

	k := newFinalFrameCase(t, types.RelayFormatGemini, false, last)

	require.Error(t, k.err, "the refused frame carried text the client never read")
	assert.True(t, k.status.HandlingFailed())
	assert.False(t, k.status.Complete(), "the answer was cut at its last text")
	assert.Equal(t, "error", k.consumedLogStatus())
}

// openAIToolCallChunk is the chunk a provider writes when the call is the whole
// answer: the tool call and the finish_reason share one frame.
func openAIToolCallChunk() string {
	return openAIEvent(`{"id":"chunk-1","object":"chat.completion.chunk","model":"deepseek-v4.1-flash-dedicated","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":"tool_calls"}]}`)
}

// refuseCallWriter delivers every frame until one carries the tool call, then
// cancels the request context and refuses that write, the way a client that
// hangs up mid-frame looks to the helper: the context was live when the frame
// was rendered and is done by the time the write fails.
type refuseCallWriter struct {
	gin.ResponseWriter
	cancel  context.CancelFunc
	payload string
}

func (w *refuseCallWriter) Write(p []byte) (int, error) {
	return w.write(p)
}

func (w *refuseCallWriter) WriteString(s string) (int, error) {
	return w.write([]byte(s))
}

func (w *refuseCallWriter) write(p []byte) (int, error) {
	if strings.Contains(string(p), w.payload) {
		w.cancel()
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(p)
}

// TestOaiStreamHandlerRefundsAToolCallFrameTheClientLeftFor is the chat lane's
// side of the same rule. A tool call is the answer, not a detail of the closing
// frame, so a client that hangs up on the chunk carrying it never read what it
// asked for: the request is refunded, the refusal is recorded, and the consume
// log reads the cut.
func TestOaiStreamHandlerRefundsAToolCallFrameTheClientLeftFor(t *testing.T) {
	stream := openAITextChunk("looking that up") + openAIToolCallChunk() + openAIEvent("[DONE]")

	_, info, apiErr, _ := newTerminalDeliveryCase(t, stream, func(w gin.ResponseWriter, cancel context.CancelFunc) gin.ResponseWriter {
		return &refuseCallWriter{ResponseWriter: w, cancel: cancel, payload: `"finish_reason":"tool_calls"`}
	})

	require.NotNil(t, apiErr, "the refused frame carried the call the client never read")
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
	assert.True(t, info.StreamStatus.HandlingFailed(),
		"the refused frame was the answer, so the departure is this relay's loss")
	assert.False(t, info.StreamStatus.Complete(), "the answer was cut at the call")
}

// newCompletionsStreamCase runs OaiStreamHandler for the legacy
// /v1/completions lane, whose chunks state the answer in choices[].text and
// carry no delta.
func newCompletionsStreamCase(t *testing.T, stream string, writer func(gin.ResponseWriter, context.CancelFunc) gin.ResponseWriter) (*httptest.ResponseRecorder, *gin.Context, *relaycommon.RelayInfo, *types.NewAPIError) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	requestCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/completions", nil).WithContext(requestCtx)
	c.Writer = writer(c.Writer, cancel)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI,
		RelayMode:   relayconstant.RelayModeCompletions,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "deepseek-v4.1-flash-dedicated"},
	}
	info.SetEstimatePromptTokens(10)
	_, apiErr := OaiStreamHandler(c, info, resp)
	return recorder, c, info, apiErr
}

// TestOaiStreamHandlerRefundsACompletionsTextFrameTheClientLeftFor covers the
// legacy /v1/completions lane. Its chunks state the answer in choices[].text
// and carry no delta, and the last chunk of that lane holds the final words in
// the same frame as its finish_reason. A client that hangs up on that frame
// never read those words, so the refusal is this relay's loss: the request is
// refunded and the consume log reads the cut.
func TestOaiStreamHandlerRefundsACompletionsTextFrameTheClientLeftFor(t *testing.T) {
	stream := openAIEvent(`{"id":"cmpl-1","object":"text_completion","model":"deepseek-v4.1-flash-dedicated","choices":[{"index":0,"text":"the answer the client read"}]}`) +
		openAIEvent(`{"id":"cmpl-1","object":"text_completion","model":"deepseek-v4.1-flash-dedicated","choices":[{"index":0,"text":"last words","finish_reason":"stop"}]}`) +
		openAIEvent("[DONE]")

	_, c, info, apiErr := newCompletionsStreamCase(t, stream, func(w gin.ResponseWriter, cancel context.CancelFunc) gin.ResponseWriter {
		return &refuseCallWriter{ResponseWriter: w, cancel: cancel, payload: `"text":"last words"`}
	})

	require.NotNil(t, apiErr, "the refused frame carried the last words the client never read")
	assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
	assert.True(t, info.StreamStatus.HandlingFailed(),
		"the refused frame was answer content, so the departure is this relay's loss")
	assert.False(t, info.StreamStatus.Complete(), "the answer was cut at its last words")
	assert.Equal(t, "error", consumedLogStatus(c, info))
}

// TestGeminiFunctionCallClosingFrameRefundsAndReadsError drives the conversion
// the OpenAI-to-Gemini lane runs: the chat chunk above is converted into a
// candidate that holds the accumulated functionCall in the same parts list as
// the STOP that concludes the answer. The refused frame therefore carries
// output the client never read, and the request is refunded.
func TestGeminiFunctionCallClosingFrameRefundsAndReadsError(t *testing.T) {
	last := `{"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":"tool_calls"}]}`

	k := newFinalFrameCase(t, types.RelayFormatGemini, false, last)

	require.Error(t, k.err, "the refused frame carried the call the client never read")
	assert.True(t, k.status.HandlingFailed())
	assert.False(t, k.status.Complete(), "the answer was cut at the call")
	assert.Equal(t, "error", k.consumedLogStatus())
}
