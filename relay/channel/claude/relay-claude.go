package claude

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
)

func stopReasonClaude2OpenAI(reason string) string {
	return relayconvert.StopReasonClaudeToOpenAI(reason)
}

func maybeMarkClaudeRefusal(c *gin.Context, info *relaycommon.RelayInfo, stopReason string) {
	if c == nil {
		return
	}
	if strings.EqualFold(stopReason, "refusal") {
		info.PerformanceBusinessRejection = true
		common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "claude_stop_reason=refusal")
	}
}

func StreamResponseClaude2OpenAI(claudeResponse *dto.ClaudeResponse) *dto.ChatCompletionsStreamResponse {
	return relayconvert.StreamResponseClaude2OpenAI(claudeResponse)
}

func ResponseClaude2OpenAI(claudeResponse *dto.ClaudeResponse) *dto.OpenAITextResponse {
	return relayconvert.ResponseClaude2OpenAI(claudeResponse)
}

type ClaudeResponseInfo = relayconvert.ClaudeResponseInfo

func cacheCreationTokensForOpenAIUsage(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	openAIUsage := relayconvert.UsageFromClaudeUsage(usage)
	if openAIUsage == nil {
		return 0
	}
	return openAIUsage.PromptTokens - usage.PromptTokens - usage.PromptTokensDetails.CachedTokens
}

func buildOpenAIStyleUsageFromClaudeUsage(usage *dto.Usage) dto.Usage {
	mapped := relayconvert.UsageFromClaudeUsage(usage)
	if mapped == nil {
		return dto.Usage{}
	}
	return *mapped
}

func buildMessageDeltaPatchUsage(claudeResponse *dto.ClaudeResponse, claudeInfo *ClaudeResponseInfo) *dto.ClaudeUsage {
	return relayconvert.BuildMessageDeltaPatchUsage(claudeResponse, claudeInfo)
}

func shouldSkipClaudeMessageDeltaUsagePatch(info *relaycommon.RelayInfo) bool {
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled {
		return true
	}
	if info == nil {
		return false
	}
	return info.ChannelSetting.PassThroughBodyEnabled
}

func patchClaudeMessageDeltaUsageData(data string, usage *dto.ClaudeUsage) string {
	return relayconvert.PatchClaudeMessageDeltaUsageData(data, usage)
}

func FormatClaudeResponseInfo(claudeResponse *dto.ClaudeResponse, oaiResponse *dto.ChatCompletionsStreamResponse, claudeInfo *ClaudeResponseInfo) bool {
	return relayconvert.FormatClaudeResponseInfo(claudeResponse, oaiResponse, claudeInfo)
}

// imageCeilingRefusal translates an error event of a stream that refuses the
// request for its image count into the local image refusal of the relay format
// the client asked for, or returns nil for an event of another kind. It is
// registered by the relay package, which holds the wording and imports this
// package: the claude package cannot import it back. A nil hook leaves an event
// to the error the handler reads from it.
var imageCeilingRefusal func(relayFormat types.RelayFormat, event string) *types.NewAPIError

// SetImageCeilingRefusal registers the translation and returns the previous one
// for tests to restore.
func SetImageCeilingRefusal(translate func(relayFormat types.RelayFormat, event string) *types.NewAPIError) func(relayFormat types.RelayFormat, event string) *types.NewAPIError {
	previous := imageCeilingRefusal
	imageCeilingRefusal = translate
	return previous
}

// ImageCeilingRefusalFor returns the refusal an event carries, or nil for every
// other event. Only a JSON document is read; a refusal is a JSON object, and
// the translation answers nil for a document that does not unpack as an error.
func ImageCeilingRefusalFor(relayFormat types.RelayFormat, data string) *types.NewAPIError {
	if imageCeilingRefusal == nil || !json.Valid([]byte(data)) {
		return nil
	}
	return imageCeilingRefusal(relayFormat, data)
}

// streamWriteError is the error a failed downstream write is raised as, so the
// relay and the retry loop read it the way they read every other broken stream.
func streamWriteError(err error) *types.NewAPIError {
	return helper.WriteError(err)
}

// deliveredFrameFailure decides what a failed write inside HandleStreamResponseData
// means. The scanner lanes decide the same question in their callback, where the
// StreamResult lets them stop the scanner, but the lanes that call the helper
// once per event with no callback of their own - the Bedrock invocation stream
// and the Claude-to-Responses bridge - have nowhere else to ask it. A client
// that already read the frame ending the answer needs nothing the failed frame
// carried, so that write failure is not reported; anywhere else it is.
func deliveredFrameFailure(info *relaycommon.RelayInfo, err error) *types.NewAPIError {
	if info != nil && info.StreamStatus.DeliveredTerminal() {
		return nil
	}
	return streamWriteError(err)
}

// HandleStreamResponseData reads one Claude event and writes it in the format
// the client asked for. An error it returns is the end of the stream: the
// handler stops the scanner and returns it, so a failed write is not retried
// against another channel. An error event the upstream sends is recorded as a
// protocol terminal first, so a stream that ended on one is not reported as
// missing its terminal. A write that fails after the frame ending the answer
// reached the client is not reported at all (see deliveredFrameFailure), so the
// callers without a scanner settle a delivered answer the same way the scanner
// lanes do.
func HandleStreamResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, data string, httpResp *http.Response) *types.NewAPIError {
	// A refusal the handler translates is returned alone: the controller writes
	// it as the one error event of the relay, after the events before it. The
	// handle is asked before the event is read as a Claude response, because a
	// channel that speaks another format ends its stream with an error object
	// this conversion cannot hold, and that error is the refusal itself.
	refusal := ImageCeilingRefusalFor(claudeStreamRelayFormat(info), data)
	if refusal != nil {
		// The refusal is answered as the one error event of the relay. It is an
		// error object the upstream sent in place of the rest of the stream, so
		// it is recorded as the protocol terminal: a strict stream that ended on
		// one is not also reported as missing its terminal. The 400 it carries
		// keeps it out of the channel health samples; the request itself still
		// ended in an error and is logged as one.
		info.StreamStatus.MarkProtocolFailure(string(refusal.GetErrorCode()), refusal.ToOpenAIError().Type, refusal.StatusCode)
		return refusal
	}
	if stripped, cleared := clearAutoVerdictData(data); cleared {
		// This attempt judged nothing the client reads here: the judgment was
		// written before the stream and the struct below has no field for it.
		data = stripped
	}
	var claudeResponse dto.ClaudeResponse
	err := common.UnmarshalJsonStr(data, &claudeResponse)
	if err != nil {
		common.SysLog(common.LogText("error unmarshalling stream response: %s", err.Error()))
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if claudeError := claudeResponse.GetClaudeError(); claudeError != nil && claudeError.Type != "" {
		envErr := types.WithClaudeError(*claudeError, claudeEnvelopeStatusCode(httpResp))
		info.StreamStatus.MarkProtocolFailure(string(envErr.GetErrorCode()), string(envErr.GetErrorType()), envErr.StatusCode)
		return envErr
	}
	if claudeResponse.Type == "message_start" && claudeResponse.Message != nil {
		info.ObserveResponseModel(claudeResponse.Message.Model)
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
	// carriesConclusion names the event that ends the answer in every format:
	// the typed message_stop, or the event naming a stop reason. It is recorded
	// only after the frame carrying it was written, because a client that never
	// read the frame did not receive the answer.
	carriesConclusion := claudeResponse.Type == "message_stop" || claudeResponse.StopReason != "" ||
		(claudeResponse.Delta != nil && claudeResponse.Delta.StopReason != nil && *claudeResponse.Delta.StopReason != "")
	if claudeInfo != nil && claudeResponse.Delta != nil && claudeResponse.Delta.Type == "thinking_delta" && claudeResponse.Delta.Thinking != nil {
		claudeInfo.ReasoningContent.WriteString(*claudeResponse.Delta.Thinking)
	}
	if info.RelayFormat == types.RelayFormatClaude {
		FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo)

		if claudeResponse.Type == "message_start" {
			// message_start, 获取usage
			if claudeResponse.Message != nil {
				info.UpstreamModelName = claudeResponse.Message.Model
			}
			claudeStreamPrelude(c)
		} else if claudeResponse.Type == "message_delta" {
			// 确保 message_delta 的 usage 包含完整的 input_tokens 和 cache 相关字段
			// 解决 AWS Bedrock 等上游返回的 message_delta 缺少这些字段的问题
			if !shouldSkipClaudeMessageDeltaUsagePatch(info) {
				data = patchClaudeMessageDeltaUsageData(data, buildMessageDeltaPatchUsage(&claudeResponse, claudeInfo))
			}
		}
		countClaudeStreamBillableTools(info, &claudeResponse)
		if err := helper.ClaudeChunkData(c, claudeResponse, data); err != nil {
			return deliveredFrameFailure(info, err)
		}
		markWrittenConclusion(info, carriesConclusion)
	} else if info.RelayFormat == types.RelayFormatOpenAI {
		state, err := claudeToChatStreamState(info)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		response, err := state.ConvertChunk(&claudeResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}

		if !FormatClaudeResponseInfo(&claudeResponse, response, claudeInfo) {
			return nil
		}

		countClaudeStreamBillableTools(info, &claudeResponse)

		if response == nil {
			return nil
		}
		if err := helper.ObjectData(c, response); err != nil {
			return deliveredFrameFailure(info, err)
		}
		markWrittenConclusion(info, carriesConclusion)
	} else if info.RelayFormat == types.RelayFormatGemini {
		state, err := claudeToGeminiStreamState(info)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		results, err := service.ConvertStreamResponseChunk(c, info, state, &claudeResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		if !FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo) {
			return nil
		}
		countClaudeStreamBillableTools(info, &claudeResponse)
		if _, sendErr := sendGeminiStreamResults(c, results); sendErr != nil {
			return deliveredFrameFailure(info, sendErr)
		}
		markWrittenConclusion(info, carriesConclusion)
	}
	return nil
}

// markWrittenConclusion records that the event ending the answer reached the
// client, called only after the frame carrying it was written. An event name
// marks the typed terminals through the helpers, but a Chat chunk carrying
// finish_reason belongs to no event-name table and a Gemini frame names no
// event at all, so those formats record the fact here.
func markWrittenConclusion(info *relaycommon.RelayInfo, carriesConclusion bool) {
	if carriesConclusion {
		info.StreamStatus.MarkDownstreamTerminalFlushed()
	}
}

func claudeToChatStreamState(info *relaycommon.RelayInfo) (*relayconvert.ClaudeToChatStreamState, error) {
	if info != nil && info.ClaudeToChatStreamState != nil {
		state, ok := info.ClaudeToChatStreamState.(*relayconvert.ClaudeToChatStreamState)
		if !ok || state == nil {
			return nil, fmt.Errorf("invalid Claude-to-Chat stream state %T", info.ClaudeToChatStreamState)
		}
		return state, nil
	}

	state := relayconvert.NewClaudeToChatStreamState()
	if info != nil {
		info.ClaudeToChatStreamState = state
	}
	return state, nil
}

func claudeToGeminiStreamState(info *relaycommon.RelayInfo) (*relayconvert.ResponseStreamState, error) {
	if info != nil && info.ChatToGeminiStreamState != nil {
		state, ok := info.ChatToGeminiStreamState.(*relayconvert.ResponseStreamState)
		if !ok || state == nil {
			return nil, fmt.Errorf("invalid Claude-to-Gemini stream state %T", info.ChatToGeminiStreamState)
		}
		return state, nil
	}

	state, err := relayconvert.NewResponseStreamState(types.RelayFormatClaude, types.RelayFormatGemini, relayconvert.ResponseStreamOptions{})
	if err != nil {
		return nil, err
	}
	if info != nil {
		info.ChatToGeminiStreamState = state
	}
	return state, nil
}

// sendGeminiStreamResults writes the frames the conversion produced for a
// Gemini client. The refusal also reports whether the frame it refused only
// ended the answer: a conclusion frame can carry the answer's last text or a
// functionCall in the same candidate, and output the client never read is a
// loss the lane has to refund, while a frame with no content of its own only
// closed an answer the client already read.
func sendGeminiStreamResults(c *gin.Context, results []relayconvert.ResponseResult) (bool, *types.NewAPIError) {
	for _, result := range results {
		geminiResponse, ok := result.Value.(*dto.GeminiChatResponse)
		if !ok {
			return false, types.NewError(fmt.Errorf("expected Gemini stream response, got %T", result.Value), types.ErrorCodeBadResponseBody)
		}
		if geminiResponse == nil {
			continue
		}
		data, err := common.Marshal(geminiResponse)
		if err != nil {
			return false, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		// The frame is written through the helper so a refused write is
		// reported instead of leaving the branch looking delivered. It writes
		// the same data line and records the write failure on the stream status.
		if err := helper.StringData(c, string(data)); err != nil {
			return helper.ClosingFrame(string(data)), streamWriteError(err)
		}
	}
	return false, nil
}

func countClaudeStreamBillableTools(info *relaycommon.RelayInfo, claudeResponse *dto.ClaudeResponse) {
	if claudeResponse == nil {
		return
	}
	if claudeResponse.Type == "content_block_start" && claudeResponse.ContentBlock != nil {
		countClaudeContentBlockTools(info, claudeResponse.ContentBlock)
	}
	if claudeResponse.Type == "message_delta" && claudeResponse.Usage != nil {
		// message_delta usage is cumulative, so the last report wins.
		recordClaudeServerToolUse(info, claudeResponse.Usage.ServerToolUse)
	}
}

// countClaudeContentBlockTools counts the billable tool calls of one content
// block. On a channel whose upstream prices search itself
// (WebSearchBillingKey), every web_search_tool_result that carries results
// bills one search: usage.server_tool_use replaces that count when reported,
// and it stands when a stream ends before message_delta.
func countClaudeContentBlockTools(info *relaycommon.RelayInfo, block *dto.ClaudeMediaMessage) {
	switch block.Type {
	case "tool_use":
		info.CountBillableToolCall(dto.BuildInCallToolUse, block.Name)
	case "web_search_tool_result":
		if _, delivered := block.Content.([]any); delivered && info.WebSearchBillingKey != "" {
			info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
		}
	}
}

// recordClaudeServerToolUse bills the server tool requests Anthropic reports
// in usage.server_tool_use. Searches and fetches use the channel's own keys
// when its adaptor sets them; otherwise web_fetch, code_execution, and
// tool_search have no built-in price and bill only once an operator prices
// them.
func recordClaudeServerToolUse(info *relaycommon.RelayInfo, serverToolUse *dto.ClaudeServerToolUse) {
	if info == nil || serverToolUse == nil {
		return
	}
	for name, count := range map[string]int{
		cmp.Or(info.WebSearchBillingKey, dto.BuildInToolWebSearch): serverToolUse.WebSearchRequests,
		cmp.Or(info.WebFetchBillingKey, "web_fetch"):               serverToolUse.WebFetchRequests,
		"code_execution": serverToolUse.CodeExecutionRequests,
		"tool_search":    serverToolUse.ToolSearchRequests,
	} {
		if count > 0 {
			info.SetBillableToolCount(name, count)
		}
	}
}

// completeClaudeStreamUsage fills the usage a stream did not report and marks
// it as the Anthropic semantic. It reads the answer the client received, so a
// stream cut short is priced for what the upstream actually produced instead of
// the zeros or the partial numbers its start event carried. It writes no frame,
// which is why a lane that closes a truncated stream itself calls it as well.
func completeClaudeStreamUsage(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo) {
	// Claude input_tokens excludes cache reads and writes, so a fully cached
	// prompt reports zero input; the prompt is uncounted only when the total
	// with cache is zero as well. Zero output is uncounted only when content
	// was streamed, so a refusal before any output keeps its zeros.
	missingInputUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage).PromptTokens == 0
	missingOutputUsage := claudeInfo.Usage.CompletionTokens == 0 && claudeInfo.ResponseText.Len() > 0
	if missingInputUsage || missingOutputUsage || !claudeInfo.Done {
		if common.DebugEnabled {
			common.SysLog(common.LogText("claude response usage is not complete, maybe upstream error"))
		}
		// 只补缺失字段，不整份覆盖——保留 message_start 已拿到的 cache 字段
		fallback := service.ResponseText2Usage(c, claudeInfo.ResponseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		// Each tool_use block costs about 40 output tokens beyond its name and JSON
		// input (measured on Claude Haiku 4.5 and Sonnet 5 agent turns).
		fallback.CompletionTokens += claudeInfo.ToolUseCount * 40
		if missingOutputUsage ||
			(!claudeInfo.Done && fallback.CompletionTokens > claudeInfo.Usage.CompletionTokens) {
			claudeInfo.Usage.CompletionTokens = fallback.CompletionTokens
		}
		if missingInputUsage {
			claudeInfo.Usage.PromptTokens = fallback.PromptTokens
		}
		claudeInfo.Usage.TotalTokens = claudeInfo.Usage.PromptTokens + claudeInfo.Usage.CompletionTokens
	}
	if claudeInfo.Usage != nil {
		claudeInfo.Usage.UsageSemantic = "anthropic"
	}
	relayconvert.FinalizeClaudeStreamBillingUsage(claudeInfo)
}

// HandleStreamFinalResponse writes the frames a Claude stream still owes the
// client after its last event. A write failure is reported unless the client
// already received the event that ended the answer, in which case what failed
// carried nothing it needed and the request is a success: reporting it would
// refund an answer that was delivered. Failures of the conversions themselves
// are logged and skipped, as before.
func HandleStreamFinalResponse(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo) *types.NewAPIError {
	completeClaudeStreamUsage(c, info, claudeInfo)

	if info.RelayFormat == types.RelayFormatClaude {
		//
	} else if info.RelayFormat == types.RelayFormatOpenAI {
		if info.ShouldIncludeUsage {
			openAIUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
			response := helper.GenerateFinalUsageResponse(claudeInfo.ResponseId, claudeInfo.Created, info.UpstreamModelName, openAIUsage)
			if err := helper.ObjectData(c, response); err != nil {
				return claudeFinalFrameFailure(c, info, err, true)
			}
		}
		return claudeFinalFrameFailure(c, info, helper.Done(c), true)
	} else if info.RelayFormat == types.RelayFormatGemini {
		state, err := claudeToGeminiStreamState(info)
		if err != nil {
			common.SysLog(common.LogText("error creating Gemini stream state: %s", err.Error()))
			return nil
		}
		results, err := service.FinalizeStreamResponse(c, info, state)
		if err != nil {
			common.SysLog(common.LogText("error finalizing Gemini stream response: %s", err.Error()))
			return nil
		}
		if closing, sendErr := sendGeminiStreamResults(c, results); sendErr != nil {
			return claudeFinalFrameFailure(c, info, sendErr, closing)
		}
	}
	return nil
}

// claudeFinalFrameFailure decides what a failed write of a closing frame means.
// A client that already received the event ending the answer needs nothing the
// failed frame carried, so the stream stays a success. A client that left is
// the other case that settles, but only for a frame that carries no answer
// content of its own: nothing the write could carry would reach a gone client,
// and a frame that ended the answer without carrying output settles at the
// usage the upstream produced, while a frame that carried the answer's last
// text or a functionCall lost output the client never read and is refunded.
// The two facts are read together, the way finalFrameFailure decides them for
// the OpenAI lane.
//
// The departure is read from the request context, never from the end reason:
// the stream records eof before a closing frame is written and SetEndReason is
// first-wins, so a client that hangs up exactly at that frame leaves the reason
// at eof and an end reason cannot say it left.
func claudeFinalFrameFailure(c *gin.Context, info *relaycommon.RelayInfo, err error, closing bool) *types.NewAPIError {
	if err == nil {
		return nil
	}
	if info.StreamStatus.DeliveredTerminal() || (closing && claudeClientLeft(c)) {
		return nil
	}
	return streamWriteError(err)
}

// claudeClientLeft reports whether the client is gone. It is the one fact that
// keeps a failed closing-frame write from failing the request: a connection
// that closed cannot receive the frame, so the write lost nothing the client
// still needed.
func claudeClientLeft(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.Request.Context().Err() != nil
}

// clearAutoVerdictData removes the gateway judgment member relay writes before
// this stream from one event body, so re-encoding the typed event does not
// publish a stale judgment.
func clearAutoVerdictData(data string) (string, bool) {
	const member = basicAutoVerdictMember
	if !strings.Contains(data, member) {
		return data, false
	}
	var event map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(data, &event); err != nil {
		return data, false
	}
	if _, present := event[member]; !present {
		return data, false
	}
	delete(event, member)
	rewritten, err := common.Marshal(event)
	if err != nil {
		return data, false
	}
	return string(rewritten), true
}

const basicAutoVerdictMember = "newapi_safeguard_classifier"

// claudeStreamPrelude runs the writer relay installs for frames that precede
// the first upstream event; the package cannot import relay, so it reads the
// function from the context.
func claudeStreamPrelude(c *gin.Context) {
	if writer, found := c.Get("newapi_claude_stream_prelude"); found {
		if write, ok := writer.(func()); ok && write != nil {
			write()
		}
	}
}

func ClaudeStreamHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	var err *types.NewAPIError
	// The keepalive usually commits the stream before the first event is read,
	// so a refusal it carries cannot have a status code. HandleStreamResponseData
	// returns a refusal it translates, which is returned alone: the controller
	// writes it as the one error event of the relay after the events before it.
	// Every other error ends the stream here: one raised before the frame that
	// ends the answer stops the scanner and is returned, and one raised after it
	// stops the scanner without being returned, because the answer was
	// delivered.
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		frameErr := HandleStreamResponseData(c, info, claudeInfo, data, resp)
		if frameErr == nil {
			return
		}
		// The event that ended the answer already reached the client, so the
		// frames still owed it are skipped and the stream ends as a success. A
		// failure here would refund a request whose answer was delivered,
		// whether the failing frame is a corrupt one or a refusal the upstream
		// sent after its terminal. The handling failure is still recorded, the
		// way the Bedrock lane records it, and the shared predicate keeps it
		// out of the result precisely because the answer was delivered.
		if info.StreamStatus.DeliveredTerminal() {
			info.StreamStatus.MarkHandlingFailed()
			sr.Done()
			return
		}
		// A translated refusal is the end of the stream, not a fault of it:
		// the controller writes it as the one error event after the events
		// before it, and the status a stream that ended on its own would
		// have is kept, so a refusal the client can act on is not counted
		// as a broken stream.
		//
		// The check is not a comparison against frameErr: every call of the
		// translation allocates a new error, so the pointer here is never the
		// one that reached this callback. The helper returns its refusal
		// before reading the frame as anything else, so within this callback a
		// non-nil refusal means frameErr is that refusal.
		if refusalErr := ImageCeilingRefusalFor(claudeStreamRelayFormat(info), data); refusalErr != nil {
			// err carries the refusal to the controller; Done closes the stream
			// the way one that ended on its own closes.
			err = frameErr
			sr.Done()
			return
		}
		// Every other error is a fault and is recorded.
		err = frameErr
		sr.Stop(frameErr)
	}, helper.WithProtocolTerminalRequired())
	if err != nil {
		return nil, err
	}

	if apiErr := HandleStreamFinalResponse(c, info, claudeInfo); apiErr != nil {
		return nil, apiErr
	}
	info.SetUpstreamReasoningContent(claudeInfo.ReasoningContent.String())
	return claudeInfo.Usage, nil
}

// claudeEnvelopeStatusCode is the status an error envelope is raised with: the
// status the upstream answered with, so a refusal the upstream made with a 400
// stays a 400 and the retry loop can read it as the image ceiling it is. An
// envelope read from a 2xx answer keeps the 500 it always had, because such an
// upstream named no status of its own.
func claudeEnvelopeStatusCode(httpResp *http.Response) int {
	if httpResp != nil && httpResp.StatusCode >= http.StatusBadRequest && httpResp.StatusCode <= 599 {
		return httpResp.StatusCode
	}
	return http.StatusInternalServerError
}

func HandleClaudeResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, httpResp *http.Response, data []byte) *types.NewAPIError {
	var claudeResponse dto.ClaudeResponse
	err := common.Unmarshal(data, &claudeResponse)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if claudeError := claudeResponse.GetClaudeError(); claudeError != nil && claudeError.Type != "" {
		return types.WithClaudeError(*claudeError, claudeEnvelopeStatusCode(httpResp))
	}
	info.ObserveResponseModel(claudeResponse.Model)
	maybeMarkClaudeRefusal(c, info, claudeResponse.StopReason)
	if claudeInfo.Usage == nil {
		claudeInfo.Usage = &dto.Usage{}
	}
	if claudeResponse.Usage != nil {
		claudeInfo.Usage.PromptTokens = claudeResponse.Usage.InputTokens
		claudeInfo.Usage.CompletionTokens = claudeResponse.Usage.OutputTokens
		claudeInfo.Usage.TotalTokens = claudeResponse.Usage.InputTokens + claudeResponse.Usage.OutputTokens
		claudeInfo.Usage.UsageSemantic = "anthropic"
		claudeInfo.Usage.BillingUsage = dto.CloneBillingUsage(claudeResponse.Usage.BillingUsage)
		if claudeInfo.Usage.BillingUsage == nil {
			claudeInfo.Usage.BillingUsage = dto.NewClaudeMessagesBillingUsage(claudeResponse.Usage)
		}
		claudeInfo.Usage.PromptTokensDetails.CachedTokens = claudeResponse.Usage.CacheReadInputTokens
		claudeInfo.Usage.PromptTokensDetails.CachedCreationTokens = claudeResponse.Usage.CacheCreationInputTokens
		claudeInfo.Usage.ClaudeCacheCreation5mTokens = claudeResponse.Usage.GetCacheCreation5mTokens()
		claudeInfo.Usage.ClaudeCacheCreation1hTokens = claudeResponse.Usage.GetCacheCreation1hTokens()
		claudeInfo.Usage.CompletionTokenDetails.ReasoningTokens = claudeResponse.Usage.GetThinkingTokens()
	}
	var responseData []byte
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		openaiResponse := ResponseClaude2OpenAI(&claudeResponse)
		openaiResponse.Usage = buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
		responseData, err = common.Marshal(openaiResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatOpenAIResponses:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatOpenAIResponses, &claudeResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responsesResponse, ok := convertResult.Value.(*dto.OpenAIResponsesResponse)
		if !ok {
			return types.NewError(fmt.Errorf("expected OpenAI Responses response, got %T", convertResult.Value), types.ErrorCodeBadResponseBody)
		}
		if responseID := helper.GetResponseID(c); responseID != "" {
			responsesResponse.ID = responseID
		}
		responseData, err = common.Marshal(responsesResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatClaude:
		responseData = data
	case types.RelayFormatGemini:
		{
			convertResult, convertErr := service.ConvertResponse(c, info, types.RelayFormatGemini, &claudeResponse)
			if convertErr != nil {
				return types.NewError(convertErr, types.ErrorCodeBadResponseBody)
			}
			geminiResponse, ok := convertResult.Value.(*dto.GeminiChatResponse)
			if !ok {
				return types.NewError(fmt.Errorf("expected Gemini generateContent response, got %T", convertResult.Value), types.ErrorCodeBadResponseBody)
			}
			responseData, err = common.Marshal(geminiResponse)
			if err != nil {
				return types.NewError(err, types.ErrorCodeBadResponseBody)
			}
		}
	}

	for i := range claudeResponse.Content {
		countClaudeContentBlockTools(info, &claudeResponse.Content[i])
	}
	if claudeResponse.Usage != nil {
		recordClaudeServerToolUse(info, claudeResponse.Usage.ServerToolUse)
	}

	service.IOCopyBytesGracefully(c, httpResp, responseData)
	return nil
}

func ClaudeHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	logger.LogDebug(c, "responseBody: %s", responseBody)
	handleErr := HandleClaudeResponseData(c, info, claudeInfo, resp, responseBody)
	if handleErr != nil {
		return nil, handleErr
	}
	return claudeInfo.Usage, nil
}

// claudeStreamRelayFormat is the format the client asked for, which the relay
// writes an error of the stream in. A stream without relay state cannot name
// one, and its client reads the Claude envelope.
func claudeStreamRelayFormat(info *relaycommon.RelayInfo) types.RelayFormat {
	if info == nil {
		return types.RelayFormatClaude
	}
	return info.RelayFormat
}
