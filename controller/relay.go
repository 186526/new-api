package controller

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/middleware"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	perfmetrics "github.com/186526/new-api/pkg/perf_metrics"
	"github.com/186526/new-api/pkg/telemetry"
	"github.com/186526/new-api/relay"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relay/requestplugin"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"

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
	switch relayFormat {
	case types.RelayFormatOpenAIDecisions, types.RelayFormatGeminiDecisions, types.RelayFormatSystemOne:
		// Internal callers with an already selected legacy channel own its billing and dispatch.
		if relayFormat == types.RelayFormatSystemOne && common.GetContextKeyInt(c, constant.ContextKeyChannelId) > 0 && !c.GetBool("decision_entry") {
			break
		}
		relayDecision(c, relayFormat)
		return
	}

	requestId := c.GetString(common.RequestIdKey)
	defer requestplugin.Report(c)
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

	if newAPIError = requestplugin.Ingress(c, relayFormat); newAPIError != nil {
		return
	}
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

	servedFromCache := false
	defer func() {
		recovered := recover()
		resultErr := newAPIError
		if recovered != nil {
			resultErr = types.NewError(fmt.Errorf("relay panic: %v", recovered), types.ErrorCodeBadResponse)
		}
		if !servedFromCache && relayFormat != types.RelayFormatOpenAIRealtime {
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
			if newAPIError != nil {
				service.CompleteGatewayRequest(c, relayInfo, false)
			}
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
	// A request Hook may tighten the retry budget for this request; the
	// middleware keeps the smaller of the script's choice and the gateway's.
	retryLimit := common.RetryTimes
	if policy, found := middleware.HookPolicyOf(c); found && policy.MaxRetries != nil {
		retryLimit = *policy.MaxRetries
	}
	// attemptIndex counts the attempts of this request. The retry counter of
	// retryParam restarts inside every Auto group, so it cannot size the header
	// wait of a retry that crossed into the next group.
	attemptIndex := 0
	claudeReview := relay.PrepareClaudeReview(c, relayInfo)

relayAttempts:
	for ; retryParam.GetRetry() <= retryLimit; retryParam.IncreaseRetry() {
		relayInfo.StreamStatus = nil
		relayInfo.PerformanceBusinessRejection = false
		relayInfo.PerformanceOutputTokens = 0
		relay.ResetRequestAttemptObservations(relayInfo)
		if err := service.CheckDubiasDispatch(c); err != nil {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeDoRequestFailed, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
			break
		}
		relayInfo.RetryIndex = attemptIndex
		attemptIndex++
		// A canceled client reads no further attempt, and the canceled context
		// fails every attempt that would follow, so the loop stops before a
		// channel is selected and the body is read again.
		if requestErr := c.Request.Context().Err(); requestErr != nil {
			newAPIError = types.NewErrorWithStatusCode(requestErr, types.ErrorCodeDoRequestFailed, http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
			break
		}
		endRoute := telemetry.Step(c, "model.route")
		channel, channelErr := getChannel(c, relayInfo, retryParam)
		endRoute()
		if channelErr != nil {
			logger.LogError(c, channelErr.Error())
			newAPIError = channelErr
			break
		}
		service.AppendUsedChannel(c, channel.Id)
		retryParam.AttemptedChannelIDs = append(retryParam.AttemptedChannelIDs, channel.Id)
		// The classifier judges the tool calls once, before the first attempt
		// converts the body; a retry must not judge the same calls again or
		// charge the caller twice.
		if attemptIndex == 1 && claudeReview == nil {
			endJudge := telemetry.Step(c, "safeguard")
			relay.AutoJudgeRequest(c, relayInfo)
			endJudge()
			if refusal := relay.AutoJudgeRefusal(c); refusal != nil {
				newAPIError = refusal
				break
			}
		}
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

		endConversion := telemetry.Step(c, "request.prepare")
		restoreRequest, preprocessErr := preprocessing.ApplyForAttempt(c, relayInfo)
		endConversion()
		if preprocessErr != nil {
			newAPIError = preprocessErr
			break
		}
		var cacheWriter *exactWriter
		if claudeReview == nil {
			writer, cached := exactLookup(c, relayInfo, bodyStorage)
			cacheWriter = writer
			if cached != nil {
				defer restoreRequest()
				servedFromCache = true
				newAPIError = deliverExact(c, relayInfo, cached)
				return
			}
		}
		attemptStart := time.Now()
		health := beginChannelHealth(c, channel.Id, attemptStart)
		newAPIError = func() (attemptErr *types.NewAPIError) {
			defer telemetry.Step(c, "model.attempt")()
			telemetry.Model(c, relayInfo.OriginModelName, constant.GetChannelTypeName(channel.Type), attemptIndex)
			defer restoreRequest()
			if cacheWriter != nil {
				c.Writer = cacheWriter
				defer func() { c.Writer = cacheWriter.ResponseWriter }()
			}
			if claudeReview != nil {
				finishReview := claudeReview.BeginAttempt(c, relayInfo)
				defer func() {
					if err := finishReview(); err != nil && attemptErr == nil && c.Request.Context().Err() == nil && !relayInfo.StreamStatus.DeliveredTerminal() {
						attemptErr = helper.WriteError(err)
					}
				}()
			}
			defer requestplugin.Attempt(c, relayInfo)()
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
			reason := ""
			if stream != nil {
				reason = string(stream.EndReason())
			}
			telemetry.Finish(c, attemptErr != nil, reason, relayInfo.FirstResponseTime.Sub(attemptStart))
			cleanEOF = attemptErr == nil && stream != nil && stream.EndReason() == relaycommon.StreamEndReasonEOF && !stream.HasErrors()
			return attemptErr
		}()
		if refusal := requestplugin.Refusal(c); refusal != nil {
			newAPIError = refusal
			break
		}
		if !relayInfo.IsChannelTest {
			duration := time.Since(attemptStart)
			appmetrics.ObserveUpstreamAttempt(appmetrics.UpstreamAttempt{
				Model:       relayInfo.OriginModelName,
				ChannelID:   channel.Id,
				ChannelName: channel.Name,
				Outcome:     string(health.finish(relayInfo, newAPIError)),
				Duration:    duration,
			})
		}

		if newAPIError == nil {
			service.CompleteGatewayRequest(c, relayInfo, perfmetrics.ClassifyRelayOutcome(c.Request.Context(), relayInfo, nil) == perfmetrics.OutcomeSuccess)
			service.MirrorGatewayRequest(c, gatewayReplayHost{})
			cacheWriter.save(c, relayInfo)
			service.MarkRequestPolicySuccess(c, relayInfo.StreamStatus)
			relayInfo.LastError = nil
			return
		}
		// The attempt that ended in this error published the gateway judgment, if
		// any, on its own stream; the attempt after a retry judges the rebuilt
		// request and publishes again.
		if relayInfo.IsStream {
			relay.ClearAutoVerdict(c)
		}

		// The upstream answered, so the attempt above is counted whatever comes
		// next; the client reads an image ceiling as a context overflow instead
		// of a 400 it cannot act on, which also settles the retry decision below.
		newAPIError = relay.TranslateUpstreamImageLimitError(newAPIError)
		relay.RecordUpstreamImageCeiling(channel.Id, relayInfo.OriginModelName, newAPIError)
		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		relay.LearnUpstreamParamRefusal(channel.Id, relayInfo.OriginModelName, newAPIError)
		relayInfo.LastError = newAPIError

		// A refusal caused by a carrier the gateway wrote is retried once on the
		// same channel without carriers, so a signature sealed for another
		// protocol never fails the client's turn. The attempt carries no
		// request-level skip flag: it skips only when its own repeated attempt
		// is also refused.
		if relay.IsCarrierRefusal(c, newAPIError) {
			// The retry reads the stored body again, so the carrier has to leave
			// the storage now; a body still carrying one would only be refused
			// again, and the marker above answers that second refusal instead of
			// retrying it. A body that cannot be rewritten is passed through
			// unchanged, so the retry would repeat the refused bytes: the
			// refusal then reaches the client instead.
			if relay.StripCarrierFromRequest(c) && !service.DownstreamCommitted(c) {
				service.RecordPolicyFailure(c, channel.Id, newAPIError, service.PolicyDecision{Action: "retry", Reason: "gateway_carrier_retried", Source: "system"})
				continue
			}
		}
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

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime", "responses"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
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
