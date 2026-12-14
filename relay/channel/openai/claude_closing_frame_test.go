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
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refuseOnPayloadWriter cancels the request context and refuses the frame whose
// bytes contain payload, the way a client that hangs up on that one frame looks
// to the relay: the context was live when it was rendered and is done by the
// time the write fails. Every other frame reaches the recorder.
type refuseOnPayloadWriter struct {
	gin.ResponseWriter
	cancel  context.CancelFunc
	payload string
	refused []string
}

func (w *refuseOnPayloadWriter) Write(p []byte) (int, error) { return w.write(string(p)) }

func (w *refuseOnPayloadWriter) WriteString(s string) (int, error) { return w.write(s) }

func (w *refuseOnPayloadWriter) write(s string) (int, error) {
	if w.payload != "" && strings.Contains(s, w.payload) {
		w.refused = append(w.refused, s)
		w.cancel()
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write([]byte(s))
}

// TestHandleFinalResponseSettlesAClaudeMessageDeltaTheClientLeftFor pins the
// frame that concludes a Claude answer without being a typed terminal. It holds
// the stop_reason and the usage and no answer content, so a client that hangs up
// on it read every content frame before it: the request settles instead of
// being refunded.
func TestHandleFinalResponseSettlesAClaudeMessageDeltaTheClientLeftFor(t *testing.T) {
	last := `{"id":"chunk-1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`

	k, writer := newClaudeFinalFrameCase(t, last, `"stop_reason":"end_turn"`)

	require.NoError(t, k.err, "the message_delta only concluded an answer the client already read")
	require.NotEmpty(t, writer.refused, "the frame under test is the one the writer refused")
	assert.Contains(t, writer.refused[0], `"type":"message_delta"`)
	assert.False(t, k.status.HandlingFailed(),
		"a departure the frame's own shape caused is not this relay's failure")
	assert.False(t, k.status.IncompleteEnd(), "the answer was flushed before the frame")
}

// TestHandleFinalResponseSettlesAClaudeMessageStopTheClientLeftFor is the
// control case: the typed terminal keeps settling a client that left.
func TestHandleFinalResponseSettlesAClaudeMessageStopTheClientLeftFor(t *testing.T) {
	last := `{"id":"chunk-1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`

	k, writer := newClaudeFinalFrameCase(t, last, `"type":"message_stop"`)

	require.NoError(t, k.err, "the typed terminal ends the answer")
	require.NotEmpty(t, writer.refused)
	assert.Contains(t, writer.refused[0], `"type":"message_stop"`)
	assert.False(t, k.status.HandlingFailed())
	assert.False(t, k.status.IncompleteEnd())
}

// newClaudeFinalFrameCase drives HandleFinalResponse for a Claude client that
// hangs up on the frame carrying payload.
func newClaudeFinalFrameCase(t *testing.T, last, payload string) (*finalFrameCase, *refuseOnPayloadWriter) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	requestCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(requestCtx)
	writer := &refuseOnPayloadWriter{ResponseWriter: c.Writer, cancel: cancel, payload: payload}
	c.Writer = writer

	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)
	info := &relaycommon.RelayInfo{
		RelayFormat:  types.RelayFormatClaude,
		StreamStatus: status,
		ChannelMeta:  &relaycommon.ChannelMeta{UpstreamModelName: "m"},
	}
	info.EnsureClaudeConvertInfo()
	usage := &dto.Usage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2}

	err := HandleFinalResponse(c, info, last, "chatcmpl-test", 7, "m", "", usage, true)
	return &finalFrameCase{info: info, status: status, err: err, ctx: c}, writer
}

// TestOaiStreamHandlerSettlesAUsageOnlyLastFrameTheClientLeftFor covers the
// held-back frame that states nothing but the usage. A client that did not ask
// for usage does not read the usage member, but the frame still ends the answer,
// and the decision is made on the frame as the upstream sent it rather than on
// the stripped copy the client reads.
func TestOaiStreamHandlerSettlesAUsageOnlyLastFrameTheClientLeftFor(t *testing.T) {
	usageOnly := `{"id":"chunk-2","object":"chat.completion.chunk","model":"deepseek-v4.1-flash-dedicated","choices":[],"usage":{"total_tokens":5}}`
	stream := openAITextChunk("the answer the client read") + openAIEvent(usageOnly) + openAIEvent("[DONE]")

	recorder, info, apiErr, usage := newTerminalDeliveryCase(t, stream, func(w gin.ResponseWriter, cancel context.CancelFunc) gin.ResponseWriter {
		// The client reads the frame after the usage the upstream attached was
		// stripped from it, so the refusal is keyed on the stripped shape.
		return &refuseOnPayloadWriter{ResponseWriter: w, cancel: cancel, payload: `"choices":[]`}
	})

	require.Nil(t, apiErr, "the frame that ended the answer was refused by the client's departure")
	require.NotNil(t, usage)
	assert.Positive(t, usage.TotalTokens, "the answer the client read is settled at its usage")
	assert.False(t, info.StreamStatus.HandlingFailed(),
		"a usage tail the client's departure refused is not this relay's failure")
	assert.Contains(t, recorder.Body.String(), `"content":"the answer the client read"`,
		"every content frame was flushed before the refused tail")
	assert.NotContains(t, recorder.Body.String(), `"choices":[]`,
		"the refused tail never reached the client")
}

// TestOaiStreamHandlerStripsTheUsageFromATailItDelivers pins what the client
// reads when it did not ask for usage: the held-back tail still ends the answer
// and reaches the client, with the usage member removed from the bytes it reads.
func TestOaiStreamHandlerStripsTheUsageFromATailItDelivers(t *testing.T) {
	usageOnly := `{"id":"chunk-2","object":"chat.completion.chunk","model":"deepseek-v4.1-flash-dedicated","choices":[],"usage":{"total_tokens":5}}`
	stream := openAITextChunk("the answer the client read") + openAIEvent(usageOnly) + openAIEvent("[DONE]")

	recorder, _, apiErr, usage := newTerminalDeliveryCase(t, stream, func(w gin.ResponseWriter, _ context.CancelFunc) gin.ResponseWriter {
		return w
	})

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Positive(t, usage.TotalTokens, "the usage the upstream reported is settled")
	assert.Contains(t, recorder.Body.String(),
		`{"id":"chunk-2","object":"chat.completion.chunk","model":"deepseek-v4.1-flash-dedicated","choices":[]}`,
		"the tail reached the client with the usage member removed")
}
