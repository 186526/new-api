package claude

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/186526/new-api/common"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
)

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
		// Keep the cache breakdown already reported by message_start.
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
	if failure := service.EmptyStreamRefusal(c, info); failure != nil {
		return failure
	}
	completeClaudeStreamUsage(c, info, claudeInfo)

	if info.RelayFormat == types.RelayFormatOpenAI {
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
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		frameErr := HandleStreamResponseData(c, info, claudeInfo, data, resp)
		if frameErr == nil {
			return
		}
		// A late upstream error cannot undo a delivered answer.
		if info.StreamStatus.DeliveredTerminal() {
			info.StreamStatus.MarkHandlingFailed()
			sr.Done()
			return
		}
		// The controller writes a translated refusal exactly once.
		if refusalErr := ImageCeilingRefusalFor(claudeStreamRelayFormat(info), data); refusalErr != nil {
			err = frameErr
			sr.Done()
			return
		}
		// Every other error is a fault and is recorded.
		err = frameErr
		sr.Stop(frameErr)
	}, helper.WithProtocolTerminalRequired())
	if err != nil {
		return FinishFailedStream(c, info, claudeInfo, err)
	}

	switch info.StreamStatus.EndReason() {
	case relaycommon.StreamEndReasonScannerErr, relaycommon.StreamEndReasonTimeout:
		failure := types.NewErrorWithStatusCode(errors.New(claudeTruncatedStreamMessage), types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway)
		return FinishFailedStream(c, info, claudeInfo, failure)
	}
	if apiErr := HandleStreamFinalResponse(c, info, claudeInfo); apiErr != nil {
		return nil, apiErr
	}
	info.SetUpstreamReasoningContent(claudeInfo.ReasoningContent.String())
	return claudeInfo.Usage, nil
}
