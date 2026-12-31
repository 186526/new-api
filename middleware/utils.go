package middleware

import (
	"net/http"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/dto"
	"github.com/186526/new-api/logger"
	pluginruntime "github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func abortWithOpenAiMessage(c *gin.Context, statusCode int, message string, code ...types.ErrorCode) {
	codeStr := ""
	if len(code) > 0 {
		codeStr = string(code[0])
	}
	userId := c.GetInt("id")
	_, preparedPluginRoute := c.Get(pluginruntime.ContextKeyRouteRequest)
	if !preparedPluginRoute || !RespondTaskPluginError(c, &dto.TaskError{
		Code:       codeStr,
		Message:    message,
		StatusCode: statusCode,
	}) {
		if common.ErrorShapeOf(c) == common.ErrorShapeGemini {
			common.WriteGeminiError(c, statusCode, message)
		} else if common.AnswersInTypeSafeShape(c) {
			common.WriteTypeSafeError(c, statusCode, message)
		} else if answersInClaudeShape(c) {
			c.JSON(statusCode, gin.H{
				"type": "error",
				"error": types.ClaudeError{
					Type:    types.ClaudeErrorTypeOf(statusCode, types.ErrorCode(codeStr)),
					Message: common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)),
				},
			})
		} else {
			c.JSON(statusCode, gin.H{
				"error": gin.H{
					"message": common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)),
					"type":    "new_api_error",
					"code":    codeStr,
				},
			})
		}
	}
	c.Abort()
	logger.LogError(c.Request.Context(), common.LogText("user %d | %s", userId, message))
}

// claudeMessagesPathPrefix is the path the router serves the Claude Messages
// contract on. Authentication and channel selection refuse a request before
// controller.Relay reads its relay format, so every early refusal has to tell
// the two envelopes apart by the path alone.
const claudeMessagesPathPrefix = "/v1/messages"

// answersInClaudeShape reports whether the request is answered in the Claude
// error envelope. The console playground relays under its own namespace, so the
// path is mapped onto the API path it relays before the prefix is compared.
func answersInClaudeShape(c *gin.Context) bool {
	return strings.HasPrefix(common.NormalizeRelayPath(c.Request.URL.Path), claudeMessagesPathPrefix)
}

// invalidRequestStatus is the status of a request whose body could not be
// read or parsed: 413 when the body exceeds MAX_REQUEST_BODY_MB, else 400.
func invalidRequestStatus(err error) int {
	if common.IsRequestBodyTooLargeError(err) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func abortWithMidjourneyMessage(c *gin.Context, statusCode int, code int, description string) {
	c.JSON(statusCode, gin.H{
		"description": description,
		"type":        "new_api_error",
		"code":        code,
	})
	c.Abort()
	logger.LogError(c.Request.Context(), description)
}
