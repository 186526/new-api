package controller

import (
	"net/http"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/service"

	"github.com/gin-gonic/gin"
)

// CountClaudeTokens implements Anthropic's token-counting utility endpoint.
// It deliberately skips upstream generation and billing; callers use this
// endpoint to size prompts before creating a Message.
func CountClaudeTokens(c *gin.Context) {
	request, err := helper.GetAndValidateClaudeRequest(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "invalid_request_error",
				"message": common.MessageWithRequestId(err.Error(), c.GetString(common.RequestIdKey)),
			},
		})
		return
	}

	// The count must size what the relay would send: context_management edits
	// and tool pairing run before the request leaves the gateway.
	if _, err := relayconvert.ApplyContextManagement(c.Request.Context(), request, 0); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "invalid_request_error",
				"message": common.MessageWithRequestId(err.Error(), c.GetString(common.RequestIdKey)),
			},
		})
		return
	}
	relayconvert.SanitizeClaudeHistory(c.Request.Context(), request)
	relayconvert.ClearContextManagementMember(request)
	info := relaycommon.GenRelayInfoClaude(c, request)
	inputTokens, err := service.CountRequestToken(c, request.GetTokenCountMeta(), info)
	if err != nil {
		statusCode, errType := http.StatusInternalServerError, "api_error"
		if service.IsMediaInputError(err) {
			statusCode, errType = http.StatusBadRequest, "invalid_request_error"
		}
		c.JSON(statusCode, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    errType,
				"message": common.MessageWithRequestId(err.Error(), c.GetString(common.RequestIdKey)),
			},
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{"input_tokens": inputTokens})
}

// CountGeminiTokens answers Gemini's countTokens utility endpoint. Like
// CountClaudeTokens it counts the request locally and returns before any
// channel is selected, pre-consumed or settled: a client calls it to size a
// prompt, not to generate content.
//
// What totalTokens is: service.CountRequestTokenWithoutMedia runs the counter the
// relay pre-consumes with, minus any read of the request's media, so a call
// neither downloads a file nor decodes an inline part and the same body answers
// the same number wherever it is sent from. The figure is an estimate, not
// Gemini's tokenizer. For a Gemini model its text comes from tokenkit's family
// weights (tokenkit/tokenkit.go familyWeights), calibrated against English
// agent traffic: Chinese is counted at 0.93 tokens per character, below what
// Gemini spends, so it is undercounted. An inline image is priced from its
// declared media resolution when the model has one, and otherwise from a
// 1024×1024 assumption, so a larger image is undercounted and a smaller one
// overcounted. A part that addresses its media by fileData is not counted at
// all, because the count never reads a file and a URI alone says nothing about
// what is behind it, so a request carrying one is refused rather than answered
// with a number that omits it. Media in systemInstruction is refused in either
// form, because that field is counted as text alone: neither the bytes nor a URI
// there reaches the count. Both rules hold at the positions the counter reads —
// a part at the top level and one level into a function response. Media replayed
// deeper is neither counted nor refused, because the counter stops at that same
// depth and a refusal there would name a position this endpoint never promised
// to count. Google documents its own multimodal count as an estimate that need
// not match what is billed, and its CountTokensResponse
// (totalTokens, totalBillableCharacters, promptTokensDetails, cacheTokensDetails)
// carries no field that marks an estimate, so the bound lives here. A client may
// size a prompt with this number; it may not settle a quota against it.
//
// What it does enforce: the route sits before Distribute, so the two checks
// Distribute makes without a channel are made here — the token's model grants
// and whether the gateway serves the model at all.
func CountGeminiTokens(c *gin.Context) {
	// Distribute names the model before the route runs; this route answers
	// before Distribute, so the name is read from the path it was asked for.
	// The counter selects its weights from it, so a Gemini model is counted
	// with the Gemini family rather than the unknown one.
	modelName := strings.TrimPrefix(strings.TrimSuffix(c.Param("path"), ":countTokens"), "/")
	if modelName == "" {
		writeGeminiCountTokensError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "model name is required")
		return
	}
	member, resolveErr := middleware.ResolveVirtualHTTP(c, modelName)
	if resolveErr != nil {
		writeGeminiCountTokensError(c, http.StatusForbidden, "PERMISSION_DENIED", i18n.T(c, i18n.MsgGatewayVirtualDenied))
		return
	}
	modelName = member
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)

	if message := geminiCountTokensTokenForbidden(c, modelName); message != "" {
		writeGeminiCountTokensError(c, http.StatusForbidden, "PERMISSION_DENIED", message)
		return
	}
	served, err := geminiCountTokensModelServed(c, modelName)
	if err != nil {
		writeGeminiCountTokensError(c, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	if !served {
		writeGeminiCountTokensError(c, http.StatusNotFound, "NOT_FOUND",
			i18n.T(c, i18n.MsgDistributorModelNotFound, map[string]any{"Model": modelName}))
		return
	}

	request, err := helper.GetAndValidateGeminiRequest(c)
	if err != nil {
		writeGeminiCountTokensError(c, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	// GetTokenCountMeta reads Contents only, so a batch body would answer zero.
	// countTokens has no batch form upstream, so the shape is refused rather
	// than answered with a number that describes none of its elements.
	if len(request.Requests) > 0 {
		writeGeminiCountTokensError(c, http.StatusBadRequest, "INVALID_ARGUMENT",
			"batch requests are not supported by countTokens; send one prompt per call")
		return
	}
	if refusal := geminiCountTokensMediaRefusal(request); refusal != "" {
		writeGeminiCountTokensError(c, http.StatusBadRequest, "INVALID_ARGUMENT", refusal)
		return
	}

	info := relaycommon.GenRelayInfoGemini(c, request)
	// countTokens sizes a prompt; it never streams, so the query must not decide
	// the answer. Gemini clients send ?alt=sse on every call, and IsStream is
	// read from it, which would otherwise make the counter measure image bytes
	// for one caller and price them flat for another — two answers to one
	// question. Both the flag and the context key are pinned to the non-streaming
	// value the generateContent pre-consume uses.
	info.IsStream = false
	common.SetContextKey(c, constant.ContextKeyIsStream, false)
	totalTokens, err := service.CountRequestTokenWithoutMedia(c, request.GetTokenCountMeta(), info)
	if err != nil {
		writeGeminiCountTokensError(c, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{"totalTokens": totalTokens})
}

// geminiCountTokensTokenForbidden repeats the token model-limit check Distribute
// performs (middleware/distributor.go), so a restricted token is refused here
// with the same answer it gets from a relay that selects a channel. It returns
// "" when the token may count modelName.
func geminiCountTokensTokenForbidden(c *gin.Context, modelName string) string {
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return ""
	}
	value, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
	if !ok {
		return i18n.T(c, i18n.MsgDistributorTokenNoModelAccess)
	}
	limit, _ := value.(map[string]bool)
	if limit == nil {
		limit = map[string]bool{}
	}
	if middleware.TokenModelLimitAllows(limit, modelName) {
		return ""
	}
	return i18n.T(c, i18n.MsgDistributorTokenModelForbidden, map[string]any{"Model": modelName})
}

// geminiCountTokensModelServed reports whether any group this request can use
// has the model configured on a channel, enabled or not. It uses the same
// predicate the channel selector uses to tell a typo from a capacity problem,
// so countTokens and generateContent agree on which names exist.
func geminiCountTokensModelServed(c *gin.Context, modelName string) (bool, error) {
	groups := []string{common.GetContextKeyString(c, constant.ContextKeyUsingGroup)}
	if groups[0] == "auto" {
		groups = service.GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup))
	}
	return model.IsModelConfiguredForGroups(groups, modelName)
}

// geminiCountTokensMediaRefusal reports why the request cannot be counted, or ""
// when it can. It walks every part position the counter reads, so the positions
// and their rules sit in one place instead of drifting apart across helpers:
// systemInstruction and contents, and under each, the parts a function response
// replays. GetTokenCountMeta reads systemInstruction as text alone, so media
// there is counted by neither form and is refused; in contents and a replayed
// function response an inline part is priced, so only fileData is refused, which
// the counter cannot read and the URI alone cannot size.
//
// A functionResponse is expanded once, as GetTokenCountMeta and
// countGeminiImages both do, and not further: FunctionResponse.Parts is raw
// JSON, so its depth is the caller's to choose, and decoding it again at every
// level would parse the rest of the tree once per level. A deeper part is left
// alone, which answers 200 without counting it — the same place the counter and
// the generation lane stop, since refusing a position they never read would be
// refusing what this endpoint never promised to count.
func geminiCountTokensMediaRefusal(request *dto.GeminiChatRequest) string {
	const (
		fileDataRefusal = "fileData parts are not supported by countTokens; a file addressed by URI cannot be counted from the request, so send the bytes as inlineData"
		systemRefusal   = "media in systemInstruction cannot be counted by countTokens, which reads systemInstruction text alone; send it in contents as inlineData"
	)
	// walk reports the first part that stops the count, looking one level into a
	// function response and no deeper. refuseInline marks the systemInstruction
	// side, where media is refused in either form and the answer says where to
	// move it: advising inlineData there would send the caller to a shape this
	// same check refuses.
	walk := func(parts []dto.GeminiPart, refuseInline bool) string {
		stops := func(part dto.GeminiPart) bool {
			return part.FileData != nil || (part.InlineData != nil && refuseInline)
		}
		for _, part := range parts {
			if stops(part) {
				if refuseInline {
					return systemRefusal
				}
				return fileDataRefusal
			}
			if part.FunctionResponse == nil || len(part.FunctionResponse.Parts) == 0 {
				continue
			}
			var replayed []dto.GeminiPart
			if err := common.Unmarshal(part.FunctionResponse.Parts, &replayed); err != nil {
				continue
			}
			for _, replayedPart := range replayed {
				if stops(replayedPart) {
					if refuseInline {
						return systemRefusal
					}
					return fileDataRefusal
				}
			}
		}
		return ""
	}
	if request.SystemInstructions != nil {
		if refusal := walk(request.SystemInstructions.Parts, true); refusal != "" {
			return refusal
		}
	}
	for _, content := range request.Contents {
		if refusal := walk(content.Parts, false); refusal != "" {
			return refusal
		}
	}
	return ""
}

// writeGeminiCountTokensError writes the Gemini error envelope: a numeric code
// and the google.rpc.Code name for the same failure. The countTokens contract
// has no error shape of its own, so it answers with the one every other Gemini
// endpoint uses.
func writeGeminiCountTokensError(c *gin.Context, status int, code string, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"code":    status,
			"message": common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)),
			"status":  code,
		},
	})
}
