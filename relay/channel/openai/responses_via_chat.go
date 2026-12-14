package openai

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func OaiChatToResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}

	var chatResp dto.OpenAITextResponse
	if err := common.Unmarshal(body, &chatResp); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := chatResp.GetOpenAIError(); dto.NamesAnUpstreamError(oaiError) {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	info.ObserveResponseModel(chatResp.Model)
	if responseID := helper.GetResponseID(c); responseID != "" {
		chatResp.Id = responseID
	}
	convertResult, err := service.ConvertResponse(c, info, types.RelayFormatOpenAIResponses, &chatResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	responsesResp, ok := convertResult.Value.(*dto.OpenAIResponsesResponse)
	if !ok {
		return nil, types.NewOpenAIError(fmt.Errorf("expected OpenAI responses response, got %T", convertResult.Value), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	usage := convertResult.Usage
	if usage == nil || usage.TotalTokens == 0 {
		text := service.ExtractOutputTextFromResponses(responsesResp)
		usage = service.ResponseText2Usage(c, text, info.UpstreamModelName, info.GetEstimatePromptTokens())
		responsesResp.Usage = relayconvert.UsageFromChatUsage(usage)
	}

	responseBody, err := common.Marshal(responsesResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)
	return usage, nil
}

func OaiChatToResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)

	responseID := helper.GetResponseID(c)
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, relayconvert.ResponseStreamOptions{
		ID:                 responseID,
		Model:              info.UpstreamModelName,
		EmitSequenceNumber: true,
	})
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	streamErr := (*types.NewAPIError)(nil)
	// upstreamFailure is the upstream or conversion failure the client was
	// told about with response.failed.
	var upstreamFailure *types.NewAPIError
	// sawChunkFinishReason records that a chunk named the ending with
	// finish_reason. A chat upstream can instead name it with the [DONE]
	// marker, which the scanner consumes itself and never hands to this
	// callback, so that fact is read from the stream status after the scan.
	// Without either fact the stream closed mid-answer, and finalizing would
	// report a completion the upstream never sent.
	//
	// The callback runs on the scanner's handler goroutine; the field is read
	// after StreamScannerHandler returns, which joins every stream goroutine
	// through its WaitGroup, so the write happens before the read.
	sawChunkFinishReason := false

	sendEvent := func(event relayconvert.ChatToResponsesStreamEvent) bool {
		data, err := common.Marshal(event.Payload)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: event.Type}, string(data)); err != nil {
			// When the client went away the upstream already produced output,
			// so the stream stops and settles normally instead of failing; any
			// other write error stays a server error.
			if c.Request.Context().Err() != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
				return false
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			return false
		}
		return true
	}
	failResponsesStream := func(err error) bool {
		failureResults, handled := state.FailResponsesStream("server_error", err.Error(), "")
		if !handled {
			return false
		}
		for _, result := range failureResults {
			event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
			if !ok {
				streamErr = types.NewOpenAIError(fmt.Errorf("expected OAI responses stream event, got %T", result.Value), types.ErrorCodeBadResponse, http.StatusInternalServerError)
				return true
			}
			if !sendEvent(event) {
				return true
			}
		}
		return true
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if streamErr != nil {
			stopStream(sr, streamErr)
			return
		}

		var errorResp dto.OpenAITextResponse
		if err := common.UnmarshalJsonStr(data, &errorResp); err == nil {
			if oaiError := errorResp.GetOpenAIError(); dto.NamesAnUpstreamError(oaiError) {
				if failResponsesStream(fmt.Errorf("%s", oaiError.Message)) {
					// The client got response.failed, so the request is never
					// retried; the recorded error keeps the stream failed.
					upstreamFailure = types.WithOpenAIError(*oaiError, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
					sr.Stop(upstreamFailure)
					return
				}
				streamErr = types.WithOpenAIError(*oaiError, resp.StatusCode)
				stopStream(sr, streamErr)
				return
			}
		}

		var chunk dto.ChatCompletionsStreamResponse
		if err := common.UnmarshalJsonStr(data, &chunk); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal chat stream response: %s", err.Error()))
			if failResponsesStream(err) {
				upstreamFailure = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
				sr.Stop(upstreamFailure)
				return
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			stopStream(sr, streamErr)
			return
		}

		info.ObserveResponseModel(chunk.Model)
		for _, choice := range chunk.Choices {
			if choice.FinishReason != nil && strings.TrimSpace(*choice.FinishReason) != "" {
				sawChunkFinishReason = true
			}
		}
		results, err := service.ConvertStreamResponseChunk(c, info, state, &chunk)
		if err != nil {
			if failResponsesStream(err) {
				upstreamFailure = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
				sr.Stop(upstreamFailure)
				return
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			stopStream(sr, streamErr)
			return
		}
		for _, result := range results {
			event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
			if !ok {
				streamErr = types.NewOpenAIError(fmt.Errorf("expected OAI responses stream event, got %T", result.Value), types.ErrorCodeBadResponse, http.StatusInternalServerError)
				stopStream(sr, streamErr)
				return
			}
			if !sendEvent(event) {
				stopStream(sr, streamErr)
				return
			}
		}
	}, helper.WithFirstResponsePredicate(hasOpenAIStreamOutput))

	if streamErr != nil {
		return nil, streamErr
	}

	usage := state.Usage()
	noUpstreamUsage := usage == nil || usage.TotalTokens == 0
	if upstreamFailure != nil && noUpstreamUsage && state.UsageText() == "" {
		// The stream failed before any output reached the client, which
		// already received response.failed: the request is not charged.
		return nil, upstreamFailure
	}
	if noUpstreamUsage {
		usage = service.ResponseText2Usage(c, state.UsageText(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		state.SetUsage(usage)
	}
	if info.StreamStatus.EndReason() == relaycommon.StreamEndReasonClientGone {
		return usage, nil
	}

	// A chat stream that closed without naming an ending was cut mid-answer: the
	// converted state still reads completed, so finalizing would tell the client
	// the answer ended normally. The upstream names its ending on a chunk's
	// finish_reason or with the [DONE] marker; the lane accepts either, and the
	// marker is the one the scanner records itself. The lane closes a stream
	// that named neither the way the native Responses lane closes a stream
	// missing its terminal, with response.failed written into the still-open
	// stream, and still settles the usage it received.
	if chatStreamTruncated(c, info.StreamStatus, sawChunkFinishReason) {
		// The client reads the failure frame for every stream the scan cut
		// short: the converted state is still open, so no other path writes it.
		// A stream the scan already failed had its frame written there, and this
		// call is a no-op for it.
		failResponsesStream(errors.New(chatToResponsesTruncatedStreamMessage))
		// A stream the scan already judged an error keeps that judgement: the
		// upstream's error frame, a frame the relay could not read, a
		// conversion error, the idle timeout, a panic. Its code and type are
		// what classify the request — an over-long context is not a channel
		// failure — and MarkFailed overwrites both. Its end line also reached
		// ERR already, from the same verdict read here: IncompleteEnd is the
		// predicate the scanner logged the stream with, so a stream it called an
		// error gets neither a second record nor a second line naming a
		// truncation it did not have.
		if !info.StreamStatus.IncompleteEnd() {
			// The failure is recorded whether or not the frame could still be
			// written: a failed write already left the stream failed, and a stream
			// the relay itself cut short must not read as clean. MarkFailed is not a
			// delivery claim here — DeliveredTerminal stays false for a failed
			// outcome, and this lane declares no protocol terminal of its own.
			info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponseBody), "server_error", http.StatusInternalServerError)
			// The scanner wrote its own end line before this decision and from the
			// pre-scan verdict, so for this shape that line reads as a clean end.
			// This one names the failure the consume log, the request policy and
			// the health sample settle on, so the request is greppable at ERR like
			// every other failed stream.
			logger.LogError(c, common.LogText("%s: %s, %s", chatToResponsesTruncatedStreamLog, chatToResponsesTruncatedStreamMessage, info.StreamStatus.Summary()))
		}
		return usage, nil
	}

	finalResults, err := service.FinalizeStreamResponse(c, info, state)
	if err != nil {
		if failResponsesStream(err) {
			return usage, streamErr
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	for _, result := range finalResults {
		event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
		if !ok {
			return nil, types.NewOpenAIError(fmt.Errorf("expected OAI responses stream event, got %T", result.Value), types.ErrorCodeBadResponse, http.StatusInternalServerError)
		}
		if !sendEvent(event) {
			if streamErr != nil {
				return nil, streamErr
			}
			return usage, nil
		}
		recordBridgedTerminal(info, event)
	}

	return usage, nil
}

// stopStream ends a converted stream from the scanner callback. A nil
// streamErr (the stream stops because the client went away) must reach
// StreamResult.Stop as an untyped nil; a typed nil *NewAPIError is a non-nil
// error that StreamResult would record as a failure and dereference.
func stopStream(sr *helper.StreamResult, streamErr *types.NewAPIError) {
	if streamErr == nil {
		sr.Stop(nil)
		return
	}
	sr.Stop(streamErr)
}

// chatToResponsesTruncatedStreamMessage names a chat stream that closed before
// the upstream named its ending, on a chunk's finish_reason or with [DONE].
const chatToResponsesTruncatedStreamMessage = "chat stream ended without a finish reason or [DONE]"

// chatToResponsesTruncatedStreamLog names the post-scan error line this lane
// writes for that stream. The scanner writes its own end line before this
// lane decides the truncation, so that line carries the pre-scan verdict; this
// one carries the verdict the consume log, the request policy and the health
// sample settle on.
const chatToResponsesTruncatedStreamLog = "responses stream cut short after the scan"

// chatStreamTruncated reports whether the bridged stream stopped before the
// chat upstream named an ending. A chat upstream names it one of two ways: on a
// chunk's finish_reason, which the scan callback sees, or with the [DONE]
// marker, which the scanner consumes itself and records as the done end reason.
// Reading only the marker would call a finish_reason stream truncated, and
// reading only the callback's flag would call every marker-only stream
// truncated, so the determination needs both facts. A client that left reads no
// frame, and a stream whose own writes already failed cannot carry another one.
func chatStreamTruncated(c *gin.Context, status *relaycommon.StreamStatus, sawChunkFinishReason bool) bool {
	if sawChunkFinishReason {
		return false
	}
	if status != nil && status.EndReason() == relaycommon.StreamEndReasonDone {
		return false
	}
	if c.Request.Context().Err() != nil {
		return false
	}
	if status != nil && status.Observation().CancelSource == relaycommon.StreamCancelSourceWriteError {
		return false
	}
	return true
}

// recordBridgedTerminal records on the stream status the outcome of the terminal
// the bridge wrote. The scanner observes the chat frames, which carry no
// Responses terminal, so this is the only place the status learns whether the
// answer completed or was capped; the frame's delivery is recorded by the write
// helper that sends it.
func recordBridgedTerminal(info *relaycommon.RelayInfo, event relayconvert.ChatToResponsesStreamEvent) {
	if info == nil || info.StreamStatus == nil {
		return
	}
	switch event.Type {
	case "response.completed":
		info.StreamStatus.MarkCompleted()
	case "response.incomplete":
		reason := ""
		if event.Payload.Response != nil && event.Payload.Response.IncompleteDetails != nil {
			reason = event.Payload.Response.IncompleteDetails.Reason
		}
		info.StreamStatus.MarkIncomplete(reason)
	}
}
