package gemini

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// upstreamConcluded reports whether the upstream itself ended the answer. It is
// the fact a lane that has not yet written the client's terminal frame can act
// on: ResponseOutcome is recorded from the upstream's own finish reason, while
// DeliveredTerminal also requires the frame the client reads to have been
// flushed, and a lane that writes that frame after this handler returns has no
// delivery to read yet.
func upstreamConcluded(status *relaycommon.StreamStatus) bool {
	return status != nil && status.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted)
}

func geminiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, callback func(data string, geminiResponse *dto.GeminiChatResponse) bool) (*dto.Usage, *types.NewAPIError) {
	var usage = &dto.Usage{}
	var inlineOutput geminiInlineOutput
	var hasBillableUsageMetadata bool
	var streamErr error
	var accumulatedUsageMetadata *dto.GeminiUsageMetadata
	var grounding geminiGroundingCounter
	responseText := strings.Builder{}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var geminiResponse dto.GeminiChatResponse
		if err := common.UnmarshalJsonStr(data, &geminiResponse); err != nil {
			streamErr = fmt.Errorf("unmarshal Gemini stream response: %w", err)
			if upstreamConcluded(info.StreamStatus) {
				// The upstream already ended the answer, so a later frame it
				// cannot parse lost nothing the client still needed. It is not
				// an error of this request: the stream stops without one, which
				// keeps the error count and the consume log clean, and the lane
				// decides below whether the answer still reaches the client.
				logger.LogDebug(c, "Gemini stream frame after the upstream conclusion did not parse: %s", err.Error())
				sr.Stop(nil)
				return
			}
			sr.Stop(streamErr)
			return
		}

		if len(geminiResponse.Candidates) == 0 && geminiResponse.PromptFeedback != nil && geminiResponse.PromptFeedback.BlockReason != nil {
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_block_reason=%s", *geminiResponse.PromptFeedback.BlockReason))
		}
		info.ObserveResponseModel(gjson.Get(data, "modelVersion").Str)
		for _, candidate := range geminiResponse.Candidates {
			if candidate.FinishReason == nil || *candidate.FinishReason == "" || *candidate.FinishReason == "FINISH_REASON_UNSPECIFIED" {
				continue
			}
			switch *candidate.FinishReason {
			case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION":
				info.PerformanceBusinessRejection = true
			}
			info.StreamStatus.MarkCompleted()
		}

		// Commit on every frame so a client abort keeps the queries seen so far.
		grounding.observe(&geminiResponse)
		grounding.commit(info)
		countGeminiBillableFunctionCalls(info, &geminiResponse)

		// 统计图片和音频输出
		inlineOutput.observe(&geminiResponse)
		responseText.WriteString(geminiResponseUsageText(&geminiResponse))

		// 更新使用量统计
		if metadata := geminiResponse.GetUsageMetadata(); dto.HasGeminiUsageMetadataTokens(metadata) {
			accumulatedUsageMetadata = dto.MergeGeminiUsageMetadataNonZero(accumulatedUsageMetadata, metadata)
			mappedUsage := buildUsageFromGeminiMetadata(accumulatedUsageMetadata, info.GetEstimatePromptTokens())
			*usage = mappedUsage
			hasBillableUsageMetadata = true
		}

		if !callback(data, &geminiResponse) {
			if isGeminiDownstreamStop(c, info) {
				sr.Stop(nil)
				return
			}
			if info.StreamStatus.DeliveredTerminal() {
				// The client already read the frame that ended the answer, so a
				// write after it failed. Nothing the client still needs was
				// lost: the stream ended normally, and the health sample and the
				// request policy read the same verdict as the billing decision.
				sr.Done()
				return
			}
			streamErr = errors.New("Gemini stream callback stopped")
			sr.Stop(streamErr)
		}
	})
	info.StreamStatus.RequireTerminal()

	if !hasBillableUsageMetadata {
		if info.ReceivedResponseCount > 0 {
			usage = service.ResponseText2Usage(c, responseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		} else {
			usage = &dto.Usage{}
		}
		if inlineOutput.fillZeroCompletion(usage) {
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
			common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
		}
		attachEstimatedGeminiBillingUsage(usage)
	} else {
		patchGeminiZeroCompletionUsage(c, info, usage, responseText.String(), inlineOutput)
	}

	if streamErr != nil {
		// Usage is returned with the error so a caller that can still write the
		// failure inside an open response (the Responses lane) settles it. The
		// HTTP lanes return the error before PostTextConsumeQuota, so the usage
		// is dropped and the controller refunds the pre-consumed quota instead
		// of billing what the upstream delivered.
		//
		// The status is marked failed before the error leaves, so a completion
		// already recorded by an earlier frame cannot describe this stream —
		// unless that frame reached the client, or the upstream had already
		// ended the answer and the lane still owed the client its terminal
		// frame. DeliveredTerminal and upstreamConcluded are the two facts a
		// lane can act on, and the lane decides what an unfinished delivery
		// means for the request.
		if !info.StreamStatus.DeliveredTerminal() && !upstreamConcluded(info.StreamStatus) {
			info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponseBody), string(types.ErrorTypeNewAPIError), http.StatusInternalServerError)
		}
		return usage, types.NewOpenAIError(streamErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if info.StreamStatus != nil && !info.StreamStatus.IsNormalEnd() {
		logger.LogWarn(c, common.LogText("Gemini stream ended unexpectedly: %s", info.StreamStatus.Summary()))
	}

	return usage, nil
}

func isGeminiDownstreamStop(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if geminiClientLeft(c) {
		return true
	}
	return info != nil && info.StreamStatus != nil &&
		info.StreamStatus.EndReason() == relaycommon.StreamEndReasonClientGone
}

// geminiClientLeft reports whether the client is gone. The request context is
// the only fact that says so at a closing-frame write: the scanner records eof
// before that frame is written and SetEndReason is first-wins, so a hang-up at
// the frame itself leaves the end reason describing the upstream read.
func geminiClientLeft(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.Request.Context().Err() != nil
}

// geminiTruncatedStreamError names a Gemini stream that closed without an
// upstream finish reason. Only a frame the upstream itself completed closes a
// stream; one that stopped early is recorded as incomplete, and the outcome
// metrics classify it as a failure instead of a delivered answer.
const geminiTruncatedStreamError = "gemini stream ended without an upstream finish reason"

// answeredOnlyWithTheDoneMarker reports whether the upstream ended the stream
// on the chat end marker without writing a frame before it. Nothing was cut
// short in that stream, because it carried no frame at all, so the chat lane
// closes it with its own terminal chunk exactly as it closes an answer that did
// carry content. A stream that received frames and then ended on the marker was
// cut short and keeps the strict shape; SendResponseCount is reset per attempt,
// so a retry does not carry a count from the previous one.
func answeredOnlyWithTheDoneMarker(info *relaycommon.RelayInfo, status *relaycommon.StreamStatus) bool {
	return info.SendResponseCount == 0 &&
		status.ResponseOutcome() == string(relaycommon.ResponseOutcomeUnknown) &&
		!status.ResponseFailed() && !status.HasErrors() &&
		status.EndReason() == relaycommon.StreamEndReasonDone
}

// streamFailureRecorded reports whether the stream this request is relaying was
// already marked failed. It is the predicate every closing step of the shared
// handlers reads: the reader marks the failure as soon as it refuses an
// upstream frame, so a stream that reaches its closing code with the failure
// recorded was cut short and must end on the error frame alone.
func streamFailureRecorded(info *relaycommon.RelayInfo) bool {
	if info == nil || info.StreamStatus == nil {
		return false
	}
	return info.StreamStatus.ResponseFailed() || info.StreamStatus.HasErrors()
}
