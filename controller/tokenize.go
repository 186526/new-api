package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// tokenizeRequest is the body of POST /v1/tokenize: a model and either a
// plain input string or the message list a Chat request would carry.
type tokenizeRequest struct {
	Model    string        `json:"model"`
	Input    string        `json:"input,omitempty"`
	Messages []dto.Message `json:"messages,omitempty"`
}

// Tokenize answers POST /v1/tokenize with the token count the relay would
// pre-consume for the same input. It counts locally through the same counter
// the relay uses and never selects a channel, so the figure is the exact
// tokenizer for an OpenAI-family model and the bundled estimate otherwise; see
// docs/endpoint-coverage.md.
func Tokenize(c *gin.Context) {
	var request tokenizeRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeTokenizeError(c, http.StatusBadRequest, err.Error())
		return
	}
	if request.Model == "" {
		writeTokenizeError(c, http.StatusBadRequest, "model is required")
		return
	}
	if request.Input == "" && len(request.Messages) == 0 {
		writeTokenizeError(c, http.StatusBadRequest, "input or messages is required")
		return
	}
	if !tokenAllowsModel(c, request.Model) {
		writeTokenizeError(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenModelForbidden, map[string]any{"Model": request.Model}))
		return
	}

	messages := request.Messages
	if request.Input != "" {
		messages = []dto.Message{{Role: "user", Content: request.Input}}
	}
	chatRequest := &dto.GeneralOpenAIRequest{Model: request.Model, Messages: messages}
	info := relaycommon.GenRelayInfoOpenAI(c, chatRequest)
	tokens, err := service.CountRequestToken(c, chatRequest.GetTokenCountMeta(), info)
	if err != nil {
		writeTokenizeError(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "tokenize", "model": request.Model, "tokens": tokens})
}

// tokenAllowsModel repeats the token model limit Distribute applies, because
// this route answers before a channel is selected.
func tokenAllowsModel(c *gin.Context, modelName string) bool {
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return true
	}
	stored, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
	if !ok {
		return false
	}
	limits, ok := stored.(map[string]bool)
	if !ok {
		return false
	}
	return middleware.TokenModelLimitAllows(limits, modelName)
}

func writeTokenizeError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"error": gin.H{
		"message": common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)),
		"type":    "invalid_request_error",
	}})
}
