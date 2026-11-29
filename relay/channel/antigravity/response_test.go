package antigravity

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// antigravityStreamFixture is two ordinary frames that carry text and neither a
// finishReason nor usageMetadata — the shape a truncated upstream answer takes.
const antigravityStreamFixture = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"Hel"}]}}]},"traceId":"t1"}

data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"lo"}]}}]},"traceId":"t2"}

data: [DONE]

`

// TestMergeFramesRefusesToFabricateStop covers the non-stream lane. A stream
// that never named a finishReason was cut off; reporting STOP there hands the
// client a truncated answer as a complete one. The merge must refuse instead.
func TestMergeFramesRefusesToFabricateStop(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hel"}]}}]}`),
		[]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"lo"}]}}]}`),
	}
	merged, err := mergeFrames(frames)
	require.Error(t, err, "a stream without a finishReason must not be merged into a complete answer")
	assert.Nil(t, merged)
	assert.Contains(t, err.Error(), "finishReason", "the error names the missing conclusion: %v", err)
}

// TestMergeFramesKeepsTheUpstreamFinishReason is the counter-case: a frame that
// does name one is carried through unchanged, so the fix only removes the
// fabricated value.
func TestMergeFramesKeepsTheUpstreamFinishReason(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hel"}]}}]}`),
		[]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"lo"}]},"finishReason":"MAX_TOKENS"}]}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	assert.Contains(t, string(merged), `"finishReason":"MAX_TOKENS"`)
}

// TestUnwrapReaderKeepsErrorEnvelopeAsAReadableError covers the stream lane. The
// {"error":…} envelope used to surface as a Read error, which the scanner
// swallowed and the stream was cut silently. It is now recorded and reported by
// DoResponse in the same place and shape the non-stream lane reports it, so both
// lanes agree on the code and the status.
func TestUnwrapReaderKeepsErrorEnvelopeAsAReadableError(t *testing.T) {
	const upstream = `data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}

data: [DONE]

`
	setStreamingTimeout(t)
	adaptor := &Adaptor{}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "the upstream error envelope must surface as an error, not a silent cut")
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
	assert.Contains(t, apiErr.Error(), "quota exhausted", "the upstream message is preserved")
	assert.Empty(t, recorder.Body.String(),
		"no chunk is written when the error is the whole answer: a stop here would read as success")
}

// TestNonStreamLaneReportsTheSameEnvelope pins the non-stream half of the
// agreement: unwrapResponseBody yields the same error the stream lane now does.
func TestNonStreamLaneReportsTheSameEnvelope(t *testing.T) {
	adaptor := &Adaptor{}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    false,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(`data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}`)),
	}

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
	assert.Contains(t, apiErr.Error(), "quota exhausted")
}

// TestStreamLaneReportsAnErrorAfterFrames covers the stream lane end to end.
// The frames before the refusal reach the client, the error envelope is not
// forwarded as a normal frame, and DoResponse reports it with the same code and
// status the whole-answer error gets above, so the controller can append its
// error frame instead of the scanner cutting the stream silently.
func TestStreamLaneReportsAnErrorAfterFrames(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]}}]}}

data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}

data: [DONE]

`
	setStreamingTimeout(t)
	adaptor := &Adaptor{}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "an error after frames must still surface")
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())

	body := recorder.Body.String()
	assert.Contains(t, body, `"content":"partial"`, "the frame before the refusal still reaches the client")
	assert.NotContains(t, body, "quota exhausted", "the error envelope is not forwarded as a normal frame")
}

// TestUnwrapReaderKeepsFramesBeforeTheErrorEnvelope covers a refusal that
// arrives after a chunk of the answer. The bytes already read stay readable;
// only the error is reported, so the handler ends on the error frame the
// controller writes rather than replaying the body.
func TestUnwrapReaderKeepsFramesBeforeTheErrorEnvelope(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]}}]}}

data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}

data: [DONE]

`
	reader := newUnwrapReader(io.NopCloser(strings.NewReader(upstream)))
	output, readErr := io.ReadAll(reader)
	require.NoError(t, readErr, "an error envelope must not become a Read error")
	assert.Contains(t, string(output), `"parts":[{"text":"partial"}]`, "the frame before the refusal stays readable")
	assert.Contains(t, string(output), "data: [DONE]", "the reader ends normally instead of cutting the stream")
	assert.NotContains(t, string(output), `"error"`, "the error envelope is not forwarded as a normal frame")
}

// setStreamingTimeout sets the scanner's idle timeout for the duration of a
// test. It is a package global read by StreamScannerHandler.
func setStreamingTimeout(t *testing.T) {
	t.Helper()
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
}
