package openai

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
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newOpenAIStrictStreamContext governs one strict-stream case the way the
// retry loop hands the handler a response: a 200 event stream, the format the
// client asked for and the relay state of one attempt.
func newOpenAIStrictStreamContext(t *testing.T, stream string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *types.NewAPIError) {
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
	return recorder, info, apiErr
}

// TestOaiStreamHandlerDeclaresTheStrictTerminalBeforeTheFirstFrame is the
// sharpest check of the declaration point: an upstream that sends no frame at
// all still has the requirement recorded. Declaring it after the scanner
// returned could not report this stream as missing its terminal, because the
// scanner's end log and the status both read the declaration made after it.
func TestOaiStreamHandlerDeclaresTheStrictTerminalBeforeTheFirstFrame(t *testing.T) {
	gin.SetMode(gin.TestMode)

	_, info, _ := newOpenAIStrictStreamContext(t, "")

	require.NotNil(t, info.StreamStatus)
	assert.True(t, info.StreamStatus.MissingTerminal(), "an empty stream promised a terminal and delivered none")
	assert.False(t, info.StreamStatus.Complete())
	assert.Equal(t, perfmetrics.OutcomeFailure, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
}

// TestOaiStreamHandlerStrictTerminalOutcomes covers the three ends an OpenAI
// Chat stream can have under the strict requirement. Chat has no typed
// terminal, so a finish_reason frame is what marks the stream completed; the
// [DONE] marker alone ends it without one, and an upstream error frame is
// recorded as the terminal the upstream announced rather than as a missing one.
func TestOaiStreamHandlerStrictTerminalOutcomes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name           string
		stream         string
		wantMissing    bool
		wantComplete   bool
		wantFailed     bool
		wantOutcome    perfmetrics.Outcome
		wantAPIErr     bool
		wantTermInBody string
	}{
		{
			name: "finish reason and done",
			stream: openAITextChunk("hello") +
				openAIEvent(`{"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`) +
				openAIEvent("[DONE]"),
			wantComplete:   true,
			wantOutcome:    perfmetrics.OutcomeSuccess,
			wantTermInBody: `"finish_reason":"stop"`,
		},
		{
			name:        "truncated after content with done",
			stream:      openAITextChunk("hello") + openAIEvent("[DONE]"),
			wantMissing: true,
			wantOutcome: perfmetrics.OutcomeFailure,
			wantAPIErr:  false,
		},
		{
			name: "upstream error frame",
			stream: openAITextChunk("hello") +
				openAIErrorEvent("the upstream failed", "server_error"),
			wantFailed:  true,
			wantOutcome: perfmetrics.OutcomeFailure,
			wantAPIErr:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder, info, apiErr := newOpenAIStrictStreamContext(t, tc.stream)

			require.NotNil(t, info.StreamStatus)
			assert.Equal(t, tc.wantMissing, info.StreamStatus.MissingTerminal())
			assert.Equal(t, tc.wantComplete, info.StreamStatus.Complete())
			assert.Equal(t, tc.wantFailed, info.StreamStatus.ResponseFailed())
			assert.Equal(t, tc.wantOutcome, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
			if tc.wantTermInBody != "" {
				assert.Contains(t, recorder.Body.String(), tc.wantTermInBody)
			}
			assert.Equal(t, tc.wantAPIErr, apiErr != nil)
		})
	}
}

// TestOaiStreamHandlerRefusalIsNotMissingItsTerminal covers the image ceiling
// refusal the handler returns to the controller after the headers. The refused
// event is the end of the stream the upstream announced, so the strict stream
// is not reported as cut short; the 400 it carries is the business rejection
// the performance metrics ignore.
func TestOaiStreamHandlerRefusalIsNotMissingItsTerminal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	openAIImageCeilingRefusal(t)
	stream := openAITextChunk("before-the-ceiling") + openAIErrorEvent(openAIImageCeilingMessage, "bad_request")

	_, info, apiErr := newOpenAIStrictStreamContext(t, stream)

	require.NotNil(t, apiErr, "the refusal reaches the controller")
	require.NotNil(t, info.StreamStatus)
	assert.False(t, info.StreamStatus.MissingTerminal(), "the refused event is the end of the stream")
	assert.Equal(t, perfmetrics.OutcomeIgnored, perfmetrics.ClassifyRelayOutcome(context.Background(), info, apiErr))
}
