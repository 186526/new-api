package relay

import (
	"fmt"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/samber/lo"
	"github.com/tidwall/sjson"

	"github.com/gin-gonic/gin"
)

// adaptorFor resolves the adaptor of a channel API type for the four inbound
// text handlers. Tests replace it to count the conversions a handler reaches.
var adaptorFor = GetAdaptor

// rejectUnsupportedInbound answers an inbound protocol the channel type has no
// conversion for, before the adaptor's converter runs. The retry loop has
// already pre-consumed the request's billing when the handler runs
// (controller/relay.go:146), so this guard does not precede the reservation: it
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
	if err := helper.ApplyReasoningModelSuffix(c, info, request); err != nil {
		return newConvertRequestFailedError(c, info, err)
	}

	includeUsage := true
	// 判断用户是否需要返回使用情况
	if request.StreamOptions != nil {
		includeUsage = request.StreamOptions.IncludeUsage
	}

	// 如果不支持StreamOptions，将StreamOptions设置为nil
	if !info.SupportStreamOptions || !lo.FromPtrOr(request.Stream, false) {
		request.StreamOptions = nil
	} else {
		// 如果支持StreamOptions，且请求中没有设置StreamOptions，根据配置文件设置StreamOptions
		if constant.ForceStreamOption {
			request.StreamOptions = &dto.StreamOptions{
				IncludeUsage: true,
			}
		}
	}

	info.ShouldIncludeUsage = includeUsage

	adaptor := adaptorFor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)

	passThrough := model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled
	round := textRound{adaptor: adaptor, passThrough: passThrough, viaResponses: info.RelayMode == relayconstant.RelayModeChatCompletions &&
		!passThrough && (info.ChannelType == constant.ChannelTypeCodex ||
		ShouldUpgradeChatToResponses(info, request))}
	if shouldUseServerSearch(info, request) {
		return runServerSearch(c, info, request, round)
	}
	usage, apiErr := round.run(c, info, request)
	if apiErr != nil {
		return apiErr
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
}

func (round textRound) run(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (*dto.Usage, *types.NewAPIError) {
	if round.viaResponses {
		applySystemPromptIfNeeded(c, info, request)
		return textRequestViaResponses(c, info, round.adaptor, request)
	}
	buildBody := func() (io.Reader, io.Closer, *types.NewAPIError) {
		return round.body(c, info, request)
	}
	httpResp, apiErr := round.send(c, info, buildBody)
	if apiErr != nil {
		return nil, apiErr
	}
	mapping := c.GetString("status_code_mapping")
	if httpResp != nil && httpResp.StatusCode != http.StatusOK {
		// A Mistral channel whose ledger reports its allowance exhausted is
		// asked again on the other ledger before the refusal is final, and the
		// second answer goes through the same handling as any answer.
		replacement, switched, retryErr := retryLedgerAnswer(c, info, round.adaptor, buildBody, httpResp)
		if retryErr != nil {
			return nil, retryErr
		}
		if switched {
			httpResp = replacement
		}
		if httpResp.StatusCode != http.StatusOK {
			apiErr := service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			service.ResetStatusCode(apiErr, mapping)
			return nil, apiErr
		}
	}
	usage, apiErr := round.adaptor.DoResponse(c, httpResp, info)
	if apiErr != nil {
		service.ResetStatusCode(apiErr, mapping)
		return nil, apiErr
	}
	return usage.(*dto.Usage), nil
}

// send converts the request, sends it, and reads the stream flag the upstream's
// media type decides. A channel that answers with an event stream to a request
// that asked for JSON is read as a stream.
func (round textRound) send(c *gin.Context, info *relaycommon.RelayInfo, buildBody func() (io.Reader, io.Closer, *types.NewAPIError)) (*http.Response, *types.NewAPIError) {
	requestBody, closer, apiErr := buildBody()
	if apiErr != nil {
		return nil, apiErr
	}
	if closer != nil {
		defer closer.Close()
	}
	resp, err := round.adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	if resp == nil {
		return nil, nil
	}
	httpResp := resp.(*http.Response)
	if !aggregatesUpstreamStream(info.GetChannelType()) && isResponsesEventStreamContentType(httpResp.Header.Get("Content-Type")) {
		info.IsStream = true
	}
	return httpResp, nil
}

func (round textRound) body(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (io.Reader, io.Closer, *types.NewAPIError) {
	if round.passThrough {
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
	convertedRequest, err := round.adaptor.ConvertOpenAIRequest(c, info, request)
	if err != nil {
		return nil, nil, newConvertRequestFailedError(c, info, err)
	}
	relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)
	if req, ok := convertedRequest.(*dto.GeneralOpenAIRequest); ok {
		applySystemPromptIfNeeded(c, info, req)
	}
	jsonData, isRaw := convertedRequest.([]byte)
	if !isRaw {
		jsonData, err = common.Marshal(convertedRequest)
		if err != nil {
			return nil, nil, types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
		}
	}
	jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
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
	logger.LogDebug(c, "text request body: %s", jsonData)
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return body, closer, nil
}
