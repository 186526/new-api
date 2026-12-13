package claude

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// claudeImageCeilingMessage is the refusal a stubbed event stream carries after
// the headers are committed, in the wording measured on api.mistral.ai.
const claudeImageCeilingMessage = "Total number of images exceeds the maximum allowed of 8."

// claudeImageCeilingRefusal stands in for the translation the relay package
// registers in init: the test package alone does not import the relay package,
// so the hook starts out unregistered and the test registers the shape it
// checks.
func claudeImageCeilingRefusal(t *testing.T) {
	t.Helper()
	realTranslation := SetImageCeilingRefusal(nil)
	SetImageCeilingRefusal(func(relayFormat types.RelayFormat, event string) *types.NewAPIError {
		var body struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(event), &body) != nil || !strings.Contains(body.Error.Message, "maximum allowed") {
			return nil
		}
		code := "context_length_exceeded"
		if relayFormat == types.RelayFormatOpenAI {
			code = "upstream_error"
		}
		return types.WithOpenAIError(types.OpenAIError{
			Message: body.Error.Message + " Request exceeds the context length limit; compact the conversation before retrying it.",
			Type:    "invalid_request_error",
			Code:    code,
		}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	})
	// The real translation goes back rather than the hook found here: other
	// tests of this package import the relay package, whose init registers it
	// once, and a stub left behind would outlive this test.
	t.Cleanup(func() { SetImageCeilingRefusal(realTranslation) })
}

// newClaudeStreamHandlerContext runs ClaudeStreamHandler on the event stream a
// test upstream answers with 200, with the same relay state the retry loop hands
// the handler.
func newClaudeStreamHandlerContext(t *testing.T, relayFormat types.RelayFormat, stream string) (*httptest.ResponseRecorder, *types.NewAPIError) {
	t.Helper()
	return newClaudeStreamHandlerContextWithStatus(t, http.StatusOK, relayFormat, stream)
}

// newClaudeStreamHandlerContextWithStatus is the same with the status the
// upstream answered the stream with.
func newClaudeStreamHandlerContextWithStatus(t *testing.T, statusCode int, relayFormat types.RelayFormat, stream string) (*httptest.ResponseRecorder, *types.NewAPIError) {
	t.Helper()
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	resp := &http.Response{
		StatusCode: statusCode,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &common.RelayInfo{
		RelayFormat: relayFormat,
		IsStream:    true,
		ChannelMeta: &common.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
	}
	info.SetEstimatePromptTokens(10)
	_, apiErr := ClaudeStreamHandler(c, resp, info)
	return recorder, apiErr
}

// claudeEvent is one Claude event as the upstream writes it.
func claudeEvent(name string, payload string) string {
	return "event: " + name + "\ndata: " + payload + "\n\n"
}

// claudeTextChunk is the event that carries answer text before a refusal.
func claudeTextChunk(text string) string {
	return claudeEvent("content_block_delta",
		fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, text))
}

// claudeErrorEvent is the error event an upstream refuses a committed stream with.
func claudeErrorEvent(errorType string, message string) string {
	return claudeEvent("error", fmt.Sprintf(`{"type":"error","error":{"type":"%s","message":%q}}`, errorType, message))
}

// claudeErrorEvents lists the error events a written stream carries.
func claudeErrorEvents(t *testing.T, stream string) []dto.ClaudeResponse {
	t.Helper()
	var events []dto.ClaudeResponse
	for _, line := range strings.Split(stream, "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var event dto.ClaudeResponse
		if json.Unmarshal([]byte(data), &event) != nil || event.Type != "error" {
			continue
		}
		events = append(events, event)
	}
	return events
}

// TestClaudeStreamHandlerRefusesAnImageCeilingAfterTheHeaders covers a 200
// event stream that delivers a chunk and then refuses the request for its image
// count. The handler returns the translated refusal instead of writing an error
// event of its own, so the controller writes the one error event of the relay
// after the chunk it already streamed.
func TestClaudeStreamHandlerRefusesAnImageCeilingAfterTheHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	claudeImageCeilingRefusal(t)
	stream := claudeTextChunk("before-the-ceiling") + claudeErrorEvent("invalid_request_error", claudeImageCeilingMessage)

	recorder, apiErr := newClaudeStreamHandlerContext(t, types.RelayFormatClaude, stream)

	require.NotNil(t, apiErr, "the refusal reaches the controller: %s", recorder.Body.String())
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCode("context_length_exceeded"), apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr), "the retry loop neither resends nor disables the channel")
	assert.Contains(t, apiErr.Error(), claudeImageCeilingMessage, "the ceiling the upstream named stays")
	assert.Contains(t, recorder.Body.String(), "before-the-ceiling", "the chunk before the refusal stays")
	assert.Empty(t, claudeErrorEvents(t, recorder.Body.String()), "the handler writes no error event of its own")
}

// TestClaudeStreamHandlerKeepsEveryChunkBeforeTheRefusal covers the chunks the
// handler already gave the client when the refusal arrives. The chunks are
// buffered for the format the client asked for, so a case that sees only one
// chunk cannot tell whether the last one held back is written on the refusal.
func TestClaudeStreamHandlerKeepsEveryChunkBeforeTheRefusal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	claudeImageCeilingRefusal(t)
	stream := claudeTextChunk("chunk-one") + claudeTextChunk("chunk-two-before-ceiling") + claudeErrorEvent("invalid_request_error", claudeImageCeilingMessage)

	for _, relayFormat := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI, types.RelayFormatGemini} {
		t.Run(string(relayFormat), func(t *testing.T) {
			recorder, apiErr := newClaudeStreamHandlerContext(t, relayFormat, stream)
			require.NotNil(t, apiErr, "the refusal reaches the controller: %s", recorder.Body.String())
			body := recorder.Body.String()
			assert.Contains(t, body, "chunk-one", "the first chunk before the refusal stays")
			assert.Contains(t, body, "chunk-two-before-ceiling", "the last chunk held back is written on the refusal")
			assert.Less(t, strings.Index(body, "chunk-one"), strings.Index(body, "chunk-two-before-ceiling"), "the chunks keep their order")
		})
	}
}

// TestClaudeStreamHandlerKeepsANonImageStreamError is the counter-case: an
// error event that names no ceiling keeps the error the handler raised from it,
// and it is written where it always was.
func TestClaudeStreamHandlerKeepsANonImageStreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	claudeImageCeilingRefusal(t)
	stream := claudeErrorEvent("api_error", "Overloaded")

	_, apiErr := newClaudeStreamHandlerContext(t, types.RelayFormatClaude, stream)

	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorTypeClaudeError, apiErr.GetErrorType())
	assert.Equal(t, types.ErrorCode("api_error"), apiErr.GetErrorCode())
	assert.Equal(t, "Overloaded", apiErr.Error())
}

// TestClaudeStreamHandlerKeepsTheStatusOfAnErrorEnvelope covers the error the
// handler raises from an error event its translation does not answer. The
// answer it was read from carries the status the upstream refused the request
// with, so an envelope read from a 400 is raised as a 400: that status is what
// the retry loop recognizes the image ceiling by, and a 500 keeps it from
// translating a refusal the translation hook does not catch on its own.
func TestClaudeStreamHandlerKeepsTheStatusOfAnErrorEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	realTranslation := SetImageCeilingRefusal(nil)
	t.Cleanup(func() { SetImageCeilingRefusal(realTranslation) })

	for _, statusCode := range []int{http.StatusBadRequest, http.StatusInternalServerError} {
		t.Run(strconv.Itoa(statusCode), func(t *testing.T) {
			_, apiErr := newClaudeStreamHandlerContextWithStatus(t, statusCode, types.RelayFormatClaude, claudeErrorEvent("invalid_request_error", claudeImageCeilingMessage))

			require.NotNil(t, apiErr)
			assert.Equal(t, statusCode, apiErr.StatusCode)
			assert.Equal(t, types.ErrorTypeClaudeError, apiErr.GetErrorType())
			assert.Equal(t, claudeImageCeilingMessage, apiErr.Error())
		})
	}
}

// TestClaudeStreamHandlerClassifiesATranslatedRefusalAsHandled pins the refusal
// branch itself, which the delivery tests above cannot: they pass through the
// generic stop path as well, so a branch that never runs still delivers the
// refusal and still looks green. Only the recorded status tells the two paths
// apart — the generic one records a soft error and a sticky handling failure,
// and the refusal branch records neither.
//
// The end reason is not asserted. Both this branch and the scanner's own tail
// write it, and SetEndReason keeps the first writer; the scanner reaches its
// EOF before the handler has written the refusal frame, so the recorded reason
// stays eof. Complete() therefore remains false: this lane declared the legacy
// RequireTerminal, and a stream that expected a terminal, recorded no outcome
// and ended on something other than done counts as cut short.
func TestClaudeStreamHandlerClassifiesATranslatedRefusalAsHandled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	claudeImageCeilingRefusal(t)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	stream := claudeEvent("message_start",
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-opus-4-8","content":[],"usage":{"input_tokens":10,"output_tokens":0}}}`) +
		claudeTextChunk("before-the-ceiling") +
		claudeErrorEvent("invalid_request_error", claudeImageCeilingMessage)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &common.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		IsStream:    true,
		ChannelMeta: &common.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
	}
	info.SetEstimatePromptTokens(10)

	_, apiErr := ClaudeStreamHandler(c, resp, info)

	require.NotNil(t, apiErr, "the refusal still reaches the controller: %s", recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), "before-the-ceiling")
	require.NotNil(t, info.StreamStatus)
	assert.False(t, info.StreamStatus.HandlingFailed(),
		"the refusal branch skips the sticky handling failure the generic stop path records")
	assert.Equal(t, 0, info.StreamStatus.ErrorCount,
		"the refusal branch skips the soft error the generic stop path records")
	assert.False(t, info.StreamStatus.Complete())
}

// TestClaudeStreamHandlerRefusesAfterTheTerminalWithoutRefunding covers the
// other order the two branches can meet in: the answer was delivered in full
// and the upstream then sends an image-ceiling error event. Both branches call
// Done and end the stream as done, so only the value the handler returns tells
// them apart, and the ordering does. The delivered-terminal guard must run
// first: the controller refunds any request the handler returns an error for,
// so a refusal that arrives after the terminal frame would refund an answer the
// client already read.
func TestClaudeStreamHandlerRefusesAfterTheTerminalWithoutRefunding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	claudeImageCeilingRefusal(t)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	stream := claudeEvent("message_start",
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-opus-4-8","content":[],"usage":{"input_tokens":10,"output_tokens":0}}}`) +
		claudeTextChunk("the whole answer") +
		claudeEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`) +
		claudeEvent("message_stop", `{"type":"message_stop"}`) +
		claudeErrorEvent("invalid_request_error", claudeImageCeilingMessage)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &common.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		IsStream:    true,
		ChannelMeta: &common.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
	}
	info.SetEstimatePromptTokens(10)

	_, apiErr := ClaudeStreamHandler(c, resp, info)

	assert.Nil(t, apiErr, "a delivered answer is not refunded for a refusal that arrived after it")
	assert.Contains(t, recorder.Body.String(), "the whole answer")
	require.NotNil(t, info.StreamStatus)
	// The Bedrock lane records the same late failure, so both lanes leave the
	// same trace: the answer stays a success and the failure after it is named.
	assert.True(t, info.StreamStatus.HandlingFailedAfterDelivery(),
		"a refusal after the delivered answer is recorded without failing the stream")
	assert.True(t, info.StreamStatus.DeliveredTerminal())
	assert.Equal(t, string(common.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
	assert.True(t, info.StreamStatus.Complete())
}

// TestClaudeStreamHandlerLeavesTheStreamAloneWithoutATranslation covers the
// handler on its own, where the relay package has registered nothing: the
// refusal keeps the error the handler raises for it, and the stream of events
// before it is streamed as always.
func TestClaudeStreamHandlerLeavesTheStreamAloneWithoutATranslation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	realTranslation := SetImageCeilingRefusal(nil)
	t.Cleanup(func() { SetImageCeilingRefusal(realTranslation) })
	stream := claudeTextChunk("before-the-ceiling") + claudeErrorEvent("invalid_request_error", claudeImageCeilingMessage)

	recorder, apiErr := newClaudeStreamHandlerContext(t, types.RelayFormatClaude, stream)

	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorTypeClaudeError, apiErr.GetErrorType())
	assert.Equal(t, types.ErrorCode("invalid_request_error"), apiErr.GetErrorCode())
	assert.Contains(t, recorder.Body.String(), "before-the-ceiling")
}
