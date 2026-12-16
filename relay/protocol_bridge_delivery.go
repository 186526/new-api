package relay

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// deliveryError turns a failed write of the answer into the error the handler
// returns. A client that already left is not a failed request, and neither is a
// write that failed after the frame ending the answer reached it: the request
// settles as delivered, exactly as deliveredFrameFailure and finalFrameFailure
// decide it for the native lanes.
func (w *bridgeResponseWriter) deliveryError(err error) *types.NewAPIError {
	if err == nil {
		return nil
	}
	logger.LogError(w.c, common.LogText("protocol bridge: deliver the %s answer as %s on channel %q: %s", w.native, w.inbound, w.channelName(), err.Error()))
	if w.c.Request != nil && w.c.Request.Context().Err() != nil {
		return nil
	}
	if w.info.StreamStatus.DeliveredTerminal() {
		return nil
	}
	return helper.WriteError(err)
}

// channelName names the channel this attempt relays through, for the log line a
// refused write is reported with. It is empty when the context carries no name,
// which is the case in tests that drive the writer directly.
func (w *bridgeResponseWriter) channelName() string {
	if w.c == nil {
		return ""
	}
	return common.GetContextKeyString(w.c, constant.ContextKeyChannelName)
}

// finalizeStream closes the converted stream once, and only when the upstream
// announced the answer was over. The converter's terminal event is a statement
// about the upstream's answer, so writing it for a stream that merely stopped
// arriving told the client the answer completed when the upstream never said
// so. A stream cut short instead gets the inbound protocol's failure frame, or
// nothing at all when the client is already gone.
//
// Two facts answer whether the upstream concluded. The chat lane decides from
// the per-choice evidence the chunks left, because a finish_reason can only be
// read once no more chunks can arrive. Every other native format states its end
// once, so its conclusion was recorded as the chunk arrived.
func (w *bridgeResponseWriter) finalizeStream() error {
	if w.streamEnded {
		return nil
	}
	w.streamEnded = true
	if w.streamState == nil {
		// Nothing was converted, so there is no stream to close and no terminal
		// to withhold: a bare [DONE] would announce an answer that never started.
		return nil
	}
	if !w.nativeStreamConcluded() {
		return w.failTruncatedStream()
	}
	results, err := service.FinalizeStreamResponse(w.c, w.info, w.streamState)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: finalize %s to %s stream: %s", w.native, w.inbound, err.Error()))
		return w.failTruncatedStream()
	}
	var writeErr error
	for _, result := range results {
		if err := w.writeStreamValue(result.Value); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	if writeErr != nil {
		return writeErr
	}
	if w.inbound == types.RelayFormatOpenAIResponses {
		w.recordTerminalOutcome(results)
	}
	if w.inbound == types.RelayFormatOpenAI {
		if err := w.writeRawFrame([]byte("data: [DONE]")); err != nil {
			return err
		}
	}
	return nil
}

// bridgeTruncatedStreamMessage is what the client reads in place of the
// terminal event the upstream never sent.
const bridgeTruncatedStreamMessage = "upstream stream ended without announcing a conclusion"

// failTruncatedStream answers a stream that stopped before its upstream
// announced the end. A client that left, a connection that already refused a
// write, and an answer already delivered all get nothing: a frame cannot reach
// any of them, and the existing outcome is the right one. Everyone else gets
// the failure frame their protocol defines, and the stream is recorded as a
// local failure with no protocol terminal.
func (w *bridgeResponseWriter) failTruncatedStream() error {
	logger.LogError(w.c, common.LogText("protocol bridge: %s to %s stream ended without a conclusion", w.native, w.inbound))
	if w.clientLeft() || w.writeFailed() || w.deliveredTerminal() {
		return nil
	}
	status := w.streamStatus()
	switch w.inbound {
	case types.RelayFormatOpenAIResponses:
		// The one frame the Responses protocol defines for a stream that failed
		// after its first byte, the same one controller/relay_error_frame.go's
		// writeRelayErrorFrame writes. The converter's own Fail would also close
		// the text and the item, which claims the answer finished; this stream's
		// answer was cut short.
		if err := w.writeEventJSON("response.failed", gin.H{
			"type": "response.failed",
			"response": gin.H{
				"status": "failed",
				"error":  gin.H{"code": "server_error", "message": bridgeTruncatedStreamMessage},
			},
		}); err != nil {
			return err
		}
		status.MarkLocalFailure(string(types.ErrorCodeBadResponseBody), "server_error", http.StatusInternalServerError)
	case types.RelayFormatClaude:
		if err := w.writeEventJSON("error", dto.ClaudeResponse{
			Type:  "error",
			Error: types.ClaudeError{Type: "api_error", Message: bridgeTruncatedStreamMessage},
		}); err != nil {
			return err
		}
		status.MarkLocalFailure(string(types.ErrorCodeBadResponseBody), "api_error", http.StatusInternalServerError)
	case types.RelayFormatGemini:
		// Gemini's stream has no failure frame: a candidate carries an error
		// object instead of content, and a client that already read candidates
		// cannot be told the answer stopped. The stream is recorded as a local
		// failure and the terminal is withheld.
		status.MarkLocalFailure(string(types.ErrorCodeBadResponseBody), "api_error", http.StatusInternalServerError)
	case types.RelayFormatOpenAI:
		if err := w.writeDataJSON(gin.H{"error": gin.H{"message": bridgeTruncatedStreamMessage, "type": "server_error"}}); err != nil {
			return err
		}
		status.MarkLocalFailure(string(types.ErrorCodeBadResponseBody), "server_error", http.StatusInternalServerError)
	}
	return nil
}

// recordTerminalOutcome marks the stream completed or incomplete from the
// terminal event the converter wrote, and records that the client read it. The
// converter's own status is not read: this writer wrote the frames, so it is
// the one that knows they reached the client.
func (w *bridgeResponseWriter) recordTerminalOutcome(results []relayconvert.ResponseResult) {
	status := w.streamStatus()
	for _, result := range results {
		eventType := ""
		var response *dto.OpenAIResponsesResponse
		switch event := result.Value.(type) {
		case relayconvert.ChatToResponsesStreamEvent:
			eventType = event.Type
			response = event.Payload.Response
		case *relayconvert.ChatToResponsesStreamEvent:
			eventType = event.Type
			response = event.Payload.Response
		case *dto.ResponsesStreamResponse:
			eventType = event.Type
			response = event.Response
		}
		switch eventType {
		case "response.completed":
			status.MarkCompleted()
		case "response.incomplete":
			status.MarkIncomplete(incompleteReasonOf(response))
		default:
			continue
		}
		status.MarkDownstreamTerminalFlushed()
		return
	}
}

// incompleteReasonOf is the reason the converter recorded on the incomplete
// terminal, so the stream settles with the reason the upstream gave.
func incompleteReasonOf(response *dto.OpenAIResponsesResponse) string {
	if response == nil || response.IncompleteDetails == nil {
		return ""
	}
	return response.IncompleteDetails.Reason
}

func (w *bridgeResponseWriter) streamStatus() *relaycommon.StreamStatus {
	if w.info == nil {
		return nil
	}
	return w.info.StreamStatus
}

func (w *bridgeResponseWriter) clientLeft() bool {
	return w.c != nil && w.c.Request != nil && w.c.Request.Context().Err() != nil
}

func (w *bridgeResponseWriter) writeFailed() bool {
	if w.deliveryErr != nil {
		return true
	}
	status := w.streamStatus()
	return status != nil && status.Observation().CancelSource == relaycommon.StreamCancelSourceWriteError
}

func (w *bridgeResponseWriter) deliveredTerminal() bool {
	status := w.streamStatus()
	return status != nil && status.DeliveredTerminal()
}

func (w *bridgeResponseWriter) writeStreamValue(value any) error {
	switch chunk := value.(type) {
	case nil:
		return nil
	case *dto.ChatCompletionsStreamResponse:
		return w.writeDataJSON(chunk)
	case dto.ChatCompletionsStreamResponse:
		return w.writeDataJSON(&chunk)
	case *dto.ClaudeResponse:
		return w.writeEventJSON(chunk.Type, chunk)
	case dto.ClaudeResponse:
		return w.writeEventJSON(chunk.Type, &chunk)
	case *dto.GeminiChatResponse:
		return w.writeDataJSON(chunk)
	case dto.GeminiChatResponse:
		return w.writeDataJSON(&chunk)
	case *dto.ResponsesStreamResponse:
		return w.writeEventJSON(chunk.Type, chunk)
	case dto.ResponsesStreamResponse:
		return w.writeEventJSON(chunk.Type, &chunk)
	case relayconvert.ChatToResponsesStreamEvent:
		return w.writeEventJSON(chunk.Type, chunk.Payload)
	case *relayconvert.ChatToResponsesStreamEvent:
		return w.writeEventJSON(chunk.Type, chunk.Payload)
	default:
		logger.LogDebug(w.c, "protocol bridge: unsupported converted chunk %T", value)
		return nil
	}
}

func (w *bridgeResponseWriter) writeDataJSON(value any) error {
	encoded, err := common.Marshal(value)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: marshal stream chunk: %s", err.Error()))
		return nil
	}
	return w.writeFrame("data: " + string(encoded))
}

func (w *bridgeResponseWriter) writeEventJSON(eventType string, value any) error {
	encoded, err := common.Marshal(value)
	if err != nil {
		logger.LogError(w.c, common.LogText("protocol bridge: marshal stream chunk: %s", err.Error()))
		return nil
	}
	return w.writeFrame("event: " + eventType + "\ndata: " + string(encoded))
}

func (w *bridgeResponseWriter) writeFrame(payload string) error {
	return w.writeRawFrame([]byte(payload))
}

// writeRawFrame commits the stream header on the first frame and writes one SSE
// frame, so a keepalive writer installed underneath is stopped by the first
// real write exactly as it is on the native paths.
//
// A comment-only frame (the keepalive heartbeat) is held back until something
// commits the answer: writing it now would commit the seeded 200 before the
// handler can report a failure, which is what let a heartbeat followed by a
// preprint error reach the client as a success.
func (w *bridgeResponseWriter) writeRawFrame(frame []byte) error {
	if !w.committed && !w.statusSet && len(sseDataPayloads(frame)) == 0 {
		w.pending = append(w.pending, append([]byte(nil), frame...))
		return nil
	}
	w.commit(w.status)
	if err := w.flushPending(); err != nil {
		return err
	}
	return w.writeSSEFrame(frame)
}

// flushPending writes the comment-only frames held back before the answer was
// committed.
func (w *bridgeResponseWriter) flushPending() error {
	pending := w.pending
	w.pending = nil
	for _, frame := range pending {
		if err := w.writeSSEFrame(frame); err != nil {
			return err
		}
	}
	return nil
}

// writeSSEFrame writes one frame and its blank-line terminator.
func (w *bridgeResponseWriter) writeSSEFrame(frame []byte) error {
	if len(frame) == 0 {
		return nil
	}
	if _, err := w.ResponseWriter.Write(frame); err != nil {
		return err
	}
	_, err := w.ResponseWriter.Write([]byte("\n\n"))
	return err
}
