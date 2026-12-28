package relay

import (
	"fmt"
	"io"
	"net/http"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	"github.com/186526/new-api/relay/channel"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relay/requestplugin"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/safeguard"
	"github.com/186526/new-api/setting/model_setting"
	"github.com/186526/new-api/setting/ratio_setting"
	"github.com/samber/lo"
	"github.com/tidwall/sjson"

	"github.com/gin-gonic/gin"
)

// adaptorFor resolves the adaptor of a channel API type for the four inbound
// text handlers. Tests replace it to count the conversions a handler reaches.
var adaptorFor = GetAdaptor

// bridgeApplies reports whether the protocol bridge serves the given inbound
// protocol on the attempt's channel.
func bridgeApplies(info *relaycommon.RelayInfo, inbound types.RelayFormat) bool {
	_, ok := bridgeTarget(info, inbound)
	return ok
}

// bridgeUnavailableError is raised when a caller decided to bridge but the
// switch or the channel state changed underneath it.
func bridgeUnavailableError() *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		fmt.Errorf("protocol bridge: channel has no text format to bridge to"),
		types.ErrorCodeInvalidApiType,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	)
}

// rejectUnsupportedInbound answers an inbound protocol the channel type has no
// conversion for, before the adaptor's converter runs. The retry loop has
// already pre-consumed the request's billing when the handler runs
// (controller/relay.go:138), so this guard does not precede the reservation: it
// makes the failure retry-free, which lets the attempt be refunded rather than
// charged. An adaptor that refuses the endpoint itself reports the same
// condition as a conversion failure with its own error code; the two layers do
// not share a code.
func rejectUnsupportedInbound(info *relaycommon.RelayInfo, path string) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		fmt.Errorf("unsupported endpoint %q for channel type %d", path, info.GetChannelType()),
		types.ErrorCodeInvalidRequest,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	)
}

func TextHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	info.InitChannelMeta(c)

	textReq, ok := info.Request.(*dto.GeneralOpenAIRequest)
	if !ok {
		return types.NewErrorWithStatusCode(fmt.Errorf("invalid request type, expected dto.GeneralOpenAIRequest, got %T", info.Request), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	request, err := common.DeepCopy(textReq)
	if err != nil {
		return types.NewError(fmt.Errorf("failed to copy request to GeneralOpenAIRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	if request.WebSearchOptions != nil {
		c.Set("chat_completion_web_search_context_size", request.WebSearchOptions.SearchContextSize)
	}

	err = helper.ModelMappedHelper(c, info, request)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if refusal := requestplugin.Request(c, info); refusal != nil {
		return refusal
	}
	if err := helper.ApplyReasoningModelSuffix(c, info, request); err != nil {
		return newConvertRequestFailedError(c, info, err)
	}
	// A client that spells an integer argument as a float (2500.0) is refused
	// by a strict upstream parser, so the arguments are rewritten to their
	// integer form before the channel sees them.
	relayconvert.StripNativeReasoningCarriers(request)
	relayconvert.NormalizeChatToolArguments(request)

	includeUsage, streamOptionsRewritten := resolveStreamOptions(request, info)
	info.ShouldIncludeUsage = includeUsage

	adaptor := adaptorFor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)

	passThrough := model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled
	round := textRound{
		adaptor:                adaptor,
		passThrough:            passThrough,
		streamOptionsRewritten: streamOptionsRewritten,
		viaResponses: info.RelayMode == relayconstant.RelayModeChatCompletions && !passThrough &&
			(info.ChannelType == constant.ChannelTypeCodex || ShouldUpgradeChatToResponses(info, request)),
	}
	if !round.viaResponses && !passThrough {
		round.bridged = bridgeApplies(info, types.RelayFormatOpenAI)
	}
	if shouldUseServerSearch(c, info, request) {
		return runServerSearch(c, info, request, round)
	}
	usage, apiErr := round.run(c, info, request)
	if apiErr != nil {
		return apiErr
	}
	if safeguard.NoBilling(c.Request.Context()) {
		return nil
	}
	containsAudioTokens := usage.CompletionTokenDetails.AudioTokens > 0 || usage.PromptTokensDetails.AudioTokens > 0
	containsAudioRatios := ratio_setting.ContainsAudioRatio(info.OriginModelName) || ratio_setting.ContainsAudioCompletionRatio(info.OriginModelName)
	if containsAudioTokens && containsAudioRatios {
		service.PostAudioConsumeQuota(c, info, usage, nil)
	} else {
		service.PostTextConsumeQuota(c, info, usage, nil)
	}
	return nil
}

type textRound struct {
	adaptor      channel.Adaptor
	passThrough  bool
	viaResponses bool
	// streamOptionsRewritten records that TextHelper dropped or defaulted
	// stream_options before the body was built.
	streamOptionsRewritten bool
	// bridged is set when the request was converted into the channel's native
	// format by the protocol bridge, so the response writer converts the
	// answer back into the inbound one.
	bridged bool
}

func (round textRound) run(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (textUsage *dto.Usage, apiErr *types.NewAPIError) {
	if round.viaResponses {
		applySystemPromptIfNeeded(c, info, request)
		return textRequestViaResponses(c, info, round.adaptor, request)
	}
	buildBody := func() (io.Reader, io.Closer, *types.NewAPIError) {
		return round.body(c, info, request)
	}
	// A direction the channel's adaptor does not serve is converted into the
	// channel's native format by body, and the writer converts the answer back.
	// The switch sits after the pass-through branch, which owns the client's
	// own bytes.
	if round.bridged {
		bridge := enterProtocolBridge(c, info, types.RelayFormatOpenAI)
		if bridge == nil {
			return nil, bridgeUnavailableError()
		}
		// The defer delivers the answer and restores the relay info when run
		// returns, which is before TextHelper settles the quota: a refused write
		// becomes run's error here.
		defer func() {
			if err := bridge.Restore(); err != nil && apiErr == nil {
				apiErr = err
			}
		}()
	}
	// A Mistral channel whose ledger reports its allowance exhausted is asked
	// again on the other ledger before the refusal is final.
	httpResp, apiErr := sendWithLedgerRetry(c, info, round.adaptor, buildBody)
	if apiErr != nil {
		return nil, apiErr
	}
	mapping := c.GetString("status_code_mapping")
	if httpResp != nil && httpResp.StatusCode != http.StatusOK {
		apiErr := service.RelayErrorHandler(c.Request.Context(), httpResp, false)
		service.ResetStatusCode(apiErr, mapping)
		return nil, apiErr
	}
	usage, apiErr := round.adaptor.DoResponse(c, httpResp, info)
	if apiErr != nil {
		service.ResetStatusCode(apiErr, mapping)
		return nil, apiErr
	}
	return usage.(*dto.Usage), nil
}

func (round textRound) body(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (io.Reader, io.Closer, *types.NewAPIError) {
	if round.passThrough {
		RecordRequestShape(info, RequestShapeFacts{PassThrough: true})
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return nil, nil, types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if common.DebugEnabled {
			if debugBytes, bErr := storage.Bytes(); bErr == nil {
				logger.LogDebug(c, "requestBody: %s", debugBytes)
			}
		}
		if constant.CountToken && c.GetBool(ginKeyServerSearchRound) {
			raw, err := storage.Bytes()
			if err != nil {
				return nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
			}
			if apiErr := estimateServerSearchRound(c, info, raw, types.RelayFormatOpenAI); apiErr != nil {
				return nil, nil, apiErr
			}
		}
		return common.NewReplayableBodyReader(storage), nil, nil
	}
	if !common.EndpointSupportFor(info.GetChannelType()).Chat {
		return nil, nil, rejectUnsupportedInbound(info, "/v1/chat/completions")
	}
	var convertedRequest any
	if round.bridged {
		bridgedRequest, apiErr := bridgeRequest(c, info, round.adaptor, types.RelayFormatOpenAI, request)
		if apiErr != nil {
			return nil, nil, apiErr
		}
		convertedRequest = bridgedRequest
	} else {
		nativeRequest, err := round.adaptor.ConvertOpenAIRequest(c, info, request)
		if err != nil {
			return nil, nil, newConvertRequestFailedError(c, info, err)
		}
		convertedRequest = nativeRequest
	}
	relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)
	// A request converted into the Claude dialect ends at an Anthropic-dialect
	// upstream. Strip a carrier an earlier hop parked in the history and manage
	// the breakpoints the upstream charges for; a marker is only written when the
	// prefix is long enough to be cached.
	if claudeRequest, ok := convertedRequest.(*dto.ClaudeRequest); ok {
		relayconvert.StripGatewayCarriers(claudeRequest)
		relayconvert.ApplyPromptCachePolicy(claudeRequest, promptCachePolicy(), info.GetEstimatePromptTokens())
	}
	systemPromptRewritten := false
	if req, ok := convertedRequest.(*dto.GeneralOpenAIRequest); ok {
		before := len(req.Messages)
		applySystemPromptIfNeeded(c, info, req)
		// An insertion prepends one message; an override rewrites the first
		// system message in place and raises the context flag.
		systemPromptRewritten = len(req.Messages) != before ||
			common.GetContextKeyBool(c, constant.ContextKeySystemPromptOverride)
	}
	jsonData, isRaw := convertedRequest.([]byte)
	if !isRaw {
		var err error
		jsonData, err = common.Marshal(convertedRequest)
		if err != nil {
			return nil, nil, types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
		}
	}
	jsonData, err := relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled, relaycommon.TargetRequestFieldsFor(info))
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	if !c.GetBool(ginKeyServerSearchRound) {
		jsonData = PrepareOutboundBody(jsonData, info.ChannelId, info.OriginModelName)
	}
	jsonData, refusal := requestplugin.Outbound(c, info, jsonData)
	if refusal != nil {
		return nil, nil, refusal
	}
	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return nil, nil, newAPIErrorFromParamOverride(err)
		}
	}
	if c.GetBool(ginKeyServerSearchRound) {
		format, ok := relaycommon.GuessRelayFormatFromRequest(convertedRequest)
		if !ok {
			format = info.GetFinalRequestRelayFormat()
		}
		// Gemini picks streaming from the request URL and its native body has no
		// stream field, so the override only applies to the protocols that read it.
		if format != types.RelayFormatGemini {
			jsonData, err = sjson.SetBytes(jsonData, "stream", false)
			if err != nil {
				return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
		}
		if apiErr := estimateServerSearchRound(c, info, jsonData, format); apiErr != nil {
			return nil, nil, apiErr
		}
	}
	RecordRequestShape(info, RequestShapeFacts{
		Bridged:         round.bridged,
		CrossProtocol:   len(info.RequestConversionChain) > 1,
		ModelRewritten:  request.Model != info.OriginModelName,
		ReasoningIntent: info.ReasoningState() != nil,
		ParamOverride:   len(info.ParamOverride) > 0,
		DisabledFields:  chatRequestHasDisabledField(request, info.ChannelOtherSettings),
		Preprocessed:    info.ImageCompression != nil,
		ServerSearch:    c.GetBool(ginKeyServerSearchRound),
		StreamOptions:   round.streamOptionsRewritten,
		SystemPrompt:    systemPromptRewritten,
		AdaptorBytes:    isRaw,
		Serialized:      true,
	})
	logger.LogDebug(c, "text request body: %s", jsonData)
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return body, closer, nil
}

// resolveStreamOptions decides the stream_options the attempt sends and
// reports whether it changed them. A channel that does not accept the member
// loses it; otherwise the configured default forces include_usage on.
func resolveStreamOptions(request *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) (includeUsage bool, rewritten bool) {
	before := request.StreamOptions
	includeUsage = true
	if request.StreamOptions != nil {
		includeUsage = request.StreamOptions.IncludeUsage
	}
	if !info.SupportStreamOptions || !lo.FromPtrOr(request.Stream, false) {
		request.StreamOptions = nil
	} else if constant.ForceStreamOption {
		request.StreamOptions = &dto.StreamOptions{
			IncludeUsage: true,
		}
	}
	return includeUsage, !sameStreamOptions(before, request.StreamOptions)
}

// sameStreamOptions reports whether the two optional members carry the same
// fields, so a handler that dropped or defaulted the member can be told apart
// from one that left it alone.
func sameStreamOptions(left, right *dto.StreamOptions) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.IncludeUsage == right.IncludeUsage &&
		left.IncludeObfuscation == right.IncludeObfuscation &&
		string(left.ReasoningSummaryDelivery) == string(right.ReasoningSummaryDelivery)
}
