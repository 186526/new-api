package openai

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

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

func OaiResponsesToChatHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	var responsesResp dto.OpenAIResponsesResponse
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}

	if err := common.Unmarshal(body, &responsesResp); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if oaiError := responsesResp.GetOpenAIError(); dto.NamesAnUpstreamError(oaiError) {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	info.ObserveResponseModel(responsesResp.Model)
	responseValue, usage, err := convertResponsesResponseForClient(c, info, &responsesResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	AccumulateResponsesBilling(info, responsesResp.Output, nil, body)
	responseBody, err := common.Marshal(responseValue)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)
	return usage, nil
}

func OaiResponsesToChatBufferedStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	finalResponse, billing, apiErr := readBufferedResponsesStream(c, info, resp)
	if apiErr != nil {
		return nil, apiErr
	}
	responseValue, usage, err := convertResponsesResponseForClient(c, info, finalResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	billing.Accumulate(info)
	responseBody, err := common.Marshal(responseValue)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}

	resp.Header.Set("Content-Type", "application/json")
	service.IOCopyBytesGracefully(c, resp, responseBody)
	return usage, nil
}

// readBufferedResponsesStream folds an event stream into its final answer. It
// also reports the collector's tool usage, which is settled by the caller once
// the answer has been converted for the client.
//
// Every event is passed to the collector, but only the terminal frame is kept as
// raw bytes, and the collector retains raw for that frame alone. That is enough
// for a vendor reader that also looks under `response.` (the terminal frame
// carries its usage there) and for a reader that reads output items, which are
// merged from the per-item events instead. A future reader that reads neither
// would bill nothing here; it has to either accept the terminal frame or be fed
// from Observe.
func readBufferedResponsesStream(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.OpenAIResponsesResponse, *ResponsesBillingCollector, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)

	// This reader owns its scanner instead of going through
	// StreamScannerHandler, so it declares the strict terminal on the status it
	// creates, before the first frame is read.
	//
	// The declaration describes what the fold itself requires of the upstream,
	// not anything the client reads: the folded answer is authoritative only
	// because it came from the protocol's terminal event, so a body that closes
	// before one carried no answer. The fold records the terminal frame as the
	// protocol's own outcome, which is what makes a stream that only sent the
	// chat [DONE] marker count as cut short rather than as a clean end. The
	// client receives one JSON body and never a terminal frame, so the
	// declaration changes nothing on the write path.
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.RequireProtocolTerminal()
	accumulator := relayconvert.NewResponsesBufferedAccumulator()
	billing := &ResponsesBillingCollector{}
	var finalResponse *dto.OpenAIResponsesResponse
	var streamErr *types.NewAPIError
	// The fold keeps what it saw about the end, not the status's own outcome:
	// the end reason is read from these facts, and a completed terminal, a
	// cancelled one and a failure frame are different answers that must not
	// read as one normal end.
	facts := bufferedStreamEndFacts{}

	// The fold returns as soon as the answer is folded. It never reads past the
	// terminal frame, because an upstream may hold the connection open after it
	// and a read there would park the request, the consume log and the client on
	// a body that may never close. The chat marker therefore only counts when it
	// already arrived in bytes the upstream returned before the fold stopped;
	// anything written after the terminal frame is not read, and the end is
	// recorded as eof.
	reader := bufio.NewReaderSize(resp.Body, bufferedStreamReadSize)
	lineLimit := bufferedResponseLineLimit()
	stop := false
	for !stop {
		line, readErr := readBufferedLine(reader, lineLimit)
		if readErr != nil && readErr != io.EOF {
			facts.scanErr = readErr
			break
		}
		if data, ok := bufferedResponsesEventData(line); ok {
			switch {
			case data == "[DONE]":
				facts.sawDone = true
				stop = true
			default:
				var streamResp dto.ResponsesStreamResponse
				if err := common.UnmarshalJsonStr(data, &streamResp); err != nil {
					logger.LogError(c, common.LogText("failed to unmarshal buffered responses stream event: %s", err.Error()))
					streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
					facts.decodeErr = err
					stop = true
					break
				}
				if streamResp.Response != nil {
					info.ObserveResponseModel(streamResp.Response.Model)
				}
				service.ObserveResponsesOutcome(info, &streamResp)
				accumulator.ProcessEvent(&streamResp)
				billing.Observe(&streamResp, common.StringToByteSlice(data))
				switch bufferedTerminalType(streamResp.Type) {
				case bufferedTerminalCompleted:
					stop = true
					facts.sawCompleted = true
					// Only the first terminal produces the answer, the same
					// rule the status keeps for its own outcome.
					finalResponse = streamResp.Response
					if streamResp.Type == "response.incomplete" {
						if finalResponse == nil {
							finalResponse = &dto.OpenAIResponsesResponse{}
						}
						if len(finalResponse.Status) == 0 {
							finalResponse.Status = []byte(`"incomplete"`)
						}
					}
				case bufferedTerminalFailed:
					stop = true
					facts.sawFailed = true
					streamErr = bufferedFailureError(&streamResp)
				case bufferedTerminalCancelled:
					// The upstream said the answer was abandoned. Stop here: the
					// body may be held open, and the answer is already decided.
					// The folded body is the upstream's own cancelled response,
					// the same frame the streaming lane forwards; the status
					// records the cancellation through ObserveResponsesOutcome,
					// so the log and the health sample read it as one.
					stop = true
					facts.sawCancelled = true
					finalResponse = streamResp.Response
				}
			}
		}
		if readErr == io.EOF {
			break
		}
	}
	if facts.sawCompleted {
		facts.sawDone = facts.sawDone || bufferedStreamCarriesDoneMarker(reader)
	}
	recordBufferedStreamEnd(c.Request.Context(), info.StreamStatus, facts)
	if streamErr != nil {
		return nil, nil, streamErr
	}
	// The fold stops at the terminal frame, so a read failure can only precede
	// one and leaves the fold with nothing to return.
	if facts.scanErr != nil {
		return nil, nil, types.NewOpenAIError(facts.scanErr, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	if finalResponse == nil {
		finalResponse = &dto.OpenAIResponsesResponse{
			ID:        helper.GetResponseID(c),
			CreatedAt: dto.IntValue(time.Now().Unix()),
			Model:     info.UpstreamModelName,
			Status:    bufferedSynthStatus(facts),
		}
	}
	accumulator.SupplementResponseOutput(finalResponse)
	return finalResponse, billing, nil
}

// bufferedSynthStatus is the status the fold gives an answer the upstream never
// sent a body for. A cancelled stream keeps the cancellation instead of
// claiming a completion, so the body the client receives says the same thing
// the consume log and the health sample do.
func bufferedSynthStatus(facts bufferedStreamEndFacts) []byte {
	if facts.sawCancelled {
		return []byte(`"cancelled"`)
	}
	return []byte(`"completed"`)
}

// bufferedTerminalKind names what a terminal frame says about the answer the
// fold carries. Each kind stops the fold; only the completed kind produces an
// answer the fold returns as one.
type bufferedTerminalKind string

const (
	bufferedTerminalNone      bufferedTerminalKind = ""
	bufferedTerminalCompleted bufferedTerminalKind = "completed"
	bufferedTerminalFailed    bufferedTerminalKind = "failed"
	bufferedTerminalCancelled bufferedTerminalKind = "cancelled"
)

// bufferedTerminalType classifies the event that ends the fold.
//
// A completed terminal produces the answer, a failure frame ends the fold with
// the error the upstream reported, and a cancelled frame ends it on an answer
// the upstream abandoned. All three are terminals the status itself records: a
// bare `error` event is marked failed by ObserveResponsesOutcome (MarkFailed
// documents it as a protocol failure frame), and the WebSocket lane ends the
// request on one. Stopping there is therefore the same classification the rest
// of the tree already makes, not a new one: reading past it would park the fold
// on a body that may never close while the status had already recorded the
// failure.
func bufferedTerminalType(eventType string) bufferedTerminalKind {
	switch eventType {
	case "response.completed", "response.done", "response.incomplete":
		return bufferedTerminalCompleted
	case "response.failed", "response.error", "error":
		return bufferedTerminalFailed
	case "response.cancelled", "response.canceled":
		return bufferedTerminalCancelled
	default:
		return bufferedTerminalNone
	}
}

// bufferedFailureError turns a failure frame into the error the lane returns,
// keeping the upstream's own error when it named one. A bare error event names
// its sentence at the top level instead of in a response object, so that
// sentence becomes the message rather than the frame's type name.
func bufferedFailureError(streamResp *dto.ResponsesStreamResponse) *types.NewAPIError {
	if streamResp.Response != nil {
		if oaiErr := streamResp.Response.GetOpenAIError(); dto.NamesAnUpstreamError(oaiErr) {
			return types.WithOpenAIError(*oaiErr, http.StatusInternalServerError)
		}
	}
	if message := strings.TrimSpace(streamResp.Message); message != "" {
		return types.NewOpenAIError(fmt.Errorf("responses stream error: %s", message), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	return types.NewOpenAIError(fmt.Errorf("responses stream error: %s", streamResp.Type), types.ErrorCodeBadResponse, http.StatusInternalServerError)
}

// bufferedStreamReadSize is the buffer the fold reads its upstream body with.
// It decides how much of what follows the terminal frame is already in memory
// when the fold stops; the chat marker is only looked for there.
const bufferedStreamReadSize = 64 << 10

// bufferedResponseLineLimit caps one event line the way the shared scanner
// does, so a body with no newline cannot grow the fold's memory without bound.
func bufferedResponseLineLimit() int {
	if constant.StreamScannerMaxBufferMB > 0 {
		return constant.StreamScannerMaxBufferMB << 20
	}
	return helper.DefaultMaxScannerBufferSize
}

// readBufferedLine reads one line, growing across the reader's buffer the way
// the shared scanner grows its own, and fails with errBufferedLineTooLong when
// the line reaches the configured limit so a body without a newline cannot grow
// the fold's memory without bound. It returns io.EOF with the bytes of a final
// unterminated line, which the caller still reads.
func readBufferedLine(reader *bufio.Reader, limit int) (string, error) {
	fragment, err := reader.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return string(fragment), err
	}
	line := make([]byte, 0, 2*len(fragment))
	line = append(line, fragment...)
	for err == bufio.ErrBufferFull {
		if len(line) >= limit {
			return "", errBufferedLineTooLong
		}
		fragment, err = reader.ReadSlice('\n')
		line = append(line, fragment...)
	}
	if len(line) > limit {
		return "", errBufferedLineTooLong
	}
	return string(line), err
}

var errBufferedLineTooLong = errors.New("buffered responses line exceeds the scanner limit")

// bufferedResponsesEventData extracts the payload of one SSE data line, the
// same way the shared scanner does.
func bufferedResponsesEventData(line string) (string, bool) {
	payload, ok := strings.CutPrefix(line, "data:")
	if !ok {
		return "", false
	}
	payload = strings.TrimSpace(payload)
	return payload, payload != ""
}

// bufferedStreamCarriesDoneMarker reports whether the chat marker is already
// buffered after a terminal frame. It only inspects bytes the upstream has
// already returned: nothing is written after the terminal frame is needed for
// the fold, and a read there is what would park a request on a body an upstream
// holds open.
func bufferedStreamCarriesDoneMarker(reader *bufio.Reader) bool {
	pending := reader.Buffered()
	if pending == 0 {
		return false
	}
	buffered, err := reader.Peek(pending)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(buffered), "\n") {
		if data, ok := bufferedResponsesEventData(line); ok && data == "[DONE]" {
			return true
		}
	}
	return false
}

// bufferedStreamEndFacts is what the fold saw about how its stream ended. The
// end reason is read from these facts rather than from the status's own
// outcome, because a completed terminal, a cancelled one and a failure frame
// are different answers and must not read as one normal end.
type bufferedStreamEndFacts struct {
	sawCompleted bool
	sawFailed    bool
	sawCancelled bool
	sawDone      bool
	scanErr      error
	decodeErr    error
}

// recordBufferedStreamEnd records how the fold ended. This reader owns its
// upstream read instead of going through helper.StreamScannerHandler, so it is
// the only place that can say it: without an end reason the status is never a
// normal end, and a healthy answer reaches the consume log and the request
// policy as a failure.
//
// A completed terminal is [DONE] when the marker was already buffered and eof
// when the body simply ended, which is the same split the shared scanner
// records. A failure frame records response_failed and a cancelled frame
// response_cancelled: in both the stream ended exactly as the protocol said it
// would, on an answer the upstream reported as failed or abandoned, so neither
// eof nor a reader stop describes it. A cancellation the fold saw no frame for
// is the client leaving, and a read or decode failure is the upstream falling
// short. A body that closed before any terminal frame ended without saying why,
// so it records the same stop a reader that gave up on its own records
// elsewhere.
func recordBufferedStreamEnd(ctx context.Context, status *relaycommon.StreamStatus, facts bufferedStreamEndFacts) {
	switch {
	case facts.sawFailed:
		status.SetEndReason(relaycommon.StreamEndReasonResponseFailed, nil)
	case facts.sawCancelled:
		status.SetEndReason(relaycommon.StreamEndReasonResponseCancelled, nil)
	case facts.sawCompleted && facts.sawDone:
		status.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	case facts.sawCompleted:
		status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	case ctx != nil && ctx.Err() != nil:
		status.SetEndReason(relaycommon.StreamEndReasonClientGone, ctx.Err())
	case facts.scanErr != nil:
		status.SetEndReason(relaycommon.StreamEndReasonScannerErr, facts.scanErr)
	case facts.decodeErr != nil:
		status.SetEndReason(relaycommon.StreamEndReasonScannerErr, facts.decodeErr)
	default:
		// No terminal frame, no read failure and nothing the fold reported: the
		// stream ended on a stop this reader made, which the status must not
		// count as the stream's own end.
		status.SetEndReason(relaycommon.StreamEndReasonHandlerStop, nil)
	}
}

func convertResponsesResponseForClient(c *gin.Context, info *relaycommon.RelayInfo, response *dto.OpenAIResponsesResponse) (any, *dto.Usage, error) {
	if responseID := helper.GetResponseID(c); responseID != "" {
		response.ID = responseID
	}

	usage := relayconvert.UsageFromResponsesUsage(response.Usage)
	if usage == nil || usage.TotalTokens == 0 {
		text := service.ExtractOutputTextFromResponses(response)
		usage = service.ResponseText2Usage(c, text, info.UpstreamModelName, info.GetEstimatePromptTokens())
		response.Usage = relayconvert.UsageFromChatUsage(usage)
	}

	result, err := service.ConvertResponse(c, info, info.RelayFormat, response)
	if err != nil {
		return nil, nil, err
	}
	if result.Usage != nil && result.Usage.TotalTokens != 0 {
		usage = result.Usage
	}
	return result.Value, usage, nil
}

func OaiResponsesToChatStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	responseId := helper.GetResponseID(c)
	createAt := time.Now().Unix()
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatOpenAIResponses, info.RelayFormat, relayconvert.ResponseStreamOptions{
		ID:      responseId,
		Model:   info.UpstreamModelName,
		Created: createAt,
	})
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	streamErr := (*types.NewAPIError)(nil)
	// upstreamFailed records a response.failed / response.error event and
	// failedUsage the usage it reported, if any.
	upstreamFailed := false
	var failedUsage *dto.Usage
	billing := &ResponsesBillingCollector{}

	if info.RelayFormat == types.RelayFormatClaude && info.ClaudeConvertInfo == nil {
		info.ClaudeConvertInfo = &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone}
	}

	// writeFailed stops the stream after a failed client write. When the client
	// went away the upstream already produced output, so the request settles
	// normally instead of failing; any other write error stays a server error.
	writeFailed := func(err error) bool {
		if c.Request.Context().Err() != nil {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
			return false
		}
		streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
		return false
	}

	sendGeminiResponse := func(geminiResponse *dto.GeminiChatResponse) bool {
		if geminiResponse == nil {
			return true
		}
		geminiResponseStr, err := common.Marshal(geminiResponse)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		// StringData renders the same "data: <json>\n\n" event and flushes it,
		// and reports both failures, which is what the sibling sendStreamResult
		// gets from ObjectData. A frame the writer refused never reached the
		// client, so the fold must stop and report it instead of carrying on.
		if err := helper.StringData(c, string(geminiResponseStr)); err != nil {
			logger.LogError(c, common.LogText("failed to write gemini stream response: %s", err.Error()))
			return writeFailed(err)
		}
		return true
	}

	sendStreamResult := func(result relayconvert.ResponseResult) bool {
		switch value := result.Value.(type) {
		case dto.ChatCompletionsStreamResponse:
			if len(value.Choices) == 0 && value.Usage == nil {
				return true
			}
			if err := helper.ObjectData(c, &value); err != nil {
				return writeFailed(err)
			}
			return true
		case *dto.ChatCompletionsStreamResponse:
			if value == nil || (len(value.Choices) == 0 && value.Usage == nil) {
				return true
			}
			if err := helper.ObjectData(c, value); err != nil {
				return writeFailed(err)
			}
			return true
		case dto.ClaudeResponse:
			if err := helper.ClaudeData(c, value); err != nil {
				return writeFailed(err)
			}
			return true
		case *dto.ClaudeResponse:
			if value == nil {
				return true
			}
			if err := helper.ClaudeData(c, *value); err != nil {
				return writeFailed(err)
			}
			return true
		case dto.GeminiChatResponse:
			return sendGeminiResponse(&value)
		case *dto.GeminiChatResponse:
			return sendGeminiResponse(value)
		default:
			streamErr = types.NewOpenAIError(fmt.Errorf("unsupported converted stream response type %T", result.Value), types.ErrorCodeBadResponse, http.StatusInternalServerError)
			return false
		}
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if streamErr != nil {
			stopStream(sr, streamErr)
			return
		}

		var streamResp dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResp); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal responses stream event: %s", err.Error()))
			sr.Error(err)
			return
		}

		if streamResp.Response != nil {
			info.ObserveResponseModel(streamResp.Response.Model)
		}
		// The terminal events of the Responses protocol are recorded on the
		// status the scanner declared before its first frame, so a strict
		// stream that ended on one is not reported as missing its terminal.
		// The buffered bridge above records them the same way.
		service.ObserveResponsesOutcome(info, &streamResp)
		billing.Observe(&streamResp, common.StringToByteSlice(data))
		if streamResp.Type == "response.error" || streamResp.Type == "response.failed" {
			upstreamFailed = true
			if streamResp.Response != nil {
				failedUsage = streamResp.Response.Usage
				if oaiErr := streamResp.Response.GetOpenAIError(); dto.NamesAnUpstreamError(oaiErr) {
					streamErr = types.WithOpenAIError(*oaiErr, http.StatusInternalServerError)
					stopStream(sr, streamErr)
					return
				}
			}
			streamErr = types.NewOpenAIError(fmt.Errorf("responses stream error: %s", streamResp.Type), types.ErrorCodeBadResponse, http.StatusInternalServerError)
			stopStream(sr, streamErr)
			return
		}

		results, err := service.ConvertStreamResponseChunk(c, info, state, &streamResp)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			stopStream(sr, streamErr)
			return
		}
		for _, result := range results {
			if !sendStreamResult(result) {
				stopStream(sr, streamErr)
				return
			}
		}
	}, helper.WithProtocolTerminalRequired())

	if streamErr != nil {
		if !upstreamFailed || state.UsageText() == "" {
			return nil, streamErr
		}
		// The upstream failed after output reached the client: bill the
		// delivered output (upstream usage when reported, otherwise the
		// estimate) and send the client the same error the failed request
		// path writes. stream_status already records the failure.
		usage := relayconvert.UsageFromResponsesUsage(failedUsage)
		if usage.TotalTokens == 0 {
			usage = state.Usage()
		}
		if usage == nil || usage.TotalTokens == 0 {
			usage = service.ResponseText2Usage(c, state.UsageText(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		} else if usage.CompletionTokens == 0 || usage.PromptTokens == 0 {
			// As in the native Responses accumulator, reported usage that
			// omits the output or the prompt is completed from the estimate of
			// the delivered output and the prompt.
			estimate := service.ResponseText2Usage(c, state.UsageText(), info.UpstreamModelName, info.GetEstimatePromptTokens())
			if usage.CompletionTokens == 0 {
				usage.CompletionTokens = estimate.CompletionTokens
			}
			if usage.PromptTokens == 0 {
				usage.PromptTokens = estimate.PromptTokens
			}
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
			if usage.BillingUsage != nil {
				usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(usage.BillingUsage, usage.CompletionTokens)
			}
		}
		logger.LogError(c, common.LogText("responses stream failed after output was delivered, billing the delivered output: %s", streamErr.Error()))
		streamErr.SetMessage(common.MessageWithRequestId(streamErr.Error(), c.GetString(common.RequestIdKey)))
		if info.RelayFormat == types.RelayFormatClaude {
			c.JSON(streamErr.StatusCode, gin.H{"type": "error", "error": streamErr.ToClaudeError(common.UpstreamAddresses(c)...)})
		} else {
			c.JSON(streamErr.StatusCode, gin.H{"error": streamErr.ToOpenAIError(common.UpstreamAddresses(c)...)})
		}
		billing.Accumulate(info)
		return usage, nil
	}

	usage := state.Usage()
	if usage == nil || usage.TotalTokens == 0 {
		usage = service.ResponseText2Usage(c, state.UsageText(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		state.SetUsage(usage)
	}
	if info.StreamStatus.EndReason() == relaycommon.StreamEndReasonClientGone {
		billing.Accumulate(info)
		return usage, nil
	}

	if info.RelayFormat == types.RelayFormatClaude && info.ClaudeConvertInfo != nil {
		info.ClaudeConvertInfo.Usage = usage
	}
	finalResults, err := service.FinalizeStreamResponse(c, info, state)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	billing.Accumulate(info)
	for _, result := range finalResults {
		if !sendStreamResult(result) {
			if streamErr != nil {
				return nil, streamErr
			}
			return usage, nil
		}
	}
	if info.RelayFormat == types.RelayFormatOpenAI && info.ShouldIncludeUsage && usage != nil {
		if err := helper.ObjectData(c, helper.GenerateFinalUsageResponse(responseId, createAt, info.UpstreamModelName, *usage)); err != nil {
			writeFailed(err)
			if streamErr != nil {
				return nil, streamErr
			}
			return usage, nil
		}
	}

	if info.RelayFormat == types.RelayFormatOpenAI {
		// The answer was already written, so a refused [DONE] is recorded by
		// the helper on the status the scanner published and is not returned:
		// the delivered answer must not be refunded for a frame the client no
		// longer reads.
		if err := helper.Done(c); err != nil {
			logger.LogError(c, common.LogText("chat stream [DONE] write failed: %s", err.Error()))
		}
	}
	return usage, nil
}
