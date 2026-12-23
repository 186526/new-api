package openai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type openAIStreamOutputProbe struct {
	Choices []struct {
		Text  json.RawMessage `json:"text"`
		Delta struct {
			Content          json.RawMessage `json:"content"`
			ReasoningContent json.RawMessage `json:"reasoning_content"`
			Reasoning        json.RawMessage `json:"reasoning"`
			ReasoningDetails json.RawMessage `json:"reasoning_details"`
			Refusal          json.RawMessage `json:"refusal"`
			ToolCalls        json.RawMessage `json:"tool_calls"`
			FunctionCall     json.RawMessage `json:"function_call"`
			Audio            json.RawMessage `json:"audio"`
			Annotations      json.RawMessage `json:"annotations"`
			Images           json.RawMessage `json:"images"`
		} `json:"delta"`
	} `json:"choices"`
}

func hasNonEmptyJSONValue(raw json.RawMessage) bool {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) || bytes.Equal(b, []byte(`""`)) {
		return false
	}
	if len(b) >= 2 && ((b[0] == '[' && b[len(b)-1] == ']') || (b[0] == '{' && b[len(b)-1] == '}')) {
		return len(bytes.TrimSpace(b[1:len(b)-1])) > 0
	}
	return true
}

// hasOpenAIStreamOutput reports whether an OpenAI Chat Completions or
// Completions SSE data payload carries generated output rather than role-only,
// empty-content, keepalive, or usage-only metadata.
func hasOpenAIStreamOutput(data string) bool {
	var chunk openAIStreamOutputProbe
	if err := common.UnmarshalJsonStr(data, &chunk); err != nil {
		return false
	}
	for _, choice := range chunk.Choices {
		if hasNonEmptyJSONValue(choice.Text) ||
			hasNonEmptyJSONValue(choice.Delta.Content) ||
			hasNonEmptyJSONValue(choice.Delta.ReasoningContent) ||
			hasNonEmptyJSONValue(choice.Delta.Reasoning) ||
			hasNonEmptyJSONValue(choice.Delta.ReasoningDetails) ||
			hasNonEmptyJSONValue(choice.Delta.Refusal) ||
			hasNonEmptyJSONValue(choice.Delta.ToolCalls) ||
			hasNonEmptyJSONValue(choice.Delta.FunctionCall) ||
			hasNonEmptyJSONValue(choice.Delta.Audio) ||
			hasNonEmptyJSONValue(choice.Delta.Annotations) ||
			hasNonEmptyJSONValue(choice.Delta.Images) {
			return true
		}
	}
	return false
}

// 辅助函数
func HandleStreamFormat(c *gin.Context, info *relaycommon.RelayInfo, data string, forceFormat bool, thinkToContent bool) error {
	return handleStreamFormat(c, info, data, forceFormat, thinkToContent, nil)
}

// handleStreamFormat sends one chat chunk, first handing its text to the
// answer's call recovery when one is given: the recovered calls travel as a
// native tool_calls delta in the same frame.
func handleStreamFormat(c *gin.Context, info *relaycommon.RelayInfo, data string, forceFormat bool, thinkToContent bool, recovery *streamToolRecovery) error {
	if recovery != nil && info != nil && enabled(info) && info.RelayFormat == types.RelayFormatOpenAI && info.RelayMode == relayconstant.RelayModeChatCompletions {
		rewritten, err := recovery.recoverStreamToolDelta(data)
		if err != nil {
			return err
		}
		if rewritten == "" {
			return nil
		}
		data = rewritten
	}
	// This function forwards a chat chunk, so OpenAI is the only client format
	// whose conclusion is in data. An adaptor that builds its own concluding chat
	// chunk and sends it through this path — the Gemini adaptor serving an OpenAI
	// client, the OpenAI adaptor itself — is covered by that arm, and marking the
	// stream completed here is what lets HandleFinalResponse tell that it still
	// has to close one. The other two formats conclude in frames this path never
	// sees: a Claude client ends on the message_delta handleClaudeFormat writes,
	// and a Gemini client on the candidate frame sendGeminiStreamResults writes.
	carriesFinishReason := formatCarriesFinishReason(info.RelayFormat, data)
	if carriesFinishReason {
		if info.StreamStatus == nil {
			info.StreamStatus = relaycommon.NewStreamStatus()
		}
		info.StreamStatus.MarkCompleted()
	}
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		info.SendResponseCount++
		err := sendStreamData(c, info, data, forceFormat, thinkToContent, "")
		if err != nil {
			return err
		}
		if carriesFinishReason {
			markDeliveredTerminal(info)
		}
		return nil
	case types.RelayFormatClaude:
		info.SendResponseCount++
		return handleClaudeFormat(c, data, info)
	case types.RelayFormatGemini:
		// The stateful relaykit path owns its chunk counter so multi-hop and
		// direct conversions observe the same stream state semantics. The
		// conclusion of this client format is not in data: data is the chat
		// chunk the conversion reads, and only the converted frame carries the
		// candidate's finishReason the client ends the answer on. That frame is
		// recorded as delivered by sendGeminiStreamResults, after its write.
		return handleGeminiFormat(c, data, info)
	}
	return nil
}

// markDeliveredTerminal records that the frame carrying the answer's conclusion
// reached the client. It is called only after the frame was written and
// flushed, so a write failure on the frame itself is never counted.
func markDeliveredTerminal(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	info.StreamStatus.MarkDownstreamTerminalFlushed()
}

// formatCarriesFinishReason reads the finish_reason out of one chunk in the
// format the client asked for. An absent reason, or an empty one, reports false
// so a frame with no conclusion never counts as the terminal one.
//
// Only the OpenAI arm can report true at either call site (HandleStreamFormat
// and the held-back chunk in the OpenAI adaptor): both forward a chat chunk, so
// data carries choices and no Claude type and no Gemini candidates, and the
// Claude and Gemini arms stay false there. They are kept because they state the
// predicate for a frame of their own format, which is what the frame-level test
// checks, and because both the Claude and the Gemini conclusion is recorded
// where that frame is written: handleClaudeFormat here and
// sendGeminiStreamResults below, neither of which reads this predicate.
func formatCarriesFinishReason(format types.RelayFormat, data string) bool {
	if data == "" {
		return false
	}
	switch format {
	case types.RelayFormatOpenAI:
		var chunk struct {
			Choices []struct {
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := common.UnmarshalJsonStr(data, &chunk); err != nil {
			return false
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				return true
			}
		}
	case types.RelayFormatClaude:
		var event struct {
			Type  string `json:"type"`
			Delta struct {
				StopReason *string `json:"stop_reason"`
			} `json:"delta"`
		}
		if err := common.UnmarshalJsonStr(data, &event); err != nil {
			return false
		}
		return event.Type == "message_delta" && event.Delta.StopReason != nil && *event.Delta.StopReason != ""
	case types.RelayFormatGemini:
		var frame dto.GeminiChatResponse
		if err := common.UnmarshalJsonStr(data, &frame); err != nil {
			return false
		}
		return geminiFrameConcludes(&frame)
	}
	return false
}

// geminiFrameConcludes reports whether a Gemini frame carries the candidate
// finishReason that ends the answer. FINISH_REASON_UNSPECIFIED and "" mean the
// upstream gave no conclusion, so they never count. The Gemini client format
// has no frame name to read a terminal out of, which is why the frame produced
// by the conversion is the one the conclusion is read from.
func geminiFrameConcludes(frame *dto.GeminiChatResponse) bool {
	if frame == nil {
		return false
	}
	for _, candidate := range frame.Candidates {
		if candidate.FinishReason == nil {
			continue
		}
		if reason := *candidate.FinishReason; reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
			return true
		}
	}
	return false
}

// streamLacksTerminalChunk reports whether an OpenAI-format stream reached its
// end without any chunk carrying finish_reason. HandleStreamFormat marks the
// status completed on that chunk, and the status is rebuilt for every attempt,
// so the answer also stays correct across a retry. An upstream that closed
// before writing one leaves the client a [DONE] with no reason, which calling
// proxies read as "stream closed before any chunk carried finish_reason" — the
// same failure the Gemini lane closes itself.
func streamLacksTerminalChunk(info *relaycommon.RelayInfo) bool {
	status := info.StreamStatus
	if status.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted) {
		return false
	}
	// A stream that failed, recorded a soft error or did not end normally is
	// not the case this closes: its own frame already says what happened.
	return status.IsNormalEnd() && !status.HasErrors() && !status.ResponseFailed()
}

// streamTerminalChunk closes a stream that ended without a reason. It keeps the
// chat chunk shape a client would have read from the upstream, with no usage —
// the final usage chunk below carries that under the same include_usage gate.
// The reason is stop: a stream with no terminal frame never reported that a
// tool turn ended it.
func streamTerminalChunk(responseId string, createAt int64, model string, systemFingerprint string) *dto.ChatCompletionsStreamResponse {
	finishReason := types.FinishReasonStop
	chunk := &dto.ChatCompletionsStreamResponse{
		Id:      responseId,
		Object:  "chat.completion.chunk",
		Created: createAt,
		Model:   model,
		Choices: []dto.ChatCompletionsStreamResponseChoice{{
			Delta:        dto.ChatCompletionsStreamResponseChoiceDelta{},
			FinishReason: &finishReason,
		}},
	}
	chunk.SetSystemFingerprint(systemFingerprint)
	return chunk
}

func handleClaudeFormat(c *gin.Context, data string, info *relaycommon.RelayInfo) error {
	var streamResponse dto.ChatCompletionsStreamResponse
	if err := common.Unmarshal(common.StringToByteSlice(data), &streamResponse); err != nil {
		return err
	}

	if streamResponse.Usage != nil {
		info.EnsureClaudeConvertInfo().Usage = streamResponse.Usage
	}
	result, err := service.ConvertStreamResponse(c, info, types.RelayFormatClaude, &streamResponse)
	if err != nil {
		return err
	}
	claudeResponses, ok := result.Value.([]*dto.ClaudeResponse)
	if !ok {
		return fmt.Errorf("expected Claude stream responses, got %T", result.Value)
	}
	for _, resp := range claudeResponses {
		if err := helper.ClaudeData(c, *resp); err != nil {
			return err
		}
		// The chat chunk this frame was converted from is not what the client
		// reads: the Claude client ends the answer on the stop_reason of the
		// message_delta written here, while the finish_reason of the chunk stays
		// inside the conversion. The delivery mark therefore follows this write,
		// so a failed write of a later frame cannot report an answer the client
		// already read as a failure.
		if claudeFrameConcludes(resp) {
			markDeliveredTerminal(info)
		}
	}
	return nil
}

// claudeFrameConcludes reports whether a converted Claude frame carries the
// stop_reason that ends the answer. The conversion leaves an empty reason on a
// frame that stops no turn, which is why an empty value never counts.
func claudeFrameConcludes(resp *dto.ClaudeResponse) bool {
	if resp == nil || resp.Type != "message_delta" || resp.Delta == nil {
		return false
	}
	return resp.Delta.StopReason != nil && *resp.Delta.StopReason != ""
}

func handleGeminiFormat(c *gin.Context, data string, info *relaycommon.RelayInfo) error {
	var streamResponse dto.ChatCompletionsStreamResponse
	if err := common.Unmarshal(common.StringToByteSlice(data), &streamResponse); err != nil {
		logger.LogError(c, common.LogText("failed to unmarshal stream response: %s", err.Error()))
		return err
	}

	state, err := chatToGeminiStreamState(info, &streamResponse)
	if err != nil {
		return err
	}
	results, err := service.ConvertStreamResponseChunk(c, info, state, &streamResponse)
	if err != nil {
		return err
	}
	_, err = sendGeminiStreamResults(c, info, results)
	return err
}

func chatToGeminiStreamState(info *relaycommon.RelayInfo, streamResponse *dto.ChatCompletionsStreamResponse) (*relayconvert.ResponseStreamState, error) {
	if info != nil && info.ChatToGeminiStreamState != nil {
		state, ok := info.ChatToGeminiStreamState.(*relayconvert.ResponseStreamState)
		if !ok || state == nil {
			return nil, fmt.Errorf("invalid Chat-to-Gemini stream state %T", info.ChatToGeminiStreamState)
		}
		return state, nil
	}

	state, err := relayconvert.NewResponseStreamState(types.RelayFormatOpenAI, types.RelayFormatGemini, relayconvert.ResponseStreamOptions{
		ID:      streamResponse.Id,
		Model:   streamResponse.Model,
		Created: streamResponse.Created,
	})
	if err != nil {
		return nil, err
	}
	if info != nil {
		info.ChatToGeminiStreamState = state
	}
	return state, nil
}

// sendGeminiStreamResults writes the frames the conversion produced for a
// Gemini client. A frame is the only place this client format states its
// conclusion — the candidate's finishReason — so the frame is recorded as
// delivered here, after its write returned, and a frame the client never read
// is never counted.
//
// The refusal also reports whether the frame it refused only ended the answer.
// A conclusion frame can carry the answer's last text in the same candidate,
// and text the client never read is a loss the lane has to refund; a frame with
// no text of its own only closed an answer the client already read.
func sendGeminiStreamResults(c *gin.Context, info *relaycommon.RelayInfo, results []relayconvert.ResponseResult) (bool, error) {
	for _, result := range results {
		geminiResponse, ok := result.Value.(*dto.GeminiChatResponse)
		if !ok {
			return false, fmt.Errorf("expected Gemini stream response, got %T", result.Value)
		}
		if geminiResponse == nil {
			continue
		}
		data, err := common.Marshal(geminiResponse)
		if err != nil {
			logger.LogError(c, common.LogText("failed to marshal gemini response: %s", err.Error()))
			return false, err
		}
		// StringData renders the same "data: <json>\n\n" event and flushes it,
		// and reports both failures, which is what the OpenAI and Claude formats
		// already get from their own writer helpers. The delivery mark follows
		// the write, so a failed write never claims the frame reached anyone.
		if err := helper.StringData(c, string(data)); err != nil {
			logger.LogError(c, common.LogText("failed to write gemini stream response: %s", err.Error()))
			return helper.ClosingFrame(string(data)), err
		}
		if geminiFrameConcludes(geminiResponse) {
			markDeliveredTerminal(info)
		}
	}
	return false, nil
}

func ProcessStreamResponse(streamResponse dto.ChatCompletionsStreamResponse, responseTextBuilder *strings.Builder, toolCount *int) error {
	for _, choice := range streamResponse.Choices {
		responseTextBuilder.WriteString(choice.Delta.GetContentString())
		responseTextBuilder.WriteString(choice.Delta.GetReasoningContent())
		if choice.Delta.ToolCalls != nil {
			if len(choice.Delta.ToolCalls) > *toolCount {
				*toolCount = len(choice.Delta.ToolCalls)
			}
			for _, tool := range choice.Delta.ToolCalls {
				responseTextBuilder.WriteString(tool.Function.Name)
				responseTextBuilder.WriteString(tool.Function.Arguments)
			}
		}
	}
	return nil
}

func processTokenData(info *relaycommon.RelayInfo, data string, responseTextBuilder *strings.Builder, toolCount *int) error {
	switch info.RelayMode {
	case relayconstant.RelayModeChatCompletions:
		var streamResponse dto.ChatCompletionsStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			return err
		}
		info.ObserveResponseModel(streamResponse.Model)
		return ProcessStreamResponse(streamResponse, responseTextBuilder, toolCount)
	case relayconstant.RelayModeCompletions:
		var streamResponse dto.CompletionsStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			return err
		}
		processCompletionsStreamResponse(streamResponse, responseTextBuilder)
	}
	return nil
}

func processCompletionsStreamResponse(streamResponse dto.CompletionsStreamResponse, responseTextBuilder *strings.Builder) {
	for _, choice := range streamResponse.Choices {
		responseTextBuilder.WriteString(choice.Text)
	}
}

func handleLastResponse(lastStreamData string, responseId *string, createAt *int64,
	systemFingerprint *string, model *string, usage **dto.Usage,
	containStreamUsage *bool, info *relaycommon.RelayInfo,
	shouldSendLastResp *bool) error {

	var lastStreamResponse dto.ChatCompletionsStreamResponse
	if err := common.Unmarshal(common.StringToByteSlice(lastStreamData), &lastStreamResponse); err != nil {
		return err
	}

	*responseId = lastStreamResponse.Id
	*createAt = lastStreamResponse.Created
	*systemFingerprint = lastStreamResponse.GetSystemFingerprint()
	*model = lastStreamResponse.Model

	if service.ValidUsage(lastStreamResponse.Usage) {
		*containStreamUsage = true
		*usage = dto.MergeUsageNonZero(*usage, lastStreamResponse.Usage)
		if !info.ShouldIncludeUsage && !info.BridgeDecodesStreamUsage() {
			// A chunk that states the conclusion is the terminal frame, not a
			// usage filler. Dropping it leaves the client without any finish
			// reason, because this is the only chunk that carries one and
			// nothing later replaces it. The usage it also carries is stripped
			// before it is forwarded, so a client that did not ask for usage
			// still reads none.
			//
			// A bridge that decodes usage is exempt: it is not a client that
			// reads these chunks, it rebuilds its own frames from the usage, and
			// a usage-only chunk is the last chance it has to receive the
			// upstream's numbers. Dropping it here left the decoder with
			// nothing but its request estimate.
			*shouldSendLastResp = lo.SomeBy(lastStreamResponse.Choices, func(choice dto.ChatCompletionsStreamResponseChoice) bool {
				return choice.Delta.GetContentString() != "" ||
					choice.Delta.GetReasoningContent() != "" ||
					choice.FinishReason != nil && *choice.FinishReason != ""
			})
		}
	}

	return nil
}

// StreamDataWithoutUsage removes the usage an upstream attached to a chunk that
// is forwarded anyway. The final usage chunk is written by the include_usage
// gate, so a client that did not ask for usage must not read one off a chunk
// that carries content or a conclusion. A chunk that does not unpack as a JSON
// object is returned unchanged, because it cannot be edited safely.
func StreamDataWithoutUsage(data string) string {
	if data == "" || !gjson.Valid(data) {
		return data
	}
	stripped, err := sjson.Delete(data, "usage")
	if err != nil {
		return data
	}
	return stripped
}

// HandleFinalResponse writes the frames a stream still owes the client after
// its last chunk. The writes it performs itself are reported, so a caller that
// reads an error stops there instead of continuing to write into a connection
// that is gone. A failure of the conversion itself is logged and skipped as
// before, because it is not a write failure and the frames already written are
// still valid.
func HandleFinalResponse(c *gin.Context, info *relaycommon.RelayInfo, lastStreamData string,
	responseId string, createAt int64, model string, systemFingerprint string,
	usage *dto.Usage, containStreamUsage bool) error {

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if streamLacksTerminalChunk(info) {
			// The chunk is a finish_reason the upstream never sent, so a bridge
			// converting it must not read it as the answer's conclusion. The mark
			// is set before the write, because the conversion runs inside it.
			info.StreamStatus.MarkRepairFramePending()
			if err := helper.ObjectData(c, streamTerminalChunk(responseId, createAt, model, systemFingerprint)); err != nil {
				common.SysLog(common.LogText("send terminal chunk failed: %s", err.Error()))
				// The chunk never left, so the repair it announced is over: the
				// pending mark is cleared here rather than left set for whatever
				// the next frame of this attempt would read it as.
				info.StreamStatus.ClearRepairFramePending()
				return finalFrameFailure(c, info, err, true)
			}
			// The fallback chunk is the frame that ends the answer, and it
			// reached the client. It is repair, not a protocol completion: the
			// upstream never said it was finished, so the outcome stays unknown
			// and a bare EOF still reads as the cut. Only the delivery is
			// recorded, through the repair half of ClosingFrameDelivered, which
			// is what keeps a write failure after this frame — the usage chunk
			// or [DONE] — from refunding the request.
			info.StreamStatus.MarkRepairFrameFlushed()
		}
		if info.ShouldIncludeUsage && !containStreamUsage {
			response := helper.GenerateFinalUsageResponse(responseId, createAt, model, *usage)
			response.SetSystemFingerprint(systemFingerprint)
			if err := helper.ObjectData(c, response); err != nil {
				return finalFrameFailure(c, info, err, true)
			}
		}
		return finalFrameFailure(c, info, helper.Done(c), true)

	case types.RelayFormatClaude:
		var streamResponse dto.ChatCompletionsStreamResponse
		if err := common.Unmarshal(common.StringToByteSlice(lastStreamData), &streamResponse); err != nil {
			common.SysLog(common.LogText("error unmarshalling stream response: %s", err.Error()))
			return nil
		}

		info.ClaudeConvertInfo.Usage = usage

		result, err := service.ConvertStreamResponse(c, info, types.RelayFormatClaude, &streamResponse)
		if err != nil {
			common.SysLog(common.LogText("error converting Claude stream response: %s", err.Error()))
			return nil
		}
		claudeResponses, ok := result.Value.([]*dto.ClaudeResponse)
		if !ok {
			common.SysLog(common.LogText("expected Claude stream responses, got %T", result.Value))
			return nil
		}
		for _, resp := range claudeResponses {
			if err := helper.ClaudeData(c, *resp); err != nil {
				// A message_delta carrying the stop_reason ends the answer without
				// being a typed terminal, so the frame's own shape decides too.
				closing := relaycommon.IsDownstreamTerminalEvent(resp.Type) || claudeFrameConcludes(resp)
				return finalFrameFailure(c, info, err, closing)
			}
			// This branch can emit the message_delta carrying the stop_reason
			// when the conversion had not written one yet, so the delivery mark
			// follows the write here for the same reason as in handleClaudeFormat.
			if claudeFrameConcludes(resp) {
				markDeliveredTerminal(info)
			}
		}
		info.ClaudeConvertInfo.Done = true
		return nil

	case types.RelayFormatGemini:
		var streamResponse dto.ChatCompletionsStreamResponse
		if err := common.Unmarshal(common.StringToByteSlice(lastStreamData), &streamResponse); err != nil {
			common.SysLog(common.LogText("error unmarshalling stream response: %s", err.Error()))
			return nil
		}

		state, err := chatToGeminiStreamState(info, &streamResponse)
		if err != nil {
			common.SysLog(common.LogText("error creating Gemini stream state: %s", err.Error()))
			return nil
		}
		state.SetUsage(usage)

		results, err := service.ConvertStreamResponseChunk(c, info, state, &streamResponse)
		if err != nil {
			common.SysLog(common.LogText("error converting final Gemini stream response: %s", err.Error()))
			return nil
		}
		if closing, err := sendGeminiStreamResults(c, info, results); err != nil {
			common.SysLog(common.LogText("error sending final Gemini stream response: %s", err.Error()))
			return finalFrameFailure(c, info, err, closing)
		}

		results, err = service.FinalizeStreamResponse(c, info, state)
		if err != nil {
			common.SysLog(common.LogText("error finalizing Gemini stream response: %s", err.Error()))
			return nil
		}
		if closing, err := sendGeminiStreamResults(c, info, results); err != nil {
			common.SysLog(common.LogText("error sending finalized Gemini stream response: %s", err.Error()))
			return finalFrameFailure(c, info, err, closing)
		}
		return nil
	}
	return nil
}

// finalFrameFailure decides what a failed write of a frame HandleFinalResponse
// writes means. When the client already received the frame that ended the
// answer, the write that failed carried nothing it needed, so the stream stays a
// success: reporting it as a failure would refund a request the client read to
// the end. The frame that ended it is either the protocol completion
// DeliveredTerminal reports or the repair chunk written when the upstream sent
// none, which ClosingFrameDelivered unions without changing the outcome. A
// client that left is the other case that settles, but only for the frame the
// helper classifies as closing: closing says the frame carried no answer content
// of its own, and content the client never read is a loss that is refunded even
// for a client that left.
//
// The departure is read from the request context, never from the end reason:
// the stream records eof before a closing frame is written and SetEndReason is
// first-wins, so a client that hangs up exactly at that frame leaves the reason
// at eof and an end reason cannot say it left.
func finalFrameFailure(c *gin.Context, info *relaycommon.RelayInfo, err error, closing bool) error {
	if err == nil {
		return nil
	}
	if info.StreamStatus.ClosingFrameDelivered() || (closing && clientLeftRequest(c)) {
		return nil
	}
	return err
}

// clientLeftRequest reports whether the client is gone. It is the one fact that
// keeps a failed write from failing the request: a connection that closed
// cannot receive the frame, so the write did not lose anything the client still
// needed.
func clientLeftRequest(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.Request.Context().Err() != nil
}
