package gemini

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/relay/channel/openai"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func responseGeminiChat2OpenAI(c *gin.Context, response *dto.GeminiChatResponse) *dto.OpenAITextResponse {
	return relayconvert.ResponseGeminiChat2OpenAI(helper.GetResponseID(c), common.GetTimestamp(), response)
}

func streamResponseGeminiChat2OpenAI(geminiResponse *dto.GeminiChatResponse) (*dto.ChatCompletionsStreamResponse, bool) {
	return relayconvert.StreamResponseGeminiChat2OpenAI(geminiResponse)
}

func handleStream(c *gin.Context, info *relaycommon.RelayInfo, resp *dto.ChatCompletionsStreamResponse) error {
	streamData, err := common.Marshal(resp)
	if err != nil {
		return fmt.Errorf("failed to marshal stream response: %w", err)
	}
	data := string(streamData)
	if info.RelayFormat == types.RelayFormatOpenAI {
		// A chat client reads usage from the final usage chunk alone, so the
		// copy an upstream frame may carry is removed before it is forwarded;
		// the wiring below writes that chunk once, under stream_options.
		data = openai.StreamDataWithoutUsage(data)
	}
	err = openai.HandleStreamFormat(c, info, data, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent)
	if err != nil {
		return fmt.Errorf("failed to handle stream format: %w", err)
	}
	return nil
}

// handleFinalStream sends the last frame. containStreamUsage says the client
// already received this response's usage on an earlier chunk, so the final
// usage chunk must not repeat it.
func handleFinalStream(c *gin.Context, info *relaycommon.RelayInfo, resp *dto.ChatCompletionsStreamResponse, containStreamUsage bool) error {
	streamData, err := common.Marshal(resp)
	if err != nil {
		return fmt.Errorf("failed to marshal stream response: %w", err)
	}
	return openai.HandleFinalResponse(c, info, string(streamData), resp.Id, resp.Created, resp.Model, resp.GetSystemFingerprint(), resp.Usage, containStreamUsage)
}

func GeminiChatStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	id := helper.GetResponseID(c)
	createAt := common.GetTimestamp()
	finishReason := constant.FinishReasonStop
	toolCallIndexByChoice := make(map[int]map[string]int)
	nextToolCallIndexByChoice := make(map[int]int)

	usage, err := geminiStreamHandler(c, info, resp, func(data string, geminiResponse *dto.GeminiChatResponse) bool {
		response, _ := streamResponseGeminiChat2OpenAI(geminiResponse)

		response.Id = id
		response.Created = createAt
		response.Model = info.UpstreamModelName
		isToolCall := response.IsToolCall()
		if isToolCall {
			finishReason = constant.FinishReasonToolCalls
		}
		if info.RelayFormat == types.RelayFormatClaude {
			// Claude ends on message_delta.delta.stop_reason, and the converter takes
			// it from the last chunk carrying a finish reason. A tool turn's STOP
			// frame holds no call of its own, so a `stop` there would overwrite the
			// tool_calls the call frame recorded and the turn would end as end_turn,
			// which ends an Anthropic agent loop. Clear the reason on the call frame
			// and on the turn's STOP frames; a truncation or a safety block keeps its
			// own reason.
			for choiceIdx := range response.Choices {
				choice := &response.Choices[choiceIdx]
				if isToolCall || (finishReason == constant.FinishReasonToolCalls && choice.FinishReason != nil && *choice.FinishReason == constant.FinishReasonStop) {
					choice.FinishReason = nil
				}
			}
		} else if response.IsFinished() && finishReason == constant.FinishReasonToolCalls {
			// A turn that called a tool ends on tool_calls, even when the frame
			// that ends it reports STOP without a call part of its own. A
			// truncation or a safety block keeps its own reason.
			for choiceIdx := range response.Choices {
				if reason := response.Choices[choiceIdx].FinishReason; reason != nil && *reason == constant.FinishReasonStop {
					response.Choices[choiceIdx].FinishReason = &finishReason
				}
			}
		}
		for choiceIdx := range response.Choices {
			choiceKey := response.Choices[choiceIdx].Index
			for toolIdx := range response.Choices[choiceIdx].Delta.ToolCalls {
				tool := &response.Choices[choiceIdx].Delta.ToolCalls[toolIdx]
				if tool.ID == "" {
					continue
				}
				m := toolCallIndexByChoice[choiceKey]
				if m == nil {
					m = make(map[string]int)
					toolCallIndexByChoice[choiceKey] = m
				}
				if idx, ok := m[tool.ID]; ok {
					tool.SetIndex(idx)
					continue
				}
				idx := nextToolCallIndexByChoice[choiceKey]
				nextToolCallIndexByChoice[choiceKey] = idx + 1
				m[tool.ID] = idx
				tool.SetIndex(idx)
			}
		}

		logger.LogDebug(c, "info.SendResponseCount = %d", info.SendResponseCount)
		if info.SendResponseCount == 0 {
			// send first response
			emptyResponse := helper.GenerateStartEmptyResponse(id, createAt, info.UpstreamModelName, nil)
			// Claude message_start is emitted from this first OpenAI chunk and
			// carries the upstream usage of the frame that opened the stream.
			// The chat lane reads usage from the frame below instead, so the
			// start chunk never repeats it there.
			if info.RelayFormat == types.RelayFormatClaude {
				emptyResponse.Usage = response.Usage
			}
			if response.IsToolCall() {
				if len(emptyResponse.Choices) > 0 && len(response.Choices) > 0 {
					toolCalls := response.Choices[0].Delta.ToolCalls
					copiedToolCalls := make([]dto.ToolCallResponse, len(toolCalls))
					for idx := range toolCalls {
						copiedToolCalls[idx] = toolCalls[idx]
						copiedToolCalls[idx].Function.Arguments = ""
					}
					emptyResponse.Choices[0].Delta.ToolCalls = copiedToolCalls
				}
				finishReason = constant.FinishReasonToolCalls
				err := handleStream(c, info, emptyResponse)
				if err != nil {
					// A write that failed ends the answer's delivery: reporting it
					// lets geminiStreamHandler decide whether the client already read
					// the frame that concluded it, and otherwise fails the request.
					logger.LogError(c, err.Error())
					return false
				}

				response.ClearToolCalls()
				if response.IsFinished() {
					response.Choices[0].FinishReason = nil
				}
			} else {
				err := handleStream(c, info, emptyResponse)
				if err != nil {
					logger.LogError(c, err.Error())
					return false
				}
			}
		}

		err := handleStream(c, info, response)
		if err != nil {
			logger.LogError(c, err.Error())
			return false
		}
		return true
	})

	// The delivery fact is read once, before anything can rewrite the outcome:
	// MarkFailed below clears it, and a check made after that would read false
	// for a stream whose answer the client already had.
	delivered := info.StreamStatus != nil && info.StreamStatus.DeliveredTerminal()
	if err != nil {
		if delivered {
			// The client read the frame that ended the answer and the transport
			// broke afterwards. The usage the upstream delivered is returned so
			// the request settles instead of refunding.
			logger.LogWarn(c, common.LogText("Gemini stream failed after the delivered terminal frame: %s", err.Error()))
			return usage, nil
		}
		return usage, err
	}

	// A stream the reader already refused is closed by that failure alone. The
	// reader marks the status the moment it refuses a frame, so no closing frame
	// of the client's format may follow; the error frame this lane writes after
	// the handler returns is the last frame of the answer. Placed after M39's
	// delivered check and before its truncation classification, so the shape
	// that both delivered a terminal and broke is still decided by M39's block.
	if streamFailureRecorded(info) {
		return usage, nil
	}

	// A stream that ended without an upstream finish reason, failed, or stopped
	// reading was cut short. The client must read that as a broken answer, not as
	// a completed turn: no terminal chunk, [DONE] or final usage frame is
	// written for any format, Claude included. An error already recorded keeps
	// its own entry and MarkFailed keeps the failed outcome over MarkIncomplete.
	// The one exception is an upstream that wrote the end marker alone: no frame
	// was cut short, because it never sent one.
	status := info.StreamStatus
	if status == nil || isGeminiDownstreamStop(c, info) {
		return usage, nil
	}
	truncated := status.ResponseOutcome() != string(relaycommon.ResponseOutcomeCompleted) ||
		status.ResponseFailed() || status.HasErrors() || !status.IsNormalEnd()
	answeredOnly := truncated && answeredOnlyWithTheDoneMarker(info, status)
	if answeredOnly {
		truncated = false
	}
	if truncated && delivered {
		// The transport broke after the answer was delivered. Nothing the
		// client still needed was lost, so the stream records no new failure;
		// the end reason keeps describing the transport, and returning the
		// usage settles the request instead of refunding it.
		logger.LogWarn(c, common.LogText("Gemini stream broke after the delivered terminal frame: %s", status.Summary()))
		return usage, nil
	}
	if truncated {
		if status.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted) {
			// A completion recorded by an earlier frame cannot describe a stream
			// whose transport broke afterwards; the status keeps failed so the
			// outcome metrics and the consume log read the failure.
			status.MarkFailed(string(types.ErrorCodeBadResponseBody), string(types.ErrorTypeNewAPIError), http.StatusInternalServerError)
		}
		if !status.HasErrors() {
			status.RecordError(geminiTruncatedStreamError)
		}
		status.MarkIncomplete(geminiTruncatedStreamError)
		if failure := service.EmptyStreamRefusal(c, info); failure != nil {
			return nil, failure
		}
		return usage, nil
	}

	// Claude ends on message_delta.delta.stop_reason, which the final response
	// below already carries. Every other format has already sent the chunk that
	// carried the reason. No earlier chunk carried usage — handleStream removes
	// the upstream copy from a chat frame — so the final chunk is the one place
	// the client reads it, and it is written under the include_usage gate.
	//
	// A Gemini client is the exception: its terminal frame is a candidate whose
	// finishReason ends the answer, and the chunk the close path below writes
	// carries usage alone, so nothing would ever state the conclusion. The
	// [DONE]-alone stream therefore writes that frame itself, the way the OpenAI
	// and Claude branches of HandleFinalResponse write their own terminal chunk.
	// The write is what records delivery, so the marking follows it and never
	// precedes it.
	if answeredOnly && info.RelayFormat == types.RelayFormatGemini {
		terminal := helper.GenerateStopResponse(id, createAt, info.UpstreamModelName, finishReason)
		if terminalErr := handleStream(c, info, terminal); terminalErr != nil {
			if geminiClientLeft(c) {
				// The client left before its conclusion frame. That frame is the
				// only one this format reads its answer from, and nothing written
				// after the hang-up can reach it, so the failure is the hang-up's
				// consequence: the upstream did the work and the reservation
				// settles at what it produced. The frame is not recorded as
				// delivered, because the client never received it.
				logger.LogWarn(c, common.LogText("send Gemini terminal response failed after the client left: %s", terminalErr.Error()))
				return usage, nil
			}
			common.SysLog(common.LogText("send Gemini terminal response failed: %s", terminalErr.Error()))
			return usage, helper.WriteError(terminalErr)
		}
		status.MarkCompleted()
		status.MarkDownstreamTerminalFlushed()
	}
	response := helper.GenerateFinalUsageResponse(id, createAt, info.UpstreamModelName, *usage)
	if info.RelayFormat == types.RelayFormatClaude && info.ClaudeConvertInfo != nil && !info.ClaudeConvertInfo.Done {
		response = helper.GenerateStopResponse(id, createAt, info.UpstreamModelName, finishReason)
		response.Usage = usage
	}
	handleErr := handleFinalStream(c, info, response, false)
	if handleErr != nil {
		// The frame that closes the stream could not be written. A client that
		// already read the frame carrying finish_reason needs nothing it held,
		// so the request stays a success; anywhere else the write failure ends
		// the stream the way it always did.
		if info.StreamStatus.DeliveredTerminal() {
			common.SysLog(common.LogText("send final response failed after the delivered terminal frame: %s", handleErr.Error()))
		} else if geminiClientLeft(c) {
			// The client left before the closing frame. Whatever the upstream
			// produced is already billed, and the write failed only because
			// there is no client left to receive it.
			logger.LogWarn(c, common.LogText("send final response failed after the client left: %s", handleErr.Error()))
			return usage, nil
		} else {
			return usage, helper.WriteError(handleErr)
		}
	}
	if answeredOnly {
		// The close path above wrote the frame that states the conclusion for
		// every client format, so the stream is complete. The repair chunk in
		// HandleFinalResponse records delivery alone because an upstream that
		// closed without finishing never said it was done; this stream ended on
		// its own end marker, so its outcome is a completion. MarkCompleted is
		// idempotent, which leaves the Gemini branch above as it is.
		status.MarkCompleted()
	}
	return usage, nil
}

func GeminiChatHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	service.CloseResponseBodyGracefully(resp)
	logger.LogDebug(c, "Gemini response body: %s", responseBody)
	var geminiResponse dto.GeminiChatResponse
	err = common.Unmarshal(responseBody, &geminiResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	info.ObserveResponseModel(gjson.GetBytes(responseBody, "modelVersion").Str)
	var grounding geminiGroundingCounter
	grounding.observe(&geminiResponse)
	grounding.commit(info)
	countGeminiBillableFunctionCalls(info, &geminiResponse)
	if len(geminiResponse.Candidates) == 0 {
		usage := buildUsageFromGeminiResponse(c, info, &geminiResponse)

		var newAPIError *types.NewAPIError
		if geminiResponse.PromptFeedback != nil && geminiResponse.PromptFeedback.BlockReason != nil {
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_block_reason=%s", *geminiResponse.PromptFeedback.BlockReason))
			newAPIError = types.NewOpenAIError(
				errors.New("request blocked by Gemini API: "+*geminiResponse.PromptFeedback.BlockReason),
				types.ErrorCodePromptBlocked,
				http.StatusBadRequest,
			)
		} else {
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "gemini_empty_candidates")
			newAPIError = types.NewOpenAIError(
				errors.New("empty response from Gemini API"),
				types.ErrorCodeEmptyResponse,
				http.StatusInternalServerError,
			)
		}

		service.ResetStatusCode(newAPIError, c.GetString("status_code_mapping"))

		switch info.RelayFormat {
		case types.RelayFormatClaude:
			c.JSON(newAPIError.StatusCode, gin.H{
				"type":  "error",
				"error": newAPIError.ToClaudeError(common.UpstreamAddresses(c)...),
			})
		default:
			c.JSON(newAPIError.StatusCode, gin.H{
				"error": newAPIError.ToOpenAIError(common.UpstreamAddresses(c)...),
			})
		}
		return &usage, nil
	}
	fullTextResponse := responseGeminiChat2OpenAI(c, &geminiResponse)
	fullTextResponse.Model = info.UpstreamModelName
	usage := buildUsageFromGeminiResponse(c, info, &geminiResponse)

	fullTextResponse.Usage = usage

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		service.PreserveReasoning(info, &geminiResponse, fullTextResponse)
		responseBody, err = common.Marshal(fullTextResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatClaude:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatClaude, fullTextResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		service.PreserveReasoning(info, &geminiResponse, convertResult.Value)
		claudeRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = claudeRespStr
	case types.RelayFormatGemini:
		break
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &usage, nil
}
