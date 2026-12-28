package claude

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/logger"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
)

func ClaudeResponsesStreamHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	responseID := helper.GetResponseID(c)
	created := common.GetTimestamp()
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatClaude, types.RelayFormatOpenAIResponses, relayconvert.ResponseStreamOptions{
		ID:                 responseID,
		Model:              info.UpstreamModelName,
		Created:            created,
		EmitSequenceNumber: true,
	})
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	hostedBridge := relayconvert.NewClaudeHostedStreamBridge(info.ConvOptions())

	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   responseID,
		Created:      created,
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	var streamErr *types.NewAPIError
	// streamFailed means a Responses-native terminal error was sent successfully.
	// In that case the scanner stops without a transport error and the partial
	// upstream usage remains billable.
	streamFailed := false

	sendResponsesEvent := func(eventType string, payload dto.ResponsesStreamResponse) bool {
		payload.Type = eventType
		data, err := common.Marshal(payload)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: eventType}, string(data)); err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			return false
		}
		return true
	}
	sendResult := func(result relayconvert.ResponseResult) bool {
		event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
		if !ok {
			streamErr = types.NewOpenAIError(
				fmt.Errorf("expected OpenAI Responses stream event, got %T", result.Value),
				types.ErrorCodeBadResponse,
				http.StatusInternalServerError,
			)
			return false
		}
		return sendResponsesEvent(event.Type, event.Payload)
	}
	failResponsesStream := func(err error) bool {
		failureResults, handled := state.FailResponsesStream("server_error", err.Error(), "")
		if !handled {
			return false
		}
		for _, result := range failureResults {
			// FailResponsesStream includes a generic error followed by the typed
			// terminal. The Responses protocol carries the error on the terminal.
			if event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent); ok && event.Type == "error" {
				continue
			}
			if !sendResult(result) {
				return true
			}
		}
		// The response.failed event is the protocol terminal of this bridge, so
		// the strict stream that ends on one is not also reported as missing
		// its terminal. A failure the bridge could not write keeps the stream
		// ended by the write itself.
		info.StreamStatus.MarkProtocolFailure("", "", 0)
		streamFailed = true
		return true
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var claudeResponse dto.ClaudeResponse
		if err := common.UnmarshalJsonStr(data, &claudeResponse); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal Claude stream event: %s", err.Error()))
			if failResponsesStream(err) {
				// A nil streamErr here is intentional: the protocol-level failure
				// event was delivered, so only the scanner needs to stop.
				sr.Stop(streamErr)
				return
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			sr.Stop(streamErr)
			return
		}
		if claudeError := claudeResponse.GetClaudeError(); claudeError != nil && claudeError.Type != "" {
			if failResponsesStream(fmt.Errorf("%s", claudeError.Message)) {
				sr.Stop(streamErr)
				return
			}
			streamErr = types.WithClaudeError(*claudeError, claudeEnvelopeStatusCode(resp))
			sr.Stop(streamErr)
			return
		}

		if claudeResponse.StopReason != "" {
			maybeMarkClaudeRefusal(c, info, claudeResponse.StopReason)
		}
		if claudeResponse.Delta != nil && claudeResponse.Delta.StopReason != nil {
			maybeMarkClaudeRefusal(c, info, *claudeResponse.Delta.StopReason)
		}
		if claudeResponse.Type == "message_stop" {
			info.StreamStatus.MarkCompleted()
		}
		if claudeResponse.Type == "message_start" && claudeResponse.Message != nil {
			info.ObserveResponseModel(claudeResponse.Message.Model)
			info.UpstreamModelName = claudeResponse.Message.Model
		}
		FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo)
		countClaudeStreamBillableTools(info, &claudeResponse)
		hostedEvents, outcome, err := hostedBridge.Convert(&claudeResponse, state)
		if err != nil {
			if failResponsesStream(err) {
				sr.Stop(streamErr)
				return
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			sr.Stop(streamErr)
			return
		}
		for _, event := range hostedEvents {
			if !sendResponsesEvent(event.Type, event.Payload) {
				sr.Stop(streamErr)
				return
			}
		}
		if outcome == relayconvert.ClaudeHostedStreamTerminated {
			// The bridge already sent error and response.failed and marked the
			// state finalized. Continuing the scan would emit content after the
			// terminal failure and no finalize could close it a second time.
			// The stop error must be a real one: StreamResult.Error returns at
			// once for nil, so the failed stream would reach the request log,
			// the request policy, the upstream health samples and the model
			// rate limiter as a success. A typed nil *NewAPIError is the other
			// trap: it survives `err == nil` and panics in errors.As →
			// ToOpenAIError, so this is an ordinary *NewAPIError carrying the
			// policy rejection.
			streamFailed = true
			sr.Stop(types.NewOpenAIError(
				errors.New("hosted tool block is not representable in Responses"),
				types.ErrorCodeBadResponse,
				http.StatusInternalServerError,
			))
			return
		}
		if outcome == relayconvert.ClaudeHostedStreamDropped {
			return
		}

		results, err := service.ConvertStreamResponseChunk(c, info, state, &claudeResponse)
		if err != nil {
			if failResponsesStream(err) {
				sr.Stop(streamErr)
				return
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			sr.Stop(streamErr)
			return
		}
		for _, result := range results {
			if !sendResult(result) {
				sr.Stop(streamErr)
				return
			}
		}
	}, helper.WithProtocolTerminalRequired())
	if streamErr != nil {
		return nil, streamErr
	}
	if streamFailed {
		// The upstream's error event ends the answer just as a truncation does.
		// Its usage is the same partial number, so an error after content is
		// completed the same way, and settling it at the start event's tokens
		// would under-bill the answer the client read.
		//
		// A stream the upstream refused before it produced anything is the
		// other shape: completing its usage would fill in the prompt estimate
		// and charge a request that was never served. The guard therefore keeps
		// the usage the upstream reported rather than adding to it, and what
		// that leaves depends on whether the upstream reported anything at all.
		// A stream refused before any event stated usage carries no billing
		// usage, so it settles at zero. A stream refused after its start event
		// keeps the counters that event reported and settles at them, which is
		// what master charges for the same stream. The guard only stops the
		// estimate from being filled in; it never zeroes a usage that was
		// stated.
		if info.StreamStatus.OutputDelivered() {
			completeClaudeStreamUsage(c, info, claudeInfo)
		}
		return claudeInfo.Usage, nil
	}

	// A stream that stopped before message_stop was cut short: the terminal the
	// protocol promised never arrived, and finalizing would write a
	// response.completed the upstream never sent. The bridge closes it the way
	// it closes an upstream error event, with response.failed written into the
	// still-open stream, and settles what the upstream produced. A result the
	// upstream announced is already closed above, a client that left reads no
	// frame, and a stream whose writes are failing cannot carry one.
	if claudeResponsesStreamTruncated(c, info.StreamStatus) {
		if failure := service.EmptyStreamRefusal(c, info); failure != nil {
			return nil, failure
		}
		// The usage the upstream reported when it opened the stream is not the
		// usage of the answer it sent before it stopped. The completion this
		// step fills in is what the stream is settled with, so skipping it
		// would bill a truncated answer at its start event's tokens or at zero,
		// and a zero settles as a refund of the whole reservation.
		completeClaudeStreamUsage(c, info, claudeInfo)
		failResponsesStream(errors.New(claudeTruncatedStreamMessage))
		return claudeInfo.Usage, nil
	}

	if failure := HandleStreamFinalResponse(c, info, claudeInfo); failure != nil {
		return nil, failure
	}
	openAIUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
	state.SetUsage(&openAIUsage)
	finalResults, err := service.FinalizeStreamResponse(c, info, state)
	if err != nil {
		if failResponsesStream(err) {
			return claudeInfo.Usage, streamErr
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	for _, result := range finalResults {
		if !sendResult(result) {
			return nil, streamErr
		}
	}
	return claudeInfo.Usage, nil
}

// claudeTruncatedStreamMessage names a Claude stream that closed before the
// message_stop ending it.
const claudeTruncatedStreamMessage = "claude stream ended without its terminal event"

// claudeResponsesStreamTruncated reports whether the bridge must close the
// stream itself. A stream that delivered its protocol terminal, announced a
// result of its own, or was ended by the client needs no frame; neither does
// one whose writes already failed, because another write would fail the same
// way.
func claudeResponsesStreamTruncated(c *gin.Context, status *relaycommon.StreamStatus) bool {
	if status == nil || !status.MissingTerminal() {
		return false
	}
	// The client's context is the one fact that says it left: the scanner
	// records client_gone from that same context being done, so the end reason
	// adds nothing here.
	if c.Request.Context().Err() != nil {
		return false
	}
	if status.Observation().CancelSource == relaycommon.StreamCancelSourceWriteError {
		return false
	}
	switch relaycommon.ResponseOutcome(status.ResponseOutcome()) {
	case relaycommon.ResponseOutcomeFailed, relaycommon.ResponseOutcomeIncomplete, relaycommon.ResponseOutcomeCancelled:
		// The upstream announced how the answer ended, so the client was told.
		return false
	}
	return true
}
