package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// newFinalResponseContext builds the gin context HandleFinalResponse writes to,
// with an OpenAI-format request whose stream status the test sets up.
func newFinalResponseContext(t *testing.T, status *relaycommon.StreamStatus) (*gin.Context, *httptest.ResponseRecorder, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		RelayFormat:  types.RelayFormatOpenAI,
		IsStream:     true,
		StreamStatus: status,
		ChannelMeta:  &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	return c, recorder, info
}

// TestHandleFinalResponseClosesAStreamWithoutTerminalChunk covers an upstream
// that accepted a stream and closed before any chunk carried finish_reason.
// Without the fallback the client reads ordinary chunks followed by [DONE], and
// a calling proxy turns that into "stream closed before any chunk carried
// finish_reason". The fallback writes exactly one chunk carrying it.
func TestHandleFinalResponseClosesAStreamWithoutTerminalChunk(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	// The scanner recorded a normal end, and MarkCompleted was never reached
	// because no chunk carried a reason.
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	c, recorder, info := newFinalResponseContext(t, status)

	usage := &dto.Usage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2}
	require.NoError(t, HandleFinalResponse(c, info, `{"choices":[{"index":0,"delta":{"content":"hi"}}]}`,
		"chatcmpl-test", 7, "gpt-test", "", usage, true))

	body := recorder.Body.String()
	assert.True(t, streamsEndWithFinishReason(t, body),
		"the client must read a chunk carrying finish_reason before [DONE]:\n%s", body)
	assert.Equal(t, 1, strings.Count(body, `"finish_reason":"stop"`),
		"exactly one terminal chunk, and no duplicate:\n%s", body)
}

// TestHandleFinalResponseKeepsATerminalChunkTheUpstreamSent is the counter-case:
// when the stream already carried finish_reason the fallback must stay quiet, so
// the client reads one terminal chunk rather than two.
func TestHandleFinalResponseKeepsATerminalChunkTheUpstreamSent(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	// observeStreamChoices marks the status completed on the chunk carrying a
	// reason, which is what the handler reads to stand down.
	status.MarkCompleted()
	c, recorder, info := newFinalResponseContext(t, status)

	usage := &dto.Usage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2}
	require.NoError(t, HandleFinalResponse(c, info, `{"choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`,
		"chatcmpl-test", 7, "gpt-test", "", usage, true))

	body := recorder.Body.String()
	assert.False(t, strings.Contains(body, `"finish_reason":"stop"`),
		"the fallback must not add a second terminal chunk:\n%s", body)
	assert.Equal(t, 0, strings.Count(body, `"finish_reason"`),
		"the final usage chunk carries none, and no terminal chunk is added:\n%s", body)
}

// TestHandleFinalResponseLeavesAFailedStreamWithoutATerminalChunk keeps the
// fallback out of a stream that failed or recorded a soft error. That stream's
// own error frame already tells the client what happened, so a fabricated stop
// would turn it into a success.
func TestHandleFinalResponseLeavesAFailedStreamWithoutATerminalChunk(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonScannerErr, nil)
	status.MarkFailed(string(types.ErrorCodeBadResponseBody), "bad_response_body", http.StatusBadGateway)
	c, recorder, info := newFinalResponseContext(t, status)

	usage := &dto.Usage{}
	require.NoError(t, HandleFinalResponse(c, info, "", "chatcmpl-test", 7, "gpt-test", "", usage, true))

	assert.False(t, strings.Contains(recorder.Body.String(), `"finish_reason":"stop"`),
		"a failed stream keeps no fabricated stop:\n%s", recorder.Body.String())
}

// TestFormatCarriesFinishReasonOnlyForAConclusion covers the reader that decides
// whether a forwarded chunk closed a stream. A Gemini frame that carries
// FINISH_REASON_UNSPECIFIED, or an empty reason, states no conclusion: counting
// it as one would suppress the terminal chunk that closes such a stream.
func TestFormatCarriesFinishReasonOnlyForAConclusion(t *testing.T) {
	for _, tt := range []struct {
		name   string
		format types.RelayFormat
		data   string
		want   bool
	}{
		{
			name:   "openai reason",
			format: types.RelayFormatOpenAI,
			data:   `{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			want:   true,
		},
		{
			name:   "openai null reason",
			format: types.RelayFormatOpenAI,
			data:   `{"choices":[{"delta":{"content":"hi"},"finish_reason":null}]}`,
			want:   false,
		},
		{
			name:   "claude message_delta",
			format: types.RelayFormatClaude,
			data:   `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
			want:   true,
		},
		{
			name:   "claude ping",
			format: types.RelayFormatClaude,
			data:   `{"type":"ping"}`,
			want:   false,
		},
		{
			name:   "gemini reason",
			format: types.RelayFormatGemini,
			data:   `{"candidates":[{"content":{"parts":[{"text":"x"}]},"finishReason":"STOP"}]}`,
			want:   true,
		},
		{
			name:   "gemini unspecified",
			format: types.RelayFormatGemini,
			data:   `{"candidates":[{"content":{"parts":[{"text":"x"}]},"finishReason":"FINISH_REASON_UNSPECIFIED"}]}`,
			want:   false,
		},
		{
			name:   "gemini empty reason",
			format: types.RelayFormatGemini,
			data:   `{"candidates":[{"content":{"parts":[{"text":"x"}]},"finishReason":""}]}`,
			want:   false,
		},
		{
			name:   "empty data",
			format: types.RelayFormatOpenAI,
			data:   "",
			want:   false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, formatCarriesFinishReason(tt.format, tt.data))
		})
	}
}

// TestOaiStreamHandlerForwardsAConcludingChunkThatAlsoCarriesUsage covers the
// one shape the fallback used to miss: the only chunk carrying finish_reason
// also carries the usage, and the client did not ask for usage. That chunk was
// dropped as a usage filler while the stream was marked completed, so the
// fallback stood down and the client read content followed by [DONE] with no
// reason at all. It is the terminal frame, so it must reach the client.
func TestOaiStreamHandlerForwardsAConcludingChunkThatAlsoCarriesUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	const stream = `data: {"id":"chunk-1","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{"content":"hi"}}]}

data: {"id":"chunk-2","object":"chat.completion.chunk","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}

data: [DONE]

`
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
		ShouldIncludeUsage: false,
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	info.SetEstimatePromptTokens(10)

	_, apiErr := OaiStreamHandler(c, info, resp)
	require.Nil(t, apiErr, "the stream ends normally: %s", recorder.Body.String())

	body := recorder.Body.String()
	assert.True(t, streamsEndWithFinishReason(t, body),
		"the client must read the finish_reason the upstream sent, not only [DONE]:\n%s", body)
	assert.Equal(t, 1, strings.Count(body, `"finish_reason":"stop"`),
		"the concluding chunk is forwarded once and not duplicated:\n%s", body)
	assert.NotContains(t, body, `"usage"`,
		"a client that did not ask for usage reads none on the concluding chunk either:\n%s", body)
}

// streamsEndWithFinishReason applies the proxy predicate: a chunk counts as
// terminal when one choice carries finish_reason that is neither null nor empty.
func streamsEndWithFinishReason(t *testing.T, body string) bool {
	t.Helper()
	for line := range strings.SplitSeq(body, "\n") {
		payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		if !ok {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "[DONE]" || payload == "" {
			continue
		}
		for _, choice := range gjson.Get(payload, "choices").Array() {
			reason := choice.Get("finish_reason")
			if reason.Exists() && reason.Type != gjson.Null && reason.String() != "" {
				return true
			}
		}
	}
	return false
}

// TestHandleFinalResponseLeavesNoPendingRepairMark pins the two ways the repair
// branch ends. The mark is set before the chunk is written, because the
// conversion of that chunk runs inside the write and reads the mark to tell the
// relay's repair from the upstream's own conclusion. A write that fails returns
// before the delivery mark clears it, so the branch drops the pending mark
// itself; a write that lands clears it through the delivery mark. Either way the
// attempt ends with no pending repair for a later frame to read.
func TestHandleFinalResponseLeavesNoPendingRepairMark(t *testing.T) {
	for _, tc := range []struct {
		name   string
		writer func(gin.ResponseWriter) gin.ResponseWriter
		failed bool
	}{
		{name: "the chunk never left", writer: func(w gin.ResponseWriter) gin.ResponseWriter {
			return &rejectAllWriter{ResponseWriter: w}
		}, failed: true},
		{name: "the chunk reached the client", writer: func(w gin.ResponseWriter) gin.ResponseWriter {
			return w
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := relaycommon.NewStreamStatus()
			status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
			c, _, info := newFinalResponseContext(t, status)
			c.Writer = tc.writer(c.Writer)

			usage := &dto.Usage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2}
			err := HandleFinalResponse(c, info, `{"choices":[{"index":0,"delta":{"content":"hi"}}]}`,
				"chatcmpl-test", 7, "gpt-test", "", usage, true)

			if tc.failed {
				require.Error(t, err, "a refused write reaches the caller")
			} else {
				require.NoError(t, err)
			}
			assert.False(t, status.RepairFramePending(),
				"the attempt ends with no pending repair mark")
		})
	}
}
