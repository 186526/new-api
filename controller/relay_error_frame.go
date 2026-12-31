package controller

import (
	"encoding/json"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// writeRelayErrorFrame sends a failed request to the client in the one shape
// its format and its state allow. Before the first byte the response is still
// a whole error document with its own status and Content-Type. After it, the
// status and the headers are settled, so the error is one more frame of the
// body the client already reads and its shape follows the format alone: the
// header is never consulted, and a path that wrote bytes without asking for a
// stream, guarded audio or a search result, still ends on a frame instead of a
// bare document appended to its body.
func writeRelayErrorFrame(c *gin.Context, ws *websocket.Conn, format types.RelayFormat, apiError *types.NewAPIError) {
	upstreamURLs := common.UpstreamAddresses(c)
	if format != types.RelayFormatOpenAIRealtime && c.Writer.Written() {
		writeRelayStreamError(c, format, apiError)
		return
	}
	if format != types.RelayFormatOpenAIRealtime {
		c.Header("Content-Type", "application/json; charset=utf-8")
	}
	if common.ErrorShapeOf(c) == common.ErrorShapeGemini {
		common.WriteGeminiError(c, apiError.StatusCode, apiError.ToOpenAIError(upstreamURLs...).Message)
		return
	}
	switch format {
	case types.RelayFormatOpenAIRealtime:
		helper.WssError(c, ws, apiError.ToOpenAIError(upstreamURLs...))
	case types.RelayFormatClaude:
		c.JSON(apiError.StatusCode, gin.H{
			"type":  "error",
			"error": apiError.ToClaudeError(upstreamURLs...),
		})
	default:
		if common.AnswersInTypeSafeShape(c) {
			// A refusal the upstream wrote carries its own document, including
			// the field locations of a validation array, so the client reads
			// what the upstream said rather than a sentence about the status.
			if len(apiError.Metadata) > 0 && json.Valid(apiError.Metadata) {
				c.Data(apiError.StatusCode, "application/json; charset=utf-8", apiError.Metadata)
				return
			}
			openAIError := apiError.ToOpenAIError(upstreamURLs...)
			status := common.TypeSafeStatusForErrorCode(apiError.StatusCode, string(apiError.GetErrorCode()))
			common.WriteTypeSafeError(c, status, openAIError.Message)
			return
		}
		c.JSON(apiError.StatusCode, gin.H{
			"error": apiError.ToOpenAIError(upstreamURLs...),
		})
	}
}

// writeRelayStreamError sends the error as one more frame of a body the client
// already started reading. The frame follows the format the client asked for,
// and nothing here touches a header: the first byte settled them.
//
// A write that fails is only logged. The error frame is the relay's answer to a
// request that already failed, and the failure that produced it is the result
// the request settles with; turning a lost frame into another return value
// would let a client that hung up change how the request bills.
func writeRelayStreamError(c *gin.Context, format types.RelayFormat, apiError *types.NewAPIError) {
	// 心跳提交响应头后，最终错误继续通过同一个流返回。
	status, _ := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
	if status == nil {
		status = relaycommon.NewStreamStatus()
		common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)
	}
	status.MarkFailed(string(apiError.GetErrorCode()), string(apiError.GetErrorType()), apiError.StatusCode)
	upstreamURLs := common.UpstreamAddresses(c)
	switch format {
	case types.RelayFormatClaude:
		if err := helper.ClaudeData(c, dto.ClaudeResponse{Type: "error", Error: apiError.ToClaudeError(upstreamURLs...)}); err != nil {
			logger.LogError(c, common.LogText("error writing the final error frame: %s", err.Error()))
		}
	case types.RelayFormatOpenAIResponses:
		// A Responses stream ends on response.failed with its own envelope.
		if err := helper.ObjectData(c, gin.H{"type": "response.failed", "response": gin.H{"error": apiError.ToOpenAIError(upstreamURLs...)}}); err != nil {
			logger.LogError(c, common.LogText("error writing the final error frame: %s", err.Error()))
		}
	default:
		if err := helper.ObjectData(c, gin.H{"error": apiError.ToOpenAIError(upstreamURLs...)}); err != nil {
			logger.LogError(c, common.LogText("error writing the final error frame: %s", err.Error()))
		}
		if err := helper.Done(c); err != nil {
			logger.LogError(c, common.LogText("error writing the final error frame: %s", err.Error()))
		}
	}
}
