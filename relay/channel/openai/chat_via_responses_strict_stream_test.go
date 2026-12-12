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

// newChatViaResponsesStrictContext runs one of the two Chat-via-Responses
// bridges on an event stream a Responses upstream wrote. The buffered bridge
// reads the whole stream before it answers, so the closed body is what it reads
// from; the streaming bridge scans it as it arrives.
func newChatViaResponsesStrictContext(t *testing.T, buffered bool, stream string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *types.NewAPIError) {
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
		RelayFormat:        types.RelayFormatOpenAI,
		IsStream:           true,
		DisablePing:        true,
		ShouldIncludeUsage: true,
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	info.SetEstimatePromptTokens(10)
	if buffered {
		_, apiErr := OaiResponsesToChatBufferedStreamHandler(c, info, resp)
		return recorder, info, apiErr
	}
	_, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)
	return recorder, info, apiErr
}

// TestChatViaResponsesBridgesStrictTerminalOutcomes covers both bridges under
// the strict requirement. The buffered bridge owns its scanner, so it declares
// the requirement on the status it creates; the streaming bridge goes through
// StreamScannerHandler, which declares it before the first frame. Either way a
// truncated stream is missing its terminal, and the three typed terminals are
// recorded as the outcome the upstream announced.
func TestChatViaResponsesBridgesStrictTerminalOutcomes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	complete := `data: {"type":"response.output_text.delta","delta":"hello"}` + "\n\n" +
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}}` + "\n\n" +
		"data: [DONE]\n\n"
	truncated := `data: {"type":"response.output_text.delta","delta":"hello"}` + "\n\n" + "data: [DONE]\n\n"
	failed := `data: {"type":"response.output_text.delta","delta":"hello"}` + "\n\n" +
		`data: {"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"boom"}}}` + "\n\n"
	cancelled := `data: {"type":"response.cancelled","response":{"status":"cancelled"}}` + "\n\n" + "data: [DONE]\n\n"

	for _, bridge := range []struct {
		name     string
		buffered bool
	}{
		{name: "buffered", buffered: true},
		{name: "streaming", buffered: false},
	} {
		for _, tc := range []struct {
			name         string
			stream       string
			wantMissing  bool
			wantComplete bool
			wantFailed   bool
			wantOutcome  perfmetrics.Outcome
		}{
			{name: "completed", stream: complete, wantComplete: true, wantOutcome: perfmetrics.OutcomeSuccess},
			{name: "truncated", stream: truncated, wantMissing: true, wantOutcome: perfmetrics.OutcomeFailure},
			{name: "failed", stream: failed, wantFailed: true, wantOutcome: perfmetrics.OutcomeFailure},
			{name: "cancelled", stream: cancelled, wantOutcome: perfmetrics.OutcomeIgnored},
		} {
			t.Run(bridge.name+"/"+tc.name, func(t *testing.T) {
				_, info, apiErr := newChatViaResponsesStrictContext(t, bridge.buffered, tc.stream)

				require.NotNil(t, info.StreamStatus)
				assert.Equal(t, tc.wantMissing, info.StreamStatus.MissingTerminal())
				assert.Equal(t, tc.wantFailed, info.StreamStatus.ResponseFailed())
				// The buffered bridge never runs the scanner, so it records no
				// end reason; Complete is asked of the streaming bridge only.
				if !bridge.buffered {
					assert.Equal(t, tc.wantComplete, info.StreamStatus.Complete())
				}
				assert.Equal(t, tc.wantOutcome, perfmetrics.ClassifyRelayOutcome(context.Background(), info, apiErr))
			})
		}
	}
}
