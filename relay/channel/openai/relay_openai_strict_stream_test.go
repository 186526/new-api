package openai

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newOpenAIStrictStreamContext governs one strict-stream case the way the
// retry loop hands the handler a response: a 200 event stream, the format the
// client asked for and the relay state of one attempt.
func newOpenAIStrictStreamContext(t *testing.T, stream string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *types.NewAPIError) {
	t.Helper()
	recorder, info, apiErr, _ := runOpenAIStrictStream(t, stream)
	return recorder, info, apiErr
}

// runOpenAIStrictStream is newOpenAIStrictStreamContext with the gin context
// the consume log is built from.
func runOpenAIStrictStream(t *testing.T, stream string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *types.NewAPIError, *gin.Context) {
	t.Helper()
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI,
		IsStream:    true,
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	info.SetEstimatePromptTokens(10)
	_, apiErr := OaiStreamHandler(c, info, resp)
	return recorder, info, apiErr, c
}

// TestOaiStreamHandlerDeclaresTheLooseTerminalOnAnEmptyStream pins the
// declaration the chat lane makes. The scanner creates the status it fills in,
// so the declaration is read back from that instance: a chat stream expects the
// upstream to end it, and a bare EOF is what the classifier reads as the cut.
// The stricter protocol requirement stays off, because reporting [DONE]-only
// streams as cut short is the regression this lane must not have.
func TestOaiStreamHandlerDeclaresTheLooseTerminalOnAnEmptyStream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	_, info, _ := newOpenAIStrictStreamContext(t, "")

	require.NotNil(t, info.StreamStatus)
	outcome := info.StreamStatus.OutcomeSnapshot()
	assert.True(t, outcome.ExpectsTerminal, "an empty chat stream still expects the upstream to end it")
	assert.False(t, outcome.TerminalRequired, "chat has no typed terminal, so no protocol terminal is required")
	assert.False(t, info.StreamStatus.MissingTerminal(), "missing_terminal is the protocol-terminal field and does not apply here")
	assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason())
	assert.Equal(t, perfmetrics.OutcomeFailure, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
}

// TestOaiStreamHandlerChatTerminalOutcomes covers the ends an OpenAI Chat
// stream can have. Chat has no typed terminal: a finish_reason frame marks the
// stream completed, and [DONE] is the upstream saying it is over even without
// one, so the relay closes such a stream with the synthetic finish_reason
// chunk. A bare EOF is the upstream saying nothing, which the expectation
// declared above reads as the cut.
func TestOaiStreamHandlerChatTerminalOutcomes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name                string
		stream              string
		wantEndReason       relaycommon.StreamEndReason
		skipEndReason       bool
		wantFailed          bool
		wantOutcome         perfmetrics.Outcome
		wantAPIErr          bool
		wantTermInBody      string
		wantSyntheticStopIn bool
	}{
		{
			name: "finish reason and done",
			stream: openAITextChunk("hello") +
				openAIEvent(`{"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`) +
				openAIEvent("[DONE]"),
			wantEndReason:  relaycommon.StreamEndReasonDone,
			wantOutcome:    perfmetrics.OutcomeSuccess,
			wantTermInBody: `"finish_reason":"stop"`,
		},
		{
			name:                "done only",
			stream:              openAITextChunk("hello") + openAIEvent("[DONE]"),
			wantEndReason:       relaycommon.StreamEndReasonDone,
			wantOutcome:         perfmetrics.OutcomeSuccess,
			wantSyntheticStopIn: true,
		},
		{
			name:                "bare eof after content",
			stream:              openAITextChunk("hello"),
			wantEndReason:       relaycommon.StreamEndReasonEOF,
			wantOutcome:         perfmetrics.OutcomeFailure,
			wantSyntheticStopIn: true,
		},
		{
			// The scanner goroutine can record EOF before the handler's stop is
			// recorded, so the end reason is not pinned here; the failure is.
			name: "upstream error frame",
			stream: openAITextChunk("hello") +
				openAIErrorEvent("the upstream failed", "server_error"),
			skipEndReason: true,
			wantFailed:    true,
			wantOutcome:   perfmetrics.OutcomeFailure,
			wantAPIErr:    true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder, info, apiErr := newOpenAIStrictStreamContext(t, tc.stream)

			require.NotNil(t, info.StreamStatus)
			outcome := info.StreamStatus.OutcomeSnapshot()
			assert.False(t, outcome.TerminalRequired, "the chat lane declares the loose expectation only")
			assert.True(t, outcome.ExpectsTerminal)
			assert.False(t, info.StreamStatus.MissingTerminal())
			if !tc.skipEndReason {
				assert.Equal(t, tc.wantEndReason, info.StreamStatus.EndReason())
			}
			assert.Equal(t, tc.wantFailed, info.StreamStatus.ResponseFailed())
			assert.Equal(t, tc.wantOutcome, perfmetrics.ClassifyRelayOutcome(context.Background(), info, apiErr))
			if tc.wantTermInBody != "" {
				assert.Contains(t, recorder.Body.String(), tc.wantTermInBody)
			}
			if tc.wantSyntheticStopIn {
				assert.Contains(t, recorder.Body.String(), `"finish_reason":"stop"`,
					"the relay closes the stream the upstream left open")
				assert.Contains(t, recorder.Body.String(), "[DONE]")
			}
			assert.Equal(t, tc.wantAPIErr, apiErr != nil)
		})
	}
}

// TestOaiStreamHandlerRefusalIsLoggedAsItsError covers the image ceiling
// refusal the handler returns to the controller after the headers. The frame
// that carried it stopped the scanner, so the status the scanner recorded is
// the error the client received: the consume log prints it as a failed
// response with the error counted, and the 400 the refusal carries is the
// business rejection the performance metrics ignore.
func TestOaiStreamHandlerRefusalIsLoggedAsItsError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	openAIImageCeilingRefusal(t)
	stream := openAITextChunk("before-the-ceiling") + openAIErrorEvent(openAIImageCeilingMessage, "bad_request")

	_, info, apiErr, c := runOpenAIStrictStream(t, stream)

	require.NotNil(t, apiErr, "the refusal reaches the controller")
	require.NotNil(t, info.StreamStatus)
	assert.False(t, info.StreamStatus.MissingTerminal(), "the refused event is the end of the stream")
	assert.Equal(t, perfmetrics.OutcomeIgnored, perfmetrics.ClassifyRelayOutcome(context.Background(), info, apiErr))

	other := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 1, 1)
	streamInfo, ok := other.Snapshot()["stream_status"].(map[string]any)
	require.True(t, ok, "the consume log carries the stream status")
	assert.Equal(t, "error", streamInfo["status"])
	assert.Equal(t, "failed", streamInfo["response_status"], "the frame that stopped the scanner is the failure the log reports")
	errorCount, ok := streamInfo["error_count"].(int)
	require.True(t, ok, "the refusal is counted as an error")
	assert.Greater(t, errorCount, 0)
}

// TestOaiStreamHandlerChatLogAgreesWithTheClassifier drives the chat ends
// through the real handler and through GenerateTextOtherInfo, the function the
// consume log is built with. The log's stream_status.status, the recorded
// request policy decision and the performance sample must all read one stream
// the same way: a bare EOF is an error, a [DONE]-only end is not, and the
// policy's "stream_not_successful" stop appears exactly where the sample
// failed.
func TestOaiStreamHandlerChatLogAgreesWithTheClassifier(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name        string
		stream      string
		wantStatus  string
		wantAction  string
		wantOutcome perfmetrics.Outcome
	}{
		{
			name:        "done only",
			stream:      openAITextChunk("hello") + openAIEvent("[DONE]"),
			wantStatus:  "ok",
			wantAction:  "success",
			wantOutcome: perfmetrics.OutcomeSuccess,
		},
		{
			name:        "bare eof after content",
			stream:      openAITextChunk("hello"),
			wantStatus:  "error",
			wantAction:  "stop",
			wantOutcome: perfmetrics.OutcomeFailure,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var infoWriter, errorWriter bytes.Buffer
			previousInfo, previousError := gin.DefaultWriter, gin.DefaultErrorWriter
			gin.DefaultWriter, gin.DefaultErrorWriter = &infoWriter, &errorWriter
			t.Cleanup(func() {
				gin.DefaultWriter, gin.DefaultErrorWriter = previousInfo, previousError
			})

			_, info, apiErr, c := runOpenAIStrictStream(t, tc.stream)

			// The scanner writes its own end line from the same predicate the
			// consume log, the request policy and the sample read, so it must
			// not call a stream healthy that they call a failure.
			scannerCalledItAnError := strings.Contains(errorWriter.String(), "stream ended:")
			assert.Equal(t, tc.wantStatus == "error", scannerCalledItAnError,
				"the scanner's end line must not disagree with the consume log's status")
			assert.Equal(t, tc.wantStatus != "error", strings.Contains(infoWriter.String(), "stream ended:"))

			other := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 1, 1)
			snapshot := other.Snapshot()
			streamInfo, ok := snapshot["stream_status"].(map[string]any)
			require.True(t, ok, "the consume log carries the stream status")
			assert.Equal(t, tc.wantStatus, streamInfo["status"])

			adminInfo, ok := snapshot["admin_info"].(map[string]any)
			require.True(t, ok, "the consume log carries the administrator fields")
			events, ok := adminInfo["request_policy"].([]service.PolicyEvent)
			require.True(t, ok, "the request policy recorded the stream verdict")
			require.NotEmpty(t, events)
			assert.Equal(t, tc.wantAction, events[len(events)-1].Decision.Action)

			assert.Equal(t, tc.wantOutcome, perfmetrics.ClassifyRelayOutcome(context.Background(), info, apiErr))
		})
	}
}
