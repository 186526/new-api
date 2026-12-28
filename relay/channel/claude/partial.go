package claude

import (
	"github.com/186526/new-api/common"
	"github.com/186526/new-api/logger"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
)

// A partial answer or an independently charged tool needs settlement.
// A translated refusal or failed downstream write keeps its local handling.
func FinishFailedStream(ctx *gin.Context, info *relaycommon.RelayInfo, response *ClaudeResponseInfo, failure *types.NewAPIError) (*dto.Usage, *types.NewAPIError) {
	status := info.StreamStatus
	if status.DeliveredTerminal() {
		completeClaudeStreamUsage(ctx, info, response)
		return response.Usage, nil
	}
	if types.IsSkipRetryError(failure) || status.Observation().CancelSource == relaycommon.StreamCancelSourceWriteError {
		return nil, failure
	}
	if !status.OutputDelivered() && !service.SettleEmptyStreamTools(ctx, info) {
		if ctx.Writer.Written() {
			types.ErrOptionWithSkipRetry()(failure)
		}
		return nil, failure
	}
	if !status.ResponseFailed() {
		status.MarkLocalFailure(string(failure.GetErrorCode()), string(failure.GetErrorType()), failure.StatusCode)
	}
	if !claudeClientLeft(ctx) {
		if err := writePartialFailure(ctx, info.RelayFormat, failure); err != nil {
			logger.LogError(ctx, common.LogText("error writing the final error frame: %s", err.Error()))
		}
	}
	completeClaudeStreamUsage(ctx, info, response)
	info.SetUpstreamReasoningContent(response.ReasoningContent.String())
	return response.Usage, nil
}

func writePartialFailure(ctx *gin.Context, format types.RelayFormat, failure *types.NewAPIError) error {
	upstream := common.UpstreamAddresses(ctx)
	switch format {
	case types.RelayFormatClaude:
		return helper.ClaudeData(ctx, dto.ClaudeResponse{Type: "error", Error: failure.ToClaudeError(upstream...)})
	case types.RelayFormatOpenAI:
		if err := helper.ObjectData(ctx, gin.H{"error": failure.ToOpenAIError(upstream...)}); err != nil {
			return err
		}
		return helper.Done(ctx)
	case types.RelayFormatGemini:
		return helper.ObjectData(ctx, gin.H{"error": gin.H{"code": failure.StatusCode, "message": failure.ToOpenAIError(upstream...).Message}})
	case types.RelayFormatOpenAIResponses:
		return helper.ObjectData(ctx, gin.H{"type": "response.failed", "response": gin.H{"error": failure.ToOpenAIError(upstream...)}})
	}
	return nil
}
