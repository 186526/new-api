package openai

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel/openrouter"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/tokenkit"

	"github.com/gin-gonic/gin"
)

// sendStreamData forwards one chat chunk. classification is the frame a refused
// write is decided on; it is the caller's data except for a chunk the caller
// stripped the usage from, whose payload no longer says the stream ended. An
// empty classification reads the forwarded data itself.
func sendStreamData(c *gin.Context, info *relaycommon.RelayInfo, data string, forceFormat bool, thinkToContent bool, classification string) error {
	if data == "" {
		return nil
	}
	if classification == "" {
		classification = data
	}

	if !forceFormat && !thinkToContent {
		return helper.StringDataClassified(c, data, classification)
	}

	var lastStreamResponse dto.ChatCompletionsStreamResponse
	if err := common.UnmarshalJsonStr(data, &lastStreamResponse); err != nil {
		return err
	}

	if !thinkToContent {
		return helper.ObjectDataClassified(c, lastStreamResponse, classification)
	}

	hasThinkingContent := false
	hasContent := false
	var thinkingContent strings.Builder
	for _, choice := range lastStreamResponse.Choices {
		if len(choice.Delta.GetReasoningContent()) > 0 {
			hasThinkingContent = true
			thinkingContent.WriteString(choice.Delta.GetReasoningContent())
		}
		if len(choice.Delta.GetContentString()) > 0 {
			hasContent = true
		}
	}

	// Handle think to content conversion
	if info.ThinkingContentInfo.IsFirstThinkingContent {
		if hasThinkingContent {
			response := lastStreamResponse.Copy()
			for i := range response.Choices {
				// send `think` tag with thinking content
				response.Choices[i].Delta.SetContentString("<think>\n" + thinkingContent.String())
				response.Choices[i].Delta.ReasoningContent = nil
				response.Choices[i].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.IsFirstThinkingContent = false
			info.ThinkingContentInfo.HasSentThinkingContent = true
			return helper.ObjectDataClassified(c, response, classification)
		}
	}

	if lastStreamResponse.Choices == nil || len(lastStreamResponse.Choices) == 0 {
		return helper.ObjectDataClassified(c, lastStreamResponse, classification)
	}

	// Process each choice
	for i, choice := range lastStreamResponse.Choices {
		// Handle transition from thinking to content
		// only send `</think>` tag when previous thinking content has been sent
		if hasContent && !info.ThinkingContentInfo.SendLastThinkingContent && info.ThinkingContentInfo.HasSentThinkingContent {
			response := lastStreamResponse.Copy()
			for j := range response.Choices {
				response.Choices[j].Delta.SetContentString("\n</think>\n")
				response.Choices[j].Delta.ReasoningContent = nil
				response.Choices[j].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.SendLastThinkingContent = true
			// The frame carries the relay's own `\n` content, so a
			// refused write is decided by what it carried and not by the
			// upstream chunk that triggered it.
			if err := helper.ObjectData(c, response); err != nil {
				return err
			}
		}

		// Convert reasoning content to regular content if any
		if len(choice.Delta.GetReasoningContent()) > 0 {
			lastStreamResponse.Choices[i].Delta.SetContentString(choice.Delta.GetReasoningContent())
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		} else if !hasThinkingContent && !hasContent {
			// flush thinking content
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		}
	}

	return helper.ObjectDataClassified(c, lastStreamResponse, classification)
}

// imageCeilingRefusal translates an error event of a stream that refuses the
// request for its image count into the local image refusal, or returns nil for
// an event of another kind. It is registered by the relay package, which holds
// the wording and imports this package: the openai package cannot import it
// back. A nil hook leaves an event to the error the handler reads from it.
var imageCeilingRefusal func(event string) *types.NewAPIError

// SetImageCeilingRefusal registers the translation and returns the previous one
// for tests to restore.
func SetImageCeilingRefusal(translate func(event string) *types.NewAPIError) func(event string) *types.NewAPIError {
	previous := imageCeilingRefusal
	imageCeilingRefusal = translate
	return previous
}

// ImageCeilingRefusalFor returns the refusal an event carries, or nil for every
// other event. Only a JSON document is read; a refusal is a JSON object, and
// the translation answers nil for a document that does not unpack as an error.
func ImageCeilingRefusalFor(data string) *types.NewAPIError {
	if imageCeilingRefusal == nil || !json.Valid([]byte(data)) {
		return nil
	}
	return imageCeilingRefusal(data)
}

func OaiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid response or response body"))
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	// The keepalive commits the response headers before the scanner runs, so the
	// upstream headers the scanner would copy must be in place first.
	helper.CopyUpstreamStreamHeaders(c, resp)

	model := info.UpstreamModelName
	var responseId string
	var createAt int64 = 0
	var systemFingerprint string
	var containStreamUsage bool
	var responseTextBuilder strings.Builder
	var toolCount int
	var usage = &dto.Usage{}
	var lastStreamData string
	var secondLastStreamData string // 保留倒数第二个stream data；部分兼容网关把完整usage放在倒数第二个事件
	seenStreamToolCalls := make(map[string]struct{})
	var streamFunctionCallNames []string
	var refusal *types.NewAPIError
	// toolRecovery reads the tool calls an answer writes into its text; it
	// holds the text of a possible tag until the closing tag arrives.
	toolRecovery := &streamToolRecovery{}
	deliveryLog := &streamDeliveryLog{}
	// streamWriteErr is the first downstream write failure. A client that can no
	// longer read cannot receive the rest of the stream, so the handler stops
	// reading the upstream instead of spending it on a connection that is gone.
	var streamWriteErr *types.NewAPIError
	// downstreamGone reports that a write into this client failed, so the frames
	// still owed it are skipped. It is set where the refusal is seen, inside the
	// callback, because a write that fails after the terminal frame reached the
	// client leaves streamWriteErr nil: that answer is a delivered success, and
	// the error is not returned. Reading only streamWriteErr there would keep the
	// handler writing lastStreamData, the usage frame and [DONE] into a
	// connection that just refused a write.
	downstreamGone := false
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if lastStreamData != "" {
			if err := handleStreamFormat(c, info, lastStreamData, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent, toolRecovery); err != nil {
				common.SysLog(common.LogText("error handling stream format: %s", err.Error()))
				downstreamGone = true
				if info.StreamStatus.DeliveredTerminal() || helper.RefusalOfAClosingFrame(c, lastStreamData) {
					// The chunk that ended the answer already reached the client,
					// or the refused frame only closed an answer it had already
					// read and the client is gone. Either way the failed write
					// carried nothing it needed, so the stream stops here as a
					// delivered success.
					sr.Done()
					return
				}
				streamWriteErr = helper.WriteError(err)
				sr.Stop(streamWriteErr)
				return
			}
		}
		// Each chunk is forwarded one event late, so the chunk an event follows
		// has just been written and this one is held back. An image refusal is
		// not held back: it is returned to the controller, which writes the one
		// error event of the relay after the chunks before it, and the stream
		// stops there.
		if refusalErr := ImageCeilingRefusalFor(data); refusalErr != nil {
			refusal = refusalErr
			sr.Stop(refusalErr)
			return
		}
		// An upstream that refuses a stream it already started writes the error
		// in place of a chunk. Forwarding that frame hands the client whatever
		// the upstream said, including the object a proxy then reports as a bare
		// "openai_error"; the relay answers it with its own error document
		// instead, and the stream stops there.
		if streamErr := chatStreamError(data); streamErr != nil {
			refusal = streamErr
			sr.Stop(streamErr)
			return
		}
		if len(data) > 0 {
			if lastStreamData != "" {
				secondLastStreamData = lastStreamData
			}

			lastStreamData = data
			observeStreamChoices(info, data, seenStreamToolCalls, &streamFunctionCallNames)
			deliveryLog.writeChunk(data)
			releaseStreamToolFlush(c, info, &lastStreamData, data, toolRecovery)
			if err := processTokenData(info, data, &responseTextBuilder, &toolCount); err != nil {
				logger.LogError(c, common.LogText("error processing stream token data: %s", err.Error()))
				sr.Error(err)
			}
		}
	}, helper.WithFirstResponsePredicate(hasOpenAIStreamOutput), helper.WithTerminalExpected())

	// The chat protocol has no typed terminal frame, so the requirement is the
	// looser one: the upstream is expected to end the stream ([DONE], or a
	// chunk carrying finish_reason), and a bare EOF is the cut the classifier
	// reads. Requiring a protocol terminal here would report every stream that
	// ended on [DONE] alone as cut short. It is declared as a scanner option
	// above, before the first frame, because the scanner replaces the status
	// and writes its own end log from it.

	// The frame that ends the answer is still held back, and the recovery runs
	// on the way out: a call closed inside it, or the text it held, would
	// otherwise reach the client unread or be dropped. closingTemplate is that
	// frame as the upstream sent it, the envelope the release writes into even
	// when the recovery held every piece of its text; nothing of the frame is
	// sent afterwards in that case.
	closingTemplate := lastStreamData
	if !downstreamGone && recoverableStreamFrame(info, lastStreamData, toolRecovery) {
		rewritten, err := toolRecovery.recoverStreamToolDelta(lastStreamData)
		if err != nil {
			streamWriteErr = helper.WriteError(err)
			downstreamGone = true
		} else {
			lastStreamData = rewritten
		}
	}

	// The answer ended, so the text still held for an unterminated tag is sent
	// as prose: dropping it would silently cut the answer the client reads.
	if !downstreamGone && !formatCarriesFinishReason(info.RelayFormat, lastStreamData) {
		if err := writeHeldStreamText(c, info, toolRecovery, closingTemplate); err != nil {
			streamWriteErr = helper.WriteError(err)
			downstreamGone = true
		}
	}

	if refusal != nil {
		// The refusal is read after the chunk before it was written, so the
		// client already holds every chunk of the answer, in its own format.
		// Nothing else is written: the relay's one error event follows, which
		// is the last frame the client reads. The status was recorded before
		// this branch ran — the failure by the callback's stop, the end reason
		// by that stop or the scanner's own EOF — and the end reason is
		// first-wins, so the call below cannot change it.
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
		return nil, refusal
	}
	if streamWriteErr != nil && !info.StreamStatus.DeliveredTerminal() &&
		!helper.RefusalOfAClosingFrame(c, lastStreamData) {
		// A write failed before the frame that ends the answer reached the
		// client. The connection is gone, so the stream ends here with the write
		// failure instead of a success whose answer never arrived; the one
		// exception is a closing frame the client's departure refused, which
		// carried nothing it still needed.
		return nil, streamWriteErr
	}
	// A write failure after the delivered terminal frame is not the end of the
	// request: the client read the answer and left, so the frames still owed it
	// are skipped and what the upstream sent is settled below.

	// 处理最后的响应
	shouldSendLastResp := true
	if err := handleLastResponse(lastStreamData, &responseId, &createAt, &systemFingerprint, &model, &usage,
		&containStreamUsage, info, &shouldSendLastResp); err != nil {
		logger.LogError(c, common.LogText("error handling last response: %s, lastStreamData: [%s]", err.Error(), lastStreamData))
	}

	// 部分兼容网关把完整的累计usage附在倒数第二个事件上，随后发送一个空的最后事件。
	// 仅当最后一个事件没有有效usage时，回退到倒数第二个事件的完整快照。
	usageFrame := lastStreamData
	if !containStreamUsage && secondLastStreamData != "" {
		var streamResp struct {
			Usage *dto.Usage `json:"usage"`
		}
		err := common.Unmarshal([]byte(secondLastStreamData), &streamResp)
		if err == nil && streamResp.Usage != nil &&
			streamResp.Usage.PromptTokens > 0 &&
			(streamResp.Usage.CompletionTokens > 0 || streamResp.Usage.TotalTokens > 0) {
			usage = dto.MergeUsageNonZero(usage, streamResp.Usage)
			containStreamUsage = true
			usageFrame = secondLastStreamData

			if common.DebugEnabled {
				logger.LogDebug(c, "usage extracted from second last SSE: PromptTokens=%d, CompletionTokens=%d, TotalTokens=%d, InputTokens=%d, OutputTokens=%d",
					usage.PromptTokens, usage.CompletionTokens, usage.TotalTokens,
					usage.InputTokens, usage.OutputTokens)
			}
		}
	}

	// The frame whose refusal decides whether the client lost anything. It is
	// read before the usage the client did not ask for is stripped from the bytes
	// forwarded below: a usage-only frame still ends the answer, and the stripped
	// copy no longer says so.
	closingFrame := lastStreamData
	if info.RelayFormat == types.RelayFormatOpenAI && !downstreamGone {
		if shouldSendLastResp {
			// A bridge that decodes usage reads these chunks to rebuild its own
			// frames, rather than forwarding them to a client that did not ask
			// for usage. Stripping the numbers here would leave it with nothing
			// to report but its request estimate.
			if !info.ShouldIncludeUsage && !info.BridgeDecodesStreamUsage() {
				lastStreamData = StreamDataWithoutUsage(lastStreamData)
			}
			// The last chunk held back may be the one carrying finish_reason.
			if err := sendStreamData(c, info, lastStreamData, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent, closingFrame); err != nil {
				common.SysLog(common.LogText("error sending the last stream chunk: %s", err.Error()))
				streamWriteErr = helper.WriteError(err)
				downstreamGone = true
			} else if formatCarriesFinishReason(info.RelayFormat, lastStreamData) {
				info.StreamStatus.MarkDownstreamTerminalFlushed()
			}
		}
	}

	if !containStreamUsage {
		usage = service.ResponseText2Usage(c, responseTextBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		usage.CompletionTokens += toolCount * 7
	}

	applyUsagePostProcessing(info, usage, common.StringToByteSlice(usageFrame))

	for _, name := range streamFunctionCallNames {
		info.CountBillableToolCall(dto.BuildInCallFunctionCall, name)
	}

	// A repeat detector reads the answer as it was delivered, byte for byte,
	// and only reports; it never cuts a stream or changes its bytes.
	observeStreamRepeat(info, deliveryLog.answers())

	// The frames still owed to a client that is gone are skipped; the answer it
	// already read is settled from the usage above.
	if downstreamGone {
		if info.StreamStatus.DeliveredTerminal() || helper.RefusalOfAClosingFrame(c, closingFrame) {
			return usage, nil
		}
		return usage, streamWriteErr
	}

	if err := HandleFinalResponse(c, info, lastStreamData, responseId, createAt, model, systemFingerprint, usage, containStreamUsage); err != nil {
		// The frames owed to the client could not be written: the connection is
		// gone, so the stream ends here with the write failure instead of a
		// success whose last frames never arrived. A failure after the answer's
		// terminal frame reached the client is not that case, which is why
		// HandleFinalResponse reports it as nil.
		return usage, helper.WriteError(err)
	}

	return usage, nil
}

// observeStreamChoices collects billable function call names and records the
// finish reason facts used by health sampling from one parsed chunk.
func observeStreamChoices(info *relaycommon.RelayInfo, data string, seen map[string]struct{}, names *[]string) {
	var streamResponse dto.ChatCompletionsStreamResponse
	if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
		return
	}
	for _, choice := range streamResponse.Choices {
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			if *choice.FinishReason == constant.FinishReasonContentFilter {
				info.PerformanceBusinessRejection = true
			}
			info.StreamStatus.MarkCompleted()
		}
		for i, tc := range choice.Delta.ToolCalls {
			name := strings.TrimSpace(tc.Function.Name)
			if name == "" {
				continue
			}
			toolIdx := i
			if tc.Index != nil {
				toolIdx = *tc.Index
			}
			fallbackKey := fmt.Sprintf("index\x00%d\x00%d\x00%s", choice.Index, toolIdx, name)
			activeKey := fmt.Sprintf("active\x00%d\x00%d\x00%s", choice.Index, toolIdx, name)
			callID := strings.TrimSpace(tc.ID)
			if callID != "" {
				idKey := fmt.Sprintf("id\x00%d\x00%s", choice.Index, callID)
				if _, ok := seen[idKey]; ok {
					continue
				}
				seen[idKey] = struct{}{}
				seen[activeKey] = struct{}{}
				if _, delayedID := seen[fallbackKey]; delayedID {
					delete(seen, fallbackKey)
					continue
				}
			} else {
				if _, ok := seen[fallbackKey]; ok {
					continue
				}
				if _, ok := seen[activeKey]; ok {
					continue
				}
				seen[fallbackKey] = struct{}{}
				seen[activeKey] = struct{}{}
			}
			*names = append(*names, name)
		}
	}
}

// chatStreamError reads the error an upstream wrote in place of a chat chunk.
// An error frame is never forwarded as if it were a chunk: the client reads the
// relay's own error document, and the object it carries fills in a message and
// a code for whatever the upstream left empty. An object the relay cannot read
// at all is answered with the description of a 502, because the answer began as
// a 200 stream in which the upstream then failed. The error skips the retry
// loop, like every other refusal read after the headers were committed: a retry
// would write a second answer into the stream the client is already reading.
//
// Only an object or a non-empty string is an error frame. A chunk that leaves
// the field null, false or 0 carries no error, and a healthy stream is not cut
// short by it.
func chatStreamError(data string) *types.NewAPIError {
	if len(data) == 0 || !json.Valid([]byte(data)) {
		return nil
	}
	var frame struct {
		Error any `json:"error"`
	}
	if err := common.UnmarshalJsonStr(data, &frame); err != nil {
		return nil
	}
	switch value := frame.Error.(type) {
	case map[string]any:
	case string:
		if strings.TrimSpace(value) == "" {
			return nil
		}
	default:
		return nil
	}
	openAIError := dto.GetOpenAIError(frame.Error)
	if !dto.NamesAnUpstreamError(openAIError) {
		return types.NewOpenAIError(fmt.Errorf("the upstream refused the stream with an error object that names no message"), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	return types.WithOpenAIError(*openAIError, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

func OpenaiHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	var simpleResponse dto.OpenAITextResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	logger.LogDebug(c, "upstream response body: %s", responseBody)
	// Unmarshal to simpleResponse
	if info.ChannelType == constant.ChannelTypeOpenRouter && info.ChannelOtherSettings.IsOpenRouterEnterprise() {
		// 尝试解析为 openrouter enterprise
		var enterpriseResponse openrouter.OpenRouterEnterpriseResponse
		err = common.Unmarshal(responseBody, &enterpriseResponse)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		if enterpriseResponse.Success {
			responseBody = enterpriseResponse.Data
		} else {
			logger.LogError(c, common.LogText("openrouter enterprise response success=false, data: %s", enterpriseResponse.Data))
			return nil, types.NewOpenAIError(fmt.Errorf("openrouter response success=false"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	err = common.Unmarshal(responseBody, &simpleResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if oaiError := simpleResponse.GetOpenAIError(); dto.NamesAnUpstreamError(oaiError) {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	info.ObserveResponseModel(simpleResponse.Model)
	for _, choice := range simpleResponse.Choices {
		if choice.FinishReason == constant.FinishReasonContentFilter {
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "openai_finish_reason=content_filter")
			break
		}
	}

	for _, choice := range simpleResponse.Choices {
		for _, tc := range choice.Message.ParseToolCalls() {
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, tc.Function.Name)
		}
	}
	info.ApplyVendorToolUsage(responseBody)

	forceFormat := false
	if info.ChannelSetting.ForceFormat {
		forceFormat = true
	}

	usageModified := false
	if simpleResponse.Usage.PromptTokens == 0 {
		completionTokens := simpleResponse.Usage.CompletionTokens
		if completionTokens == 0 {
			for _, choice := range simpleResponse.Choices {
				ctkm := tokenkit.Count(info.UpstreamModelName, choice.Message.StringContent()+choice.Message.GetReasoningContent())
				completionTokens += ctkm
			}
		}
		fallbackUsage := &dto.Usage{
			PromptTokens:     info.GetEstimatePromptTokens(),
			CompletionTokens: completionTokens,
			TotalTokens:      info.GetEstimatePromptTokens() + completionTokens,
		}
		simpleResponse.Usage = *fallbackUsage
		usageModified = true
	}

	applyUsagePostProcessing(info, &simpleResponse.Usage, responseBody)

	if recoverTextToolCalls(info, &simpleResponse) {
		// The recovered calls have to be written, so the typed response is
		// marshalled back for the lane that would otherwise forward the
		// upstream bytes unchanged.
		responseBody, err = common.Marshal(simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	}

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if usageModified {
			var bodyMap map[string]any
			err = common.Unmarshal(responseBody, &bodyMap)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
			bodyMap["usage"] = simpleResponse.Usage
			responseBody, _ = common.Marshal(bodyMap)
		}
		if forceFormat {
			responseBody, err = common.Marshal(simpleResponse)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
			}
		} else {
			break
		}
	case types.RelayFormatClaude:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatClaude, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		claudeRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = claudeRespStr
	case types.RelayFormatGemini:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatGemini, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		geminiRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = geminiRespStr
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &simpleResponse.Usage, nil
}

// releaseStreamToolFlush gives the recovery the frame that closes the answer:
// the text it still holds is sent as prose before that frame, never after it.
func releaseStreamToolFlush(c *gin.Context, info *relaycommon.RelayInfo, lastStreamData *string, data string, recovery *streamToolRecovery) {
	if !formatCarriesFinishReason(info.RelayFormat, data) {
		return
	}
	if err := writeHeldStreamText(c, info, recovery, *lastStreamData); err != nil {
		common.SysLog(common.LogText("error sending the text held for an unterminated tool call: %s", err.Error()))
	}
}

// writeHeldStreamText sends the text the recovery held for an unterminated tag
// of each choice, in a frame shaped like the one that closed the answer.
func writeHeldStreamText(c *gin.Context, info *relaycommon.RelayInfo, recovery *streamToolRecovery, closingFrame string) error {
	held := recovery.takeFlush()
	if len(held) == 0 {
		return nil
	}
	var closing map[string]interface{}
	if common.UnmarshalJsonStr(closingFrame, &closing) != nil {
		return nil
	}
	choices, _ := closing["choices"].([]interface{})
	for index := range choices {
		choice, ok := choices[index].(map[string]interface{})
		if !ok {
			continue
		}
		choiceIndex := choiceIndex(choice)
		text, found := held[choiceIndex]
		if !found {
			continue
		}
		delete(held, choiceIndex)
		// The frame now carries text instead of its finish reason: the held
		// text belongs to the answer, and a finish reason ahead of its own
		// frame would end the client's read before it arrives.
		delta, _ := choice["delta"].(map[string]interface{})
		if delta == nil {
			delta = make(map[string]interface{})
		}
		delta["content"] = text
		choice["delta"] = delta
		delete(choice, "finish_reason")
	}
	// A choice the closing frame did not mention still owes its text; it goes
	// out as its own frame.
	frames := make([]string, 0, 2)
	if len(choices) > 0 {
		encoded, err := common.Marshal(closing)
		if err != nil {
			return nil
		}
		frames = append(frames, string(encoded))
	}
	leftovers := make([]interface{}, 0, len(held))
	for choiceIndex, text := range held {
		leftovers = append(leftovers, map[string]interface{}{
			"index": choiceIndex,
			"delta": map[string]interface{}{"content": text},
		})
	}
	if len(leftovers) > 0 {
		encoded, err := common.Marshal(map[string]interface{}{"choices": leftovers})
		if err != nil {
			return nil
		}
		frames = append(frames, string(encoded))
	}
	for _, frame := range frames {
		if err := sendStreamData(c, info, frame, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent, ""); err != nil {
			return err
		}
	}
	return nil
}
