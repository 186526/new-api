package claude

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newClaudeStrictStreamContext runs one of the two Claude stream handlers on an
// Anthropic event stream a 200 upstream answered with. The chat handler writes
// in the format the client asked for; the bridge writes OpenAI Responses events
// for the same upstream stream.
func newClaudeStrictStreamContext(t *testing.T, format types.RelayFormat, stream string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo) {
	t.Helper()
	recorder, info, _ := runClaudeStrictStream(t, format, stream)
	return recorder, info
}

// runClaudeStrictStream is newClaudeStrictStreamContext with the error the
// handler returned: a nil error is what the controller needs to write no error
// event of its own.
func runClaudeStrictStream(t *testing.T, format types.RelayFormat, stream string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *types.NewAPIError) {
	t.Helper()
	recorder, info, _, apiErr := runClaudeStrictStreamWithUsage(t, format, stream)
	return recorder, info, apiErr
}

// runClaudeStrictStreamWithUsage is runClaudeStrictStream with the usage the
// handler returned, which is what the request settles with.
func runClaudeStrictStreamWithUsage(t *testing.T, format types.RelayFormat, stream string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *dto.Usage, *types.NewAPIError) {
	t.Helper()
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: format,
		IsStream:    true,
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"},
	}
	info.SetEstimatePromptTokens(10)
	var usage *dto.Usage
	var apiErr *types.NewAPIError
	if format == types.RelayFormatOpenAIResponses {
		usage, apiErr = ClaudeResponsesStreamHandler(c, resp, info)
	} else {
		usage, apiErr = ClaudeStreamHandler(c, resp, info)
	}
	return recorder, info, usage, apiErr
}

// TestClaudeStreamHandlerStrictTerminalOutcomes covers the Anthropic adaptor
// under the strict requirement. message_stop is its typed terminal, so a stream
// that ends on [DONE] alone was cut short; an error event is the upstream's own
// terminal and is not reported as missing.
func TestClaudeStreamHandlerStrictTerminalOutcomes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	complete := claudeTextChunk("hello") + claudeEvent("message_stop", `{"type":"message_stop"}`) + claudeEvent("done", "[DONE]")
	truncated := claudeTextChunk("hello") + claudeEvent("done", "[DONE]")
	errored := claudeTextChunk("hello") + claudeErrorEvent("api_error", "boom")

	for _, tc := range []struct {
		name         string
		stream       string
		wantMissing  bool
		wantComplete bool
		wantFailed   bool
		wantOutcome  perfmetrics.Outcome
	}{
		{name: "message stop", stream: complete, wantComplete: true, wantOutcome: perfmetrics.OutcomeSuccess},
		{name: "truncated after content with done", stream: truncated, wantMissing: true, wantOutcome: perfmetrics.OutcomeFailure},
		{name: "error event", stream: errored, wantFailed: true, wantOutcome: perfmetrics.OutcomeFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder, info := newClaudeStrictStreamContext(t, types.RelayFormatClaude, tc.stream)

			require.NotNil(t, info.StreamStatus)
			assert.Equal(t, tc.wantMissing, info.StreamStatus.MissingTerminal())
			assert.Equal(t, tc.wantComplete, info.StreamStatus.Complete())
			assert.Equal(t, tc.wantFailed, info.StreamStatus.ResponseFailed())
			assert.Equal(t, tc.wantOutcome, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
			assert.Contains(t, recorder.Body.String(), "event: ")
		})
	}
}

// TestClaudeResponsesBridgeStrictTerminalOutcomes covers the Claude→Responses
// bridge. Its typed terminal is response.completed, which the bridge emits when
// the upstream sends message_stop; a stream cut before that point is closed by
// the bridge itself with response.failed, and an upstream error event is closed
// the same way. Both are terminals the client read, and both stay failures.
func TestClaudeResponsesBridgeStrictTerminalOutcomes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	complete := claudeTextChunk("hello") + claudeEvent("message_stop", `{"type":"message_stop"}`) + claudeEvent("done", "[DONE]")
	truncated := claudeTextChunk("hello") + claudeEvent("done", "[DONE]")
	errored := claudeTextChunk("hello") + claudeErrorEvent("api_error", "boom")

	for _, tc := range []struct {
		name           string
		stream         string
		wantComplete   bool
		wantFailed     bool
		wantIncomplete bool
		wantOutcome    perfmetrics.Outcome
		wantBody       string
	}{
		{
			name: "message stop becomes response completed", stream: complete,
			wantComplete: true, wantOutcome: perfmetrics.OutcomeSuccess, wantBody: "event: response.completed",
		},
		{
			// The bridge closes the stream the upstream left open, so the
			// client reads response.failed instead of a bare end of body.
			name: "truncated after content with done", stream: truncated,
			wantFailed: true, wantIncomplete: true,
			wantOutcome: perfmetrics.OutcomeFailure, wantBody: "event: response.failed",
		},
		{
			// The bridge answers the upstream's own error event with
			// response.failed, so the strict stream ended on a terminal the
			// client read and is not also reported as missing one.
			name: "error event becomes response failed", stream: errored,
			wantFailed: true, wantIncomplete: true,
			wantOutcome: perfmetrics.OutcomeFailure, wantBody: "event: response.failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder, info := newClaudeStrictStreamContext(t, types.RelayFormatOpenAIResponses, tc.stream)

			require.NotNil(t, info.StreamStatus)
			assert.False(t, info.StreamStatus.MissingTerminal(),
				"every stream here ends on a terminal the client read")
			assert.Equal(t, tc.wantComplete, info.StreamStatus.Complete())
			assert.Equal(t, tc.wantFailed, info.StreamStatus.ResponseFailed())
			assert.Equal(t, tc.wantIncomplete, info.StreamStatus.IncompleteEnd())
			assert.Equal(t, tc.wantOutcome, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
			if tc.wantBody != "" {
				assert.Contains(t, recorder.Body.String(), tc.wantBody)
			}
		})
	}
}

// TestClaudeStreamHandlerRefusalIsNotMissingItsTerminal covers the image
// ceiling refusal the handler translates after the headers. The translated
// error is the terminal the upstream announced in place of the rest of the
// stream, so the strict stream is not reported as cut short; the 400 it
// carries is the business rejection the performance metrics ignore instead of
// counting as a channel failure.
func TestClaudeStreamHandlerRefusalIsNotMissingItsTerminal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	claudeImageCeilingRefusal(t)
	stream := claudeTextChunk("before-the-ceiling") + claudeErrorEvent("invalid_request_error", claudeImageCeilingMessage)

	_, info := newClaudeStrictStreamContext(t, types.RelayFormatClaude, stream)

	require.NotNil(t, info.StreamStatus)
	assert.False(t, info.StreamStatus.MissingTerminal(), "the refusal is the end of the stream")
	assert.True(t, info.StreamStatus.ResponseFailed(), "the refusal is still the upstream's failure")
	assert.Equal(t, perfmetrics.OutcomeIgnored, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
}

// TestClaudeStreamHandlerDeliveredTerminalSurvivesACorruptFrame covers the
// answer the client already read followed by an unreadable event. The terminal
// gate has to run before the fault is recorded: the stream ends on the frame
// that ends the answer, so the corrupt one neither fails it nor refunds it, and
// the handler returns no error because the controller would write that error as
// a second event after the answer. The frame that ends the answer is
// message_stop for the Claude client and the chunk carrying the stop reason for
// the two formats converted from it.
func TestClaudeStreamHandlerDeliveredTerminalSurvivesACorruptFrame(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI, types.RelayFormatGemini} {
		t.Run(string(format), func(t *testing.T) {
			stream := claudeStreamPrefix() + claudeTextChunk("hello") + claudeStreamFooter("end_turn") +
				claudeEvent("content_block_delta", `{"type":`)

			recorder, info, apiErr := runClaudeStrictStream(t, format, stream)

			require.NotNil(t, info.StreamStatus)
			assert.True(t, info.StreamStatus.DeliveredTerminal(), "the client read the frame that ended the answer")
			assert.False(t, info.StreamStatus.IncompleteEnd(), "a corrupt frame after the answer does not un-deliver it")
			assert.True(t, info.StreamStatus.Complete())
			assert.Equal(t, perfmetrics.OutcomeSuccess, perfmetrics.ClassifyRelayOutcome(context.Background(), info, apiErr))
			assert.Nil(t, apiErr, "the controller writes no error event after the delivered answer")
			assert.Contains(t, recorder.Body.String(), "hello", "the answer reached the client")
		})
	}
}
