package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	appmetrics "github.com/QuantumNous/new-api/pkg/metrics"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	case relayconstant.RelayModeAlphaSearch:
		err = relay.AlphaSearchHelper(c, info)
	case relayconstant.RelayModeToolsSearch, relayconstant.RelayModeToolsFetch:
		err = relay.DeepSeekToolsHelper(c, info)
	case relayconstant.RelayModeSystemOne:
		err = relay.SystemOneHelper(c, info)
	case relayconstant.RelayModeMoonshotSearch, relayconstant.RelayModeMoonshotFetch:
		err = relay.MoonshotServiceHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = relay.GeminiEmbeddingHandler(c, info)
	} else {
		err = relay.GeminiHelper(c, info)
	}
	return err
}

func Relay(c *gin.Context, relayFormat types.RelayFormat) {

	requestId := c.GetString(common.RequestIdKey)
	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError *types.NewAPIError
		ws          *websocket.Conn
	)

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
		service.MarkDownstreamUpgraded(c)
	}

	defer func() {
		if newAPIError != nil {
			service.RecordRequestPolicyTermination(c, newAPIError)
			logger.LogError(c, common.LogText("relay error: %s", common.LocalLogPreview(newAPIError.Error())))
			newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
			writeRelayErrorFrame(c, ws, relayFormat, newAPIError)
		}
	}()

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithStatusCode(http.StatusBadRequest), types.ErrOptionWithSkipRetry())
		}
		return
	}

	relayInfo, err := relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}

	defer func() {
		recovered := recover()
		resultErr := newAPIError
		if recovered != nil {
			resultErr = types.NewError(fmt.Errorf("relay panic: %v", recovered), types.ErrorCodeBadResponse)
		}
		if relayFormat != types.RelayFormatOpenAIRealtime {
			perfmetrics.RecordRelayResult(c.Request.Context(), relayInfo, resultErr, perfmetrics.RequestLabels{
				Username:         c.GetString("username"),
				ChannelID:        common.GetContextKeyInt(c, constant.ContextKeyChannelId),
				ChannelName:      common.GetContextKeyString(c, constant.ContextKeyChannelName),
				RequestBodyBytes: common.GetRequestBodyBytes(c),
			})
		}
		if recovered != nil {
			panic(recovered)
		}
	}()

	preprocessing := relay.NewRequestPreprocessing(relayInfo)
	defer preprocessing.Close()
	if newAPIError = relay.PrepareRequestBilling(c, relayInfo); newAPIError != nil {
		return
	}
	// The refund runs before the recovery above, because defers unwind last-in
	// first: this one was registered after it. A panic here would therefore
	// skip the refund and leave the pre-consumed quota with the gateway, so the
	// panic is recovered here, refunded like any other final failure, and
	// re-raised for the handler above to report. The recovery defer cannot do
	// this instead: by the time it runs, the billing session has been left
	// untouched and assigning a result there cannot settle it.
	defer func() {
		recovered := recover()
		if recovered == nil {
			newAPIError = relay.RefundFailedRequestBilling(c, relayInfo, newAPIError)
			return
		}
		relay.RefundFailedRequestBilling(c, relayInfo, types.NewError(fmt.Errorf("relay panic: %v", recovered), types.ErrorCodeBadResponse))
		panic(recovered)
	}()

	if group, builtin := service.BuiltinToolsGroup(c); builtin {
		relayInfo.UsingGroup = group
		newAPIError = relayHandler(c, relayInfo)
		return
	}

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: common.NormalizeRelayPath(c.Request.URL.Path),
		Retry:       common.GetPointer(0),
	}
	relayInfo.LastError = nil
	// attemptIndex counts the attempts of this request. The retry counter of
	// retryParam restarts inside every Auto group, so it cannot size the header
	// wait of a retry that crossed into the next group.
	attemptIndex := 0

relayAttempts:
	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		relayInfo.StreamStatus = nil
		relayInfo.PerformanceBusinessRejection = false
		relayInfo.PerformanceOutputTokens = 0
		relay.ResetRequestAttemptObservations(relayInfo)
		relayInfo.RetryIndex = attemptIndex
		attemptIndex++
		// A canceled client reads no further attempt, and the canceled context
		// fails every attempt that would follow, so the loop stops before a
		// channel is selected and the body is read again.
		if requestErr := c.Request.Context().Err(); requestErr != nil {
			newAPIError = types.NewErrorWithStatusCode(requestErr, types.ErrorCodeDoRequestFailed, http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
			break
		}
		channel, channelErr := getChannel(c, relayInfo, retryParam)
		if channelErr != nil {
			logger.LogError(c, channelErr.Error())
			newAPIError = channelErr
			break
		}
		service.AppendUsedChannel(c, channel.Id)
		retryParam.AttemptedChannelIDs = append(retryParam.AttemptedChannelIDs, channel.Id)
		if billingErr := service.PrepareTieredBillingForSelectedGroup(c, relayInfo); billingErr != nil {
			newAPIError = billingErr
			break
		}

		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			} else {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		restoreRequest, preprocessErr := preprocessing.ApplyForAttempt(c, relayInfo)
		if preprocessErr != nil {
			newAPIError = preprocessErr
			break
		}
		attemptStart := time.Now()
		newAPIError = func() *types.NewAPIError {
			var attemptErr *types.NewAPIError
			defer restoreRequest()
			finishResponse := middleware.StartHTTPResponseRedaction(c, relayFormat)
			cleanEOF := false
			defer func() { finishResponse(cleanEOF) }()
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				attemptErr = relay.WssHelper(c, relayInfo)
			case types.RelayFormatClaude:
				attemptErr = relay.ClaudeHelper(c, relayInfo)
			case types.RelayFormatGemini:
				attemptErr = geminiRelayHandler(c, relayInfo)
			default:
				attemptErr = relayHandler(c, relayInfo)
			}
			stream := relayInfo.StreamStatus
			cleanEOF = attemptErr == nil && stream != nil && stream.EndReason() == relaycommon.StreamEndReasonEOF && !stream.HasErrors()
			return attemptErr
		}()
		if !relayInfo.IsChannelTest {
			appmetrics.ObserveUpstreamAttempt(appmetrics.UpstreamAttempt{
				Model:       relayInfo.OriginModelName,
				ChannelID:   channel.Id,
				ChannelName: channel.Name,
				Outcome:     string(perfmetrics.ClassifyRelayOutcome(c.Request.Context(), relayInfo, newAPIError)),
				Duration:    time.Since(attemptStart),
			})
		}

		if newAPIError == nil {
			service.MarkRequestPolicySuccess(c, relayInfo.StreamStatus)
			relayInfo.LastError = nil
			return
		}

		// The upstream answered, so the attempt above is counted whatever comes
		// next; the client reads an image ceiling as a context overflow instead
		// of a 400 it cannot act on, which also settles the retry decision below.
		newAPIError = relay.TranslateUpstreamImageLimitError(newAPIError)
		relay.RecordUpstreamImageCeiling(channel.Id, relayInfo.OriginModelName, newAPIError)
		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		relayInfo.LastError = newAPIError

		decision := service.DecideRelayRetry(c, newAPIError, common.RetryTimes-retryParam.GetRetry())
		service.RecordPolicyFailure(c, channel.Id, newAPIError, decision)
		processChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError, relayInfo)

		if decision.Action != "retry" {
			break
		}
		if delay := service.RetryBackoff(newAPIError, retryParam.GetRetry()); delay > 0 {
			select {
			case <-time.After(delay):
			case <-c.Request.Context().Done():
				break relayAttempts
			}
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := common.LogText("retry: %s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}
}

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

	info := relaycommon.GenRelayInfoClaude(c, request)
	inputTokens, err := service.CountRequestToken(c, request.GetTokenCountMeta(), info)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "api_error",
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

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime", "responses"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	if info.ChannelMeta == nil {
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		channel := &model.Channel{
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}
		service.RequestPolicy(c).BeginAttempt(channel, info.UsingGroup)
		return channel, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)
	if errors.Is(err, service.ErrWebSearchGroupDisabled) {
		return nil, types.NewErrorWithStatusCode(errors.New(i18n.T(c, service.WebSearchGroupDisabledMessage)), service.WebSearchGroupDisabledCode, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if err != nil {
		return nil, types.NewError(errors.New(i18n.T(c, i18n.MsgRelayRetryGetChannelFailed, map[string]any{"Group": selectGroup, "Model": info.OriginModelName, "Error": err.Error()})), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		messageID := i18n.MsgRelayRetryNoAvailableChannel
		if len(retryParam.AttemptedChannelIDs) > 0 {
			messageID = i18n.MsgRelayRetryAllChannelsFailed
		}
		message := i18n.T(c, messageID, map[string]any{"Group": selectGroup, "Model": info.OriginModelName})
		if message == "" {
			message = messageID
		}
		return nil, types.NewError(errors.New(message), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	service.RequestPolicy(c).BeginAttempt(channel, selectGroup)
	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	return channel, nil
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	service.ProcessChannelError(c, channelError, err, relayInfo)
}

func RelayMidjourney(c *gin.Context) {
	policy := service.RequestPolicy(c)
	defer func() {
		if policy.Attempts > 0 && !policy.Successful {
			service.RecordRequestPolicyTermination(c, types.NewErrorWithStatusCode(errors.New("Midjourney submission failed"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway, types.ErrOptionWithSkipRetry()))
		}
	}()
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	var mjErr *taskdto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	case relayconstant.RelayModeSwapFace:
		mjErr = relay.RelaySwapFace(c, relayInfo)
	default:
		mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
	}
	//err = relayMidjourneySubmit(c, relayMode)
	log.Println(mjErr)
	if mjErr != nil {
		policy.Successful = false
		statusCode := http.StatusBadRequest
		if mjErr.Code == 30 {
			mjErr.Result = i18n.T(c, i18n.MsgRelayGroupSaturated)
			statusCode = http.StatusTooManyRequests
		}
		c.JSON(statusCode, gin.H{
			"description": fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result),
			"type":        "upstream_error",
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, common.LogText("relay error (channel #%d, status code %d): %s", channelId, statusCode, fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)))
	}
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	// The web fallback may already have applied static-asset cache headers.
	// A missing API or asset can appear after an upgrade; never cache its 404.
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate, private, max-age=0")
	c.Header("Pragma", "no-cache")
	c.Header("Expires", "0")
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

// RelayTaskPluginEndpoint keeps unclaimed shared-endpoint traffic on its
// existing handler while claimed requests enter the generation-pinned
// host-owned protocol bridge.
func RelayTaskPluginEndpoint(c *gin.Context, fallback gin.HandlerFunc) {
	pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint)
	if !exists {
		fallback(c)
		return
	}
	pinned, ok := pinnedValue.(pluginruntime.PinnedEndpoint)
	if !ok || pinned.Plugin == nil || pinned.Generation == nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{
				"message": "Task protocol request failed",
				"type":    "new_api_error",
				"code":    "task_protocol_error",
			},
		})
		return
	}
	switch pinned.Protocol {
	case "openai_responses":
		serveTaskPluginProtocol(c, pinned, defaultPluginProtocolBridgeDeps())
	case pluginruntime.ProtocolOpenAIImage:
		serveTaskPluginImageProtocol(c, pinned, defaultPluginProtocolBridgeDeps())
	default:
		fallback(c)
	}
}

func RelayTaskFetch(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskErr := relay.RelayTaskFetch(c, relayInfo.RelayMode); taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

type taskSubmissionOutcome struct {
	Result    *relay.TaskSubmitResult
	Task      *model.Task
	RelayInfo *relaycommon.RelayInfo
}

func RelayTask(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		respondTaskSubmissionError(c, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if action := c.GetString("task_action"); action != "" {
		relayInfo.Action = action
	}

	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskSubmissionError(c, taskErr)
		return
	}
	if taskErr := relay.ApplyOriginTaskAffinity(c, relayInfo); taskErr != nil {
		respondTaskSubmissionError(c, taskErr)
		return
	}

	outcome, taskErr := executeTaskSubmission(c, relayInfo)
	if taskErr != nil {
		respondTaskSubmissionError(c, taskErr)
		return
	}
	presentTaskSubmission(c, outcome)
}

// executeTaskSubmission owns the retry, billing, and persistence lifecycle.
// It deliberately performs no client response writes so JSON and protocol
// presenters share the same durable task barrier. Its cancellation semantics
// come from c.Request.Context: native task endpoints use the client context,
// while the Responses bridge supplies an independently bounded context.
func executeTaskSubmission(c *gin.Context, relayInfo *relaycommon.RelayInfo) (*taskSubmissionOutcome, *taskdto.TaskError) {
	return executeTaskSubmissionWith(c, relayInfo, relay.RelayTaskSubmit)
}

type taskSubmitAttempt func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *taskdto.TaskError)

func executeTaskSubmissionWith(
	c *gin.Context,
	relayInfo *relaycommon.RelayInfo,
	submit taskSubmitAttempt,
) (*taskSubmissionOutcome, *taskdto.TaskError) {
	policy := service.RequestPolicy(c)
	diagnostics := newTaskPluginSubmitDiagnostics(c)
	diagnostics.start(relayInfo)
	var result *relay.TaskSubmitResult
	var taskErr *taskdto.TaskError
	durable := false
	stage := "start"
	defer func() {
		if !durable && relayInfo.Billing != nil {
			diagnostics.refund(stage)
			relayInfo.Billing.Refund(c)
		}
	}()
	stage = "before_attempt"
	if requestErr := c.Request.Context().Err(); requestErr != nil {
		diagnostics.cancelled("before_attempt", 0)
		return nil, service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
	}

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: common.NormalizeRelayPath(c.Request.URL.Path),
		Retry:       common.GetPointer(0),
	}
	attemptIndex := 0

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		relayInfo.RetryIndex = attemptIndex
		attemptIndex++
		relayInfo.RuntimeHeadersOverride = nil
		relayInfo.UseRuntimeHeadersOverride = false

		stage = "select_channel"
		if requestErr := c.Request.Context().Err(); requestErr != nil {
			diagnostics.cancelled("before_attempt", retryParam.GetRetry()+1)
			taskErr = service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
			break
		}
		var channel *model.Channel

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			channel = lockedCh
			policy.BeginAttempt(channel, relayInfo.UsingGroup)
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", channelErr.StatusCode)
				break
			}
		}
		diagnostics.attempt(retryParam.GetRetry()+1, channel, relayInfo.LockedChannel != nil)

		service.AppendUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			stage = "read_body"
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		stage = "submit"
		result, taskErr = submit(c, relayInfo)
		if requestErr := c.Request.Context().Err(); requestErr != nil {
			diagnostics.cancelled("after_submit", retryParam.GetRetry()+1)
			taskErr = service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
			break
		}
		if taskErr == nil {
			diagnostics.attemptSucceeded(retryParam.GetRetry()+1, result)
			break
		}

		taskAPIError := taskSubmissionAPIError(taskErr)
		relayInfo.LastError = taskAPIError
		decision := decideTaskRetry(c, taskErr, common.RetryTimes-retryParam.GetRetry())
		service.RecordPolicyFailure(c, channel.Id, taskAPIError, decision)
		if !taskErr.LocalError {
			processChannelError(c,
				*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()),
				taskAPIError,
				relayInfo)
		}

		willRetry := decision.Action == "retry"
		diagnostics.attemptFailed(retryParam.GetRetry()+1, channel, taskErr, willRetry)
		if !willRetry {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := common.LogText("retry: %s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	if taskErr != nil {
		diagnostics.failed(stage, "task_error", taskErr, false)
		return nil, taskErr
	}
	if result == nil {
		taskErr = service.TaskErrorWrapperLocal(errors.New("task submission returned no result"), "task_submit_failed", http.StatusInternalServerError)
		diagnostics.failed("submit", "missing_result", taskErr, false)
		return nil, taskErr
	}
	if requestErr := c.Request.Context().Err(); requestErr != nil {
		diagnostics.cancelled("before_reserve", retryParam.GetRetry()+1)
		return nil, service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
	}

	// Reserve any submit-time upward billing adjustment before persistence.
	// This keeps insertion failures fully refundable while ensuring settlement
	// after the barrier normally has a zero positive delta.
	if relayInfo.Billing != nil {
		stage = "reserve"
		diagnostics.reserve("reserve_start", result.Quota)
		if reserveErr := relayInfo.Billing.Reserve(result.Quota); reserveErr != nil {
			common.SysError(common.LogText("reserve adjusted task billing error: %s", reserveErr.Error()))
			taskErr = service.TaskErrorWrapperLocal(errors.New("insufficient quota for adjusted task cost"), string(types.ErrorCodeInsufficientUserQuota), http.StatusForbidden)
			diagnostics.failed("reserve", "insufficient_quota", taskErr, false)
			return nil, taskErr
		}
		diagnostics.reserve("reserve_complete", result.Quota)
	}
	if requestErr := c.Request.Context().Err(); requestErr != nil {
		diagnostics.cancelled("before_insert", retryParam.GetRetry()+1)
		return nil, service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
	}

	stage = "insert"
	task := model.InitTask(result.Platform, relayInfo)
	task.PrivateData.Execution = service.TaskExecutionSnapshotFromContext(c)
	task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
	task.PrivateData.BillingSource = relayInfo.BillingSource
	task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
	task.PrivateData.TokenId = relayInfo.TokenId
	task.PrivateData.NodeName = common.NodeName
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		ModelPrice:      relayInfo.PriceData.ModelPrice,
		GroupRatio:      relayInfo.PriceData.GroupRatioInfo.GroupRatio,
		ModelRatio:      relayInfo.PriceData.ModelRatio,
		OtherRatios:     relayInfo.PriceData.OtherRatios(),
		OriginModelName: relayInfo.OriginModelName,
		PerCallBilling:  common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice,
		TieredSnapshot:  relayInfo.TieredBillingSnapshot,
	}
	task.Quota = result.Quota
	task.Data = result.TaskData
	if len(result.PluginState) > 0 {
		task.PrivateData.PluginState = result.PluginState
	}
	task.Action = relayInfo.Action
	if immediate := result.Immediate; immediate != nil {
		task.Status = model.TaskStatus(immediate.Status)
		task.Progress = immediate.Progress
		if immediate.Status == model.TaskStatusSuccess || immediate.Status == model.TaskStatusFailure {
			task.FinishTime = time.Now().Unix()
		}
		if immediate.Status == model.TaskStatusFailure {
			task.FailReason = immediate.Reason
		}
		if immediate.Url != "" {
			task.PrivateData.ResultURL = immediate.Url
		} else if immediate.Status == model.TaskStatusSuccess {
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		}
	}
	// A native submit route may declare retainResult: false. It applies only
	// to immediate terminal results: the client receives the complete response
	// once, the upstream snapshot is never persisted, and the task is not
	// retrievable afterwards. An asynchronous result on such a route keeps its
	// snapshot because polling and retrieval need it. The OpenAI Images
	// protocol delivers its images inline in the same HTTP response, so its
	// immediate results follow the same rule; an asynchronous image task is
	// expected there and is polled inside the request.
	var insertOmits []string
	immediateTerminal := result.Immediate != nil && (result.Immediate.Status == model.TaskStatusSuccess || result.Immediate.Status == model.TaskStatusFailure)
	if pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedRoute); exists {
		pinned, ok := pinnedValue.(pluginruntime.PinnedRoute)
		if ok && pinned.Route.RetainResult != nil && !*pinned.Route.RetainResult {
			if immediateTerminal {
				task.PrivateData.ResultDiscarded = true
				insertOmits = append(insertOmits, "data")
			} else {
				logger.LogWarn(c, common.LogText("task plugin route %s %s declares retainResult: false but returned an asynchronous result; retaining task %s", pinned.Route.Method, pinned.Route.Path, task.TaskID))
			}
		}
	}
	if pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint); exists && immediateTerminal {
		if pinned, ok := pinnedValue.(pluginruntime.PinnedEndpoint); ok && pinned.Protocol == pluginruntime.ProtocolOpenAIImage {
			task.PrivateData.ResultDiscarded = true
			insertOmits = append(insertOmits, "data")
		}
	}
	diagnostics.insertStart(task)
	walletDebitTransferred, insertErr := service.InsertTaskWithBilling(c.Request.Context(), relayInfo, task, insertOmits...)
	if insertErr != nil {
		common.SysError(common.LogText("insert task error: %s", insertErr.Error()))
		taskErr = service.TaskErrorWrapperLocal(errors.New("failed to persist task"), "task_insert_failed", http.StatusInternalServerError)
		diagnostics.failed("insert", "database_error", taskErr, false)
		return nil, taskErr
	}
	durable = true
	stage = "settle"
	diagnostics.durable(task)
	diagnostics.settleStart(task, result.Quota)

	if settleErr := service.SettleSubmittedTask(c, relayInfo, result.Quota, walletDebitTransferred); settleErr != nil {
		common.SysError(common.LogText("settle task billing error: %s", settleErr.Error()))
		taskErr = service.TaskErrorWrapperLocal(errors.New("failed to settle task billing"), "task_billing_settlement_failed", http.StatusInternalServerError)
		diagnostics.failed("settle", "billing_error", taskErr, true)
		return nil, taskErr
	}
	perfmetrics.RecordImmediateTaskResult(relayInfo, result.Immediate)
	if task.Status != model.TaskStatusFailure {
		service.MarkRequestPolicySuccess(c, nil)
	} else {
		policy.AddEvent(service.PolicyEvent{Decision: service.PolicyDecision{Action: "stop", Reason: "task_failed", Source: "upstream"}})
	}
	service.LogTaskConsumption(c, relayInfo, task)
	diagnostics.complete(task, result.Quota)

	return &taskSubmissionOutcome{Result: result, Task: task, RelayInfo: relayInfo}, nil
}

func presentTaskSubmission(c *gin.Context, outcome *taskSubmissionOutcome) {
	diagnostics := newTaskPluginSubmitDiagnostics(c)
	otherRatios := outcome.RelayInfo.PriceData.OtherRatios()
	if otherRatios == nil {
		otherRatios = map[string]float64{}
	}
	if ratiosJSON, err := common.Marshal(otherRatios); err == nil {
		c.Header("X-New-Api-Other-Ratios", string(ratiosJSON))
	}
	if pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedRoute); exists {
		if pinned, ok := pinnedValue.(pluginruntime.PinnedRoute); ok && pinned.Plugin != nil && pinned.Route.Render != "" {
			view, err := service.BuildTaskPluginView(outcome.Task)
			requestValue, _ := c.Get(pluginruntime.ContextKeyRouteRequest)
			requestContext, _ := requestValue.(pluginruntime.RouteRequestContext)
			if err == nil {
				viewValue, valueErr := taskPluginProtocolJSONValue(view)
				if valueErr == nil {
					if body, callErr := pinned.Plugin.Engine.CallPath(c.Request.Context(), "native", []string{pinned.Route.Render}, requestContext.JSValue(), viewValue); callErr == nil {
						diagnostics.present(outcome.Task, "native_presenter")
						c.JSON(http.StatusOK, body)
						return
					} else {
						logger.LogError(c, common.LogText("task plugin native submit presenter failed: %s", callErr.Error()))
					}
				} else {
					logger.LogError(c, common.LogText("encode task plugin native submit view failed: %s", valueErr.Error()))
				}
			} else {
				logger.LogError(c, common.LogText("build task plugin native submit view failed: %s", err.Error()))
			}
		}
	}
	if pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint); exists {
		if pinned, ok := pinnedValue.(pluginruntime.PinnedEndpoint); ok && pinned.Protocol == "openai_video" && pinned.Operation.Name == "create" {
			diagnostics.present(outcome.Task, "openai_video_create")
			c.JSON(http.StatusOK, outcome.Task.ToOpenAIVideo())
			return
		}
	}
	createdAt := outcome.Task.CreatedAt
	if createdAt == 0 {
		createdAt = outcome.Task.SubmitTime
	}
	diagnostics.present(outcome.Task, "host_fallback")
	c.JSON(http.StatusOK, map[string]any{
		"id":         outcome.Task.TaskID,
		"task_id":    outcome.Task.TaskID,
		"status":     "queued",
		"model":      outcome.RelayInfo.OriginModelName,
		"created_at": createdAt,
	})
}

func respondTaskSubmissionError(c *gin.Context, taskErr *taskdto.TaskError) {
	service.RecordRequestPolicyTermination(c, taskSubmissionAPIError(taskErr))
	newTaskPluginSubmitDiagnostics(c).presentError(taskErr)
	if middleware.RespondTaskPluginError(c, taskErr) {
		return
	}
	respondTaskError(c, taskErr)
}

// respondTaskError 统一输出 Task 错误响应（含 429 限流提示改写）
func respondTaskError(c *gin.Context, taskErr *taskdto.TaskError) {
	if taskErr.StatusCode == http.StatusTooManyRequests {
		taskErr.Message = i18n.T(c, i18n.MsgRelayGroupUpstreamSaturated)
	}
	c.JSON(taskErr.StatusCode, taskErr)
}

// taskSubmissionAPIError adapts a task error for the shared relay error paths.
// TaskError.Error is nil for many local rejections, so fall back to the message.
func taskSubmissionAPIError(taskErr *taskdto.TaskError) *types.NewAPIError {
	err := taskErr.Error
	if err == nil {
		err = errors.New(taskErr.Message)
	}
	return types.NewOpenAIError(err, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode)
}

// decideTaskRetry is the single retry decision for task submissions. The
// reason is recorded in the request policy decision events of the log details.
func decideTaskRetry(c *gin.Context, taskErr *taskdto.TaskError, retryTimes int) service.PolicyDecision {
	stop := service.PolicyDecision{Action: "stop", Source: "system"}
	retry := service.PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "system"}
	switch {
	case taskErr == nil:
		stop.Reason = "request_completed"
	case taskErr.NoRetry:
		stop.Reason = "task_accepted"
	case service.ShouldSkipRetryAfterChannelAffinityFailure(c):
		stop.Reason, stop.Source = "strict_session", "session_rule"
		if source := service.RequestPolicy(c).SessionModeSource; source != "" {
			stop.Source = source
		}
	case retryTimes <= 0:
		stop.Reason, stop.Source = "attempt_budget_exhausted", "global"
	case service.GetChannelConstraints(c).SuppressesRetry():
		stop.Reason, stop.Source = "pinned_channel", "channel_constraint"
	case taskErr.StatusCode == http.StatusTooManyRequests, taskErr.StatusCode == 307:
		return retry
	case taskErr.StatusCode/100 == 5:
		// 超时不重试
		if operation_setting.IsAlwaysSkipRetryStatusCode(taskErr.StatusCode) {
			stop.Reason = "system_retry_exclusion"
			break
		}
		return retry
	case taskErr.StatusCode == http.StatusBadRequest, taskErr.StatusCode == 408:
		// azure处理超时不重试
		stop.Reason = "status_not_retryable"
	case taskErr.LocalError:
		stop.Reason = "local_rejection"
	case taskErr.StatusCode/100 == 2:
		stop.Reason = "system_retry_exclusion"
	default:
		return retry
	}
	return stop
}
