package gemini

import (
	"errors"
	"fmt"
	"io"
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
	"github.com/tidwall/gjson"
)

func GeminiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	logger.LogDebug(c, "Gemini responses response body: %s", responseBody)

	var geminiResponse dto.GeminiChatResponse
	if err := common.Unmarshal(responseBody, &geminiResponse); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	info.ObserveResponseModel(gjson.GetBytes(responseBody, "modelVersion").Str)
	var grounding geminiGroundingCounter
	grounding.observe(&geminiResponse)
	grounding.commit(info)
	countGeminiBillableFunctionCalls(info, &geminiResponse)
	if len(geminiResponse.Candidates) == 0 {
		usage := buildUsageFromGeminiResponse(c, info, &geminiResponse)
		if geminiResponse.PromptFeedback != nil && geminiResponse.PromptFeedback.BlockReason != nil {
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_block_reason=%s", *geminiResponse.PromptFeedback.BlockReason))
			return &usage, types.NewOpenAIError(
				errors.New("request blocked by Gemini API: "+*geminiResponse.PromptFeedback.BlockReason),
				types.ErrorCodePromptBlocked,
				http.StatusBadRequest,
			)
		}
		common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "gemini_empty_candidates")
		return &usage, types.NewOpenAIError(
			errors.New("empty response from Gemini API"),
			types.ErrorCodeEmptyResponse,
			http.StatusInternalServerError,
		)
	}

	usage := buildUsageFromGeminiResponse(c, info, &geminiResponse)

	convertResult, err := service.ConvertResponse(c, info, types.RelayFormatOpenAIResponses, &geminiResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	responsesResp, ok := convertResult.Value.(*dto.OpenAIResponsesResponse)
	if !ok {
		return nil, types.NewOpenAIError(fmt.Errorf("expected OpenAI responses response, got %T", convertResult.Value), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if responseID := helper.GetResponseID(c); responseID != "" {
		responsesResp.ID = responseID
	}
	responsesResp.Model = info.UpstreamModelName
	responsesResp.Usage = relayconvert.UsageFromChatUsage(&usage)

	responseBody, err = common.Marshal(responsesResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}
	service.IOCopyBytesGracefully(c, resp, responseBody)
	return &usage, nil
}

func GeminiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	responseID := helper.GetResponseID(c)
	created := common.GetTimestamp()
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatGemini, types.RelayFormatOpenAIResponses, relayconvert.ResponseStreamOptions{
		ID:                 responseID,
		Model:              info.UpstreamModelName,
		Created:            created,
		EmitSequenceNumber: true,
	})
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	hostedBridge := relayconvert.NewGeminiHostedStreamBridge()
	var streamErr *types.NewAPIError
	var writeErr error

	sendEvent := func(event relayconvert.ChatToResponsesStreamEvent) bool {
		data, err := common.Marshal(event.Payload)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: event.Type}, string(data)); err != nil {
			writeErr = err
			if info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
			}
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
	sendChunk := func(chunk *dto.GeminiChatResponse) bool {
		results, err := service.ConvertStreamResponseChunk(c, info, state, chunk)
		if err != nil {
			if failResponsesStream(err) {
				return false
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			return false
		}
		for _, result := range results {
			event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
			if !ok {
				streamErr = types.NewOpenAIError(fmt.Errorf("expected OAI responses stream event, got %T", result.Value), types.ErrorCodeBadResponse, http.StatusInternalServerError)
				return false
			}
			if !sendEvent(event) {
				return false
			}
		}
		return true
	}

	usage, streamAPIError := geminiStreamHandler(c, info, resp, func(_ string, geminiResponse *dto.GeminiChatResponse) bool {
		hostedBridge.Observe(geminiResponse)
		return sendChunk(geminiResponse)
	})
	status := info.StreamStatus
	// The upstream's own conclusion and the client's delivery are different
	// facts here: the frame that carries the conclusion on this protocol,
	// response.completed, is written below by the finalize, after the scanner
	// has closed. A stream whose upstream ended the answer can therefore still
	// owe the client its terminal frame, and a write failure at that point
	// leaves the client without one.
	concluded := upstreamConcluded(status)
	delivered := func() bool { return status.DeliveredTerminal() }
	// failureError is the error a stopped frame write leaves behind: the
	// writer's error when the writer is what stopped it, and the conversion
	// error otherwise.
	failureError := func() *types.NewAPIError {
		if writeErr != nil {
			return types.NewOpenAIError(writeErr, types.ErrorCodeBadResponse, http.StatusInternalServerError)
		}
		if streamErr != nil {
			return streamErr
		}
		return types.NewOpenAIError(errors.New("gemini responses stream stopped without an error"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	// clientLeft reports whether the client's own request context ended. It is
	// the only fact that says the client left: the end reason cannot, because
	// the scanner records eof before a failed write is seen and SetEndReason is
	// first-wins. Nothing written after this point can reach the client, so the
	// write failure is not this request's result: the upstream did the work and
	// the reservation settles at what it produced.
	clientLeft := func() bool {
		return c.Request != nil && c.Request.Context().Err() != nil
	}

	if streamAPIError != nil {
		if delivered() {
			logger.LogWarn(c, "Gemini responses stream failed after the delivered terminal frame: %s", streamAPIError.Error())
			return usage, nil
		}
		if concluded {
			// The upstream ended the answer and only the transport broke after
			// it. The answer is still written below, so the failure is logged
			// and not written over it as response.failed.
			logger.LogWarn(c, "Gemini responses stream broke after the upstream concluded the answer: %s", streamAPIError.Error())
		} else {
			if failResponsesStream(streamAPIError) {
				if writeErr != nil {
					// The failure event did not reach the client either, so it
					// read neither a completion nor a failure. A client that
					// left cannot read it in any case: the reservation settles
					// at the usage the upstream produced.
					if clientLeft() {
						logger.LogWarn(c, "Gemini responses stream write failed after the client left: %s", failureError().Error())
						return usage, nil
					}
					return nil, failureError()
				}
				if streamErr == nil {
					return usage, nil
				}
			}
			return usage, streamAPIError
		}
	}

	// A failed write before the client read the conclusion means it can no
	// longer receive the rest of the answer, the terminal frame included, so
	// the request fails instead of settling as a delivered one — unless the
	// client itself left, in which case the failure is the hang-up it caused.
	if writeErr != nil {
		if delivered() {
			logger.LogWarn(c, "Gemini responses stream write failed after the delivered terminal frame: %s", writeErr.Error())
			return usage, nil
		}
		if clientLeft() {
			logger.LogWarn(c, "Gemini responses stream write failed after the client left: %s", writeErr.Error())
			return usage, nil
		}
		logger.LogWarn(c, "Gemini responses stream write failed before the frame that ends the answer reached the client: %s", writeErr.Error())
		return nil, failureError()
	}

	if status != nil && !status.IsNormalEnd() {
		if !concluded {
			if status.EndReason() != relaycommon.StreamEndReasonClientGone {
				failResponsesStream(fmt.Errorf("gemini stream ended unexpectedly: %s", status.Summary()))
			}
			return usage, nil
		}
		// The transport broke after the upstream concluded the answer. The
		// client read no terminal frame yet, so the answer is still written.
		logger.LogWarn(c, "Gemini responses stream broke before the terminal frame was written: %s", status.Summary())
	}

	if streamErr != nil {
		if delivered() {
			logger.LogWarn(c, "Gemini responses stream conversion failed after the delivered terminal frame: %s", streamErr.Error())
			return usage, nil
		}
		if !concluded {
			return nil, streamErr
		}
		logger.LogWarn(c, "Gemini responses stream conversion failed after the upstream concluded the answer: %s", streamErr.Error())
	}

	hostedEvents, err := hostedBridge.Finalize(state)
	if err != nil {
		if delivered() {
			logger.LogWarn(c, "Gemini responses finalize failed after the delivered terminal frame: %s", err.Error())
			return usage, nil
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	for _, event := range hostedEvents {
		if !sendEvent(event) {
			writeFailure := failureError()
			if delivered() {
				logger.LogWarn(c, "Gemini responses stream write failed after the delivered terminal frame: %s", writeFailure.Error())
				return usage, nil
			}
			if clientLeft() {
				logger.LogWarn(c, "Gemini responses stream write failed after the client left: %s", writeFailure.Error())
				return usage, nil
			}
			return nil, writeFailure
		}
	}

	if usage != nil {
		state.SetUsage(usage)
	}
	finalResults, err := service.FinalizeStreamResponse(c, info, state)
	if err != nil {
		if delivered() {
			logger.LogWarn(c, "Gemini responses stream could not be finalized after the delivered terminal frame: %s", err.Error())
			return usage, nil
		}
		if failResponsesStream(err) {
			if clientLeft() {
				logger.LogWarn(c, "Gemini responses stream write failed after the client left: %s", failureError().Error())
				return usage, nil
			}
			return usage, failureError()
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	for _, result := range finalResults {
		event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
		if !ok {
			return nil, types.NewOpenAIError(fmt.Errorf("expected OAI responses stream event, got %T", result.Value), types.ErrorCodeBadResponse, http.StatusInternalServerError)
		}
		if !sendEvent(event) {
			writeFailure := failureError()
			if delivered() {
				logger.LogWarn(c, "Gemini responses stream write failed after the delivered terminal frame: %s", writeFailure.Error())
				return usage, nil
			}
			if clientLeft() {
				logger.LogWarn(c, "Gemini responses stream write failed after the client left: %s", writeFailure.Error())
				return usage, nil
			}
			// The frame that ends the answer did not reach the client, and no
			// failure event followed it: the request fails and is refunded.
			return nil, writeFailure
		}
	}
	return usage, nil
}
