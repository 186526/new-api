package claude

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// responsesFailedFrame is the Responses protocol failure terminal, which is the
// frame the Claude bridge writes when it closes a stream the upstream left open.
const responsesFailedFrame = "event: response.failed"

// TestClaudeResponsesBridgeClosesATruncatedStream pins the answer a Claude
// stream cut before message_stop gets. The bridge writes response.failed into
// the still-open stream and returns the upstream's usage with no error, so the
// request settles instead of being refunded; the status keeps the failure, so
// the consume log, the request policy and the health sample count it.
func TestClaudeResponsesBridgeClosesATruncatedStream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stream := claudeTextChunk("hello") + claudeEvent("done", "[DONE]")

	recorder, info := newClaudeStrictStreamContext(t, types.RelayFormatOpenAIResponses, stream)

	require.NotNil(t, info.StreamStatus)
	body := recorder.Body.String()
	assert.Contains(t, body, responsesFailedFrame, "the client is told the answer stopped early: %q", body)
	assert.Contains(t, body, claudeTruncatedStreamMessage)
	assert.NotContains(t, body, "event: response.completed",
		"a stream the upstream never completed is not reported as complete")

	assert.True(t, info.StreamStatus.ResponseFailed())
	assert.False(t, info.StreamStatus.DeliveredTerminal(), "a failed stream was not a delivered answer")
	assert.True(t, info.StreamStatus.IncompleteEnd(), "the truncated stream still counts as a failure")
	assert.Equal(t, perfmetrics.OutcomeFailure, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
}

// TestClaudeResponsesBridgeSettlesATruncatedStreamForWhatItProduced pins the
// usage a truncated stream settles with. The bridge closes the stream itself,
// so it also has to complete the usage it returns: the tokens its start event
// carried are the numbers the upstream printed before it sent any answer, and a
// stream that never sent one carries zeros. Either way a zero settles as a
// refund of the whole reservation.
func TestClaudeResponsesBridgeSettlesATruncatedStreamForWhatItProduced(t *testing.T) {
	gin.SetMode(gin.TestMode)

	answer := strings.Repeat("the mirrored answer continues ", 100)
	withStartUsage := claudeEvent("message_start",
		`{"type":"message_start","message":{"id":"msg-test","model":"claude-test","usage":{"input_tokens":10,"output_tokens":1}}}`) +
		claudeTextChunk(answer) + claudeEvent("done", "[DONE]")
	contentOnly := claudeTextChunk(answer) + claudeEvent("done", "[DONE]")

	for _, tc := range []struct {
		name                string
		stream              string
		wantCompletionAbove int
	}{
		{
			name: "start event reports one output token", stream: withStartUsage,
			wantCompletionAbove: 1,
		},
		{
			name: "content without any start usage", stream: contentOnly,
			wantCompletionAbove: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, info, usage, apiErr := runClaudeStrictStreamWithUsage(t, types.RelayFormatOpenAIResponses, tc.stream)

			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			require.NotNil(t, info.StreamStatus)
			assert.True(t, info.StreamStatus.ResponseFailed(), "the stream is still closed as a failure")
			assert.Greater(t, usage.CompletionTokens, tc.wantCompletionAbove,
				"the answer the client read is priced, not the start event's counter")
			assert.Equal(t, usage.PromptTokens+usage.CompletionTokens, usage.TotalTokens)
			assert.Positive(t, usage.PromptTokens, "the prompt estimate is kept")
		})
	}
}

// TestClaudeResponsesBridgeSettlesAnErrorEventForWhatItProduced covers the other
// closure of this lane: an upstream error event, which already writes
// response.failed inside the scan and returns before the final response runs.
// The usage is completed only when the stream produced an answer, because a
// stream the upstream refused before any output must settle at zero rather than
// at the prompt estimate.
func TestClaudeResponsesBridgeSettlesAnErrorEventForWhatItProduced(t *testing.T) {
	gin.SetMode(gin.TestMode)

	answer := strings.Repeat("the mirrored answer continues ", 100)
	errorOnly := claudeErrorEvent("api_error", "boom")
	startUsageThenError := claudeEvent("message_start",
		`{"type":"message_start","message":{"id":"msg-test","model":"claude-test","usage":{"input_tokens":10,"output_tokens":1}}}`) +
		claudeErrorEvent("api_error", "boom")
	withStartUsage := claudeEvent("message_start",
		`{"type":"message_start","message":{"id":"msg-test","model":"claude-test","usage":{"input_tokens":10,"output_tokens":1}}}`) +
		claudeTextChunk(answer) + claudeErrorEvent("api_error", "boom")
	contentOnly := claudeTextChunk(answer) + claudeErrorEvent("api_error", "boom")

	for _, tc := range []struct {
		name                string
		stream              string
		wantCompletionAbove int
		wantNothingCharged  bool
	}{
		{
			name: "error event only", stream: errorOnly,
			wantNothingCharged: true,
		},
		{
			name: "start usage then error", stream: startUsageThenError,
			wantNothingCharged: true,
		},
		{
			name: "start event reports one output token", stream: withStartUsage,
			wantCompletionAbove: 1,
		},
		{
			name: "content without any start usage", stream: contentOnly,
			wantCompletionAbove: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder, info, usage, apiErr := runClaudeStrictStreamWithUsage(t, types.RelayFormatOpenAIResponses, tc.stream)

			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			require.NotNil(t, info.StreamStatus)
			assert.Contains(t, recorder.Body.String(), responsesFailedFrame, "the client is told the answer stopped early")
			assert.True(t, info.StreamStatus.ResponseFailed())
			if tc.wantNothingCharged {
				assert.Zero(t, usage.TotalTokens,
					"a request the upstream refused before any answer is not charged the prompt estimate")
				return
			}
			assert.Greater(t, usage.CompletionTokens, tc.wantCompletionAbove,
				"the answer the client read is priced, not the start event's counter")
			assert.Equal(t, usage.PromptTokens+usage.CompletionTokens, usage.TotalTokens)
			assert.Positive(t, usage.PromptTokens, "the prompt estimate is kept")
		})
	}
}

// TestClaudeResponsesBridgeTruncationPredicateExcludesADepartedClient pins the
// one shape a truncation is not closed for: the client is gone, so no frame can
// reach it.
func TestClaudeResponsesBridgeTruncationPredicateExcludesADepartedClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

	// The scanner records client_gone only from this same cancelled context, so
	// the predicate reads the context alone.
	status := relaycommon.NewStreamStatus()
	status.RequireProtocolTerminal()
	status.SetEndReason(relaycommon.StreamEndReasonClientGone, ctx.Err())

	assert.True(t, status.MissingTerminal())
	assert.False(t, claudeResponsesStreamTruncated(c, status))
}

// TestClaudeResponsesBridgeDoesNotWriteAfterAWriteFailure pins that a stream
// whose writes already failed closes no further frame: the frame would fail the
// same way and cannot reach the client.
func TestClaudeResponsesBridgeTruncationPredicateExcludesRecordedWriteFailures(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	writeFailed := relaycommon.NewStreamStatus()
	writeFailed.RequireProtocolTerminal()
	writeFailed.SetEndReason(relaycommon.StreamEndReasonHandlerStop, nil)
	writeFailed.SetCancelSource(relaycommon.StreamCancelSourceWriteError)

	assert.True(t, writeFailed.MissingTerminal())
	assert.False(t, claudeResponsesStreamTruncated(c, writeFailed))

	// The same stream shape without the recorded write failure is exactly the
	// truncation the bridge closes.
	intact := relaycommon.NewStreamStatus()
	intact.RequireProtocolTerminal()
	intact.SetEndReason(relaycommon.StreamEndReasonHandlerStop, nil)

	assert.True(t, intact.MissingTerminal())
	assert.True(t, claudeResponsesStreamTruncated(c, intact))
}
