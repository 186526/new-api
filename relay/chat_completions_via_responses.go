package relay

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/relay/channel"
	openaichannel "github.com/186526/new-api/relay/channel/openai"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relay/requestplugin"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"

	"github.com/gin-gonic/gin"
)

func applySystemPromptIfNeeded(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) {
	if info == nil || request == nil {
		return
	}
	if info.ChannelSetting.SystemPrompt == "" {
		return
	}

	systemRole := request.GetSystemRoleName()

	// A Kimi K3 dynamic tool loading message ({"role":"system","tools":[...]})
	// declares tools rather than a system prompt and must never receive content.
	containSystemPrompt := false
	for _, message := range request.Messages {
		if message.Role == systemRole && len(message.Tools) == 0 {
			containSystemPrompt = true
			break
		}
	}
	if !containSystemPrompt {
		systemMessage := dto.Message{
			Role:    systemRole,
			Content: info.ChannelSetting.SystemPrompt,
		}
		request.Messages = append([]dto.Message{systemMessage}, request.Messages...)
		return
	}

	if !info.ChannelSetting.SystemPromptOverride {
		return
	}

	common.SetContextKey(c, constant.ContextKeySystemPromptOverride, true)
	for i, message := range request.Messages {
		if message.Role != systemRole || len(message.Tools) > 0 {
			continue
		}
		if message.IsStringContent() {
			request.Messages[i].SetStringContent(info.ChannelSetting.SystemPrompt + "\n" + message.StringContent())
			return
		}
		contents := message.ParseContent()
		contents = append([]dto.MediaContent{
			{
				Type: dto.ContentTypeText,
				Text: info.ChannelSetting.SystemPrompt,
			},
		}, contents...)
		request.Messages[i].Content = contents
		return
	}
}

func textRequestViaResponses(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, request any) (*dto.Usage, *types.NewAPIError) {
	responsesReq, paramOverrideApplied, apiErr := prepareResponsesRequestBody(c, info, request)
	if apiErr != nil {
		return nil, apiErr
	}
	return relayResponsesRequest(c, info, adaptor, responsesReq, paramOverrideApplied)
}

// prepareResponsesRequestBody turns the inbound request into the typed
// Responses request the upgrade relays. A Chat request keeps the serialize and
// decode round trip only when something in it is not carried by the typed
// fields; otherwise the converter reads the request as parsed.
func prepareResponsesRequestBody(c *gin.Context, info *relaycommon.RelayInfo, request any) (*dto.OpenAIResponsesRequest, bool, *types.NewAPIError) {
	paramOverrideApplied := false
	if chatRequest, ok := request.(*dto.GeneralOpenAIRequest); ok && (chatRequestNeedsResponsesRoundTrip(chatRequest, info) || requestplugin.Active(c)) {
		var apiErr *types.NewAPIError
		request, paramOverrideApplied, apiErr = prepareChatAttempt(c, chatRequest, info)
		if apiErr != nil {
			return nil, false, apiErr
		}
	}

	result, err := service.ConvertRequest(c, info, types.RelayFormatOpenAIResponses, request)
	if err != nil {
		return nil, false, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	responsesReq, ok := result.Value.(*dto.OpenAIResponsesRequest)
	if !ok {
		return nil, false, types.NewError(fmt.Errorf("expected OpenAI responses request, got %T", result.Value), types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return responsesReq, paramOverrideApplied, nil
}

func prepareChatOverride(chatRequest *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) (*dto.GeneralOpenAIRequest, bool, *types.NewAPIError) {
	return prepareChatAttempt(nil, chatRequest, info)
}

func prepareChatAttempt(c *gin.Context, chatRequest *dto.GeneralOpenAIRequest, info *relaycommon.RelayInfo) (*dto.GeneralOpenAIRequest, bool, *types.NewAPIError) {
	if temperature, eligible := chatTemperatureOverride(chatRequest, info); eligible && !requestplugin.Active(c) {
		// The override runner also updates header and audit state. With no
		// conditions or reasoning inputs, an empty object has the same effects.
		if _, err := relaycommon.ApplyParamOverrideWithRelayInfo([]byte("{}"), info); err != nil {
			return nil, false, newAPIErrorFromParamOverride(err)
		}
		copied := *chatRequest
		copied.Temperature = &temperature
		return &copied, true, nil
	}

	chatJSON, err := common.Marshal(chatRequest)
	if err != nil {
		return nil, false, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}

	chatJSON, err = relaycommon.RemoveDisabledFields(chatJSON, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled, relaycommon.TargetRequestFieldsFor(info))
	if err != nil {
		return nil, false, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}

	chatJSON, refusal := requestplugin.Outbound(c, info, chatJSON)
	if refusal != nil {
		return nil, false, refusal
	}
	if len(info.ParamOverride) > 0 {
		chatJSON, err = relaycommon.ApplyParamOverrideWithRelayInfo(chatJSON, info)
		if err != nil {
			return nil, false, newAPIErrorFromParamOverride(err)
		}
	}

	var overriddenChatReq dto.GeneralOpenAIRequest
	if err := common.Unmarshal(chatJSON, &overriddenChatReq); err != nil {
		return nil, false, types.NewError(err, types.ErrorCodeChannelParamOverrideInvalid, types.ErrOptionWithSkipRetry())
	}
	return &overriddenChatReq, len(info.ParamOverride) > 0, nil
}

func relayResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, responsesReq *dto.OpenAIResponsesRequest, paramOverrideApplied bool) (*dto.Usage, *types.NewAPIError) {
	savedRelayMode := info.RelayMode
	savedRequestURLPath := info.RequestURLPath
	defer func() {
		info.RelayMode = savedRelayMode
		info.RequestURLPath = savedRequestURLPath
	}()

	info.RelayMode = relayconstant.RelayModeResponses
	info.RequestURLPath = "/v1/responses"
	// The upgrade changes the mode after the handler's own Init ran, and the
	// adaptors that bill a vendor-side tool count (Azure, Ali, xAI, DeepSeek)
	// decide from the mode whether to install their reader. Init again so this
	// attempt bills what the upstream reports, before anything is counted.
	//
	// Only RelayMode and RequestURLPath are restored by the defer above. The
	// reader itself is not: every attempt starts from InitChannelMeta
	// (relay/common/relay_info.go), which nils VendorToolUsage, and the server
	// search rounds in relay/server_search.go nil it again before their own
	// Init. The value captured here is therefore always nil, so restoring it
	// would be a no-op that reads as a guarantee this function does not provide.
	adaptor.Init(info)

	convertedRequest, err := adaptor.ConvertOpenAIResponsesRequest(c, info, *responsesReq)
	if err != nil {
		return nil, newConvertRequestFailedError(c, info, err)
	}
	relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)

	jsonData, err := stripDisabledResponsesFields(convertedRequest, info)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	// The conversion chain now ends with the Responses format, so a Chat
	// request that took the upgrade hop records a cross-protocol conversion.
	RecordRequestShape(info, RequestShapeFacts{
		CrossProtocol:   len(info.RequestConversionChain) > 1,
		ModelRewritten:  responsesReq.Model != info.OriginModelName,
		ReasoningIntent: info.ReasoningState() != nil,
		ParamOverride:   len(info.ParamOverride) > 0,
		DisabledFields:  responsesRequestHasDisabledField(responsesReq, info.ChannelOtherSettings),
		Serialized:      true,
	})
	if !paramOverrideApplied && len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return nil, newAPIErrorFromParamOverride(err)
		}
	}

	if apiErr := estimateServerSearchRound(c, info, jsonData, types.RelayFormatOpenAIResponses); apiErr != nil {
		return nil, apiErr
	}
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	defer closer.Close()
	jsonData = nil
	var requestBody io.Reader = body

	var httpResp *http.Response
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	if resp == nil {
		return nil, types.NewOpenAIError(nil, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	httpResp = resp.(*http.Response)
	clientStream := info.IsStream
	upstreamStream := isResponsesEventStreamContentType(httpResp.Header.Get("Content-Type"))
	info.IsStream = clientStream || upstreamStream
	if httpResp.StatusCode != http.StatusOK {
		newApiErr := service.RelayErrorHandler(c.Request.Context(), httpResp, false)
		service.ResetStatusCode(newApiErr, statusCodeMappingStr)
		return nil, newApiErr
	}

	// 只有上游最终真的说 OpenAI Responses 时，下面的解析器才读得懂这条响应。
	// 已转换成 Gemini 或 Claude 的渠道在 adaptor.DoResponse 里完成信封解包与
	// 协议转换，恢复客户端的模式与流式意图后交回给它。
	if info.GetFinalRequestRelayFormat() != types.RelayFormatOpenAIResponses {
		info.RelayMode = savedRelayMode
		info.RequestURLPath = savedRequestURLPath
		// Antigravity 的上游恒为 streamGenerateContent，非流式客户端也会收到
		// SSE，因此按客户端意图恢复，让 DoResponse 自己聚合。
		info.IsStream = clientStream
		converted, newApiErr := adaptor.DoResponse(c, httpResp, info)
		if newApiErr != nil {
			service.ResetStatusCode(newApiErr, statusCodeMappingStr)
			return nil, newApiErr
		}
		return converted.(*dto.Usage), nil
	}

	if upstreamStream && clientStream {
		usage, newApiErr := openaichannel.OaiResponsesToChatStreamHandler(c, info, httpResp)
		if newApiErr != nil {
			service.ResetStatusCode(newApiErr, statusCodeMappingStr)
			return nil, newApiErr
		}
		return usage, nil
	}
	if upstreamStream {
		// The client reads one JSON body, so the lane is not a stream for it.
		// The fold still records its end on the status, and the consume log
		// publishes that status because the upstream was an event stream.
		info.IsStream = false
		usage, newApiErr := openaichannel.OaiResponsesToChatBufferedStreamHandler(c, info, httpResp)
		if newApiErr != nil {
			service.ResetStatusCode(newApiErr, statusCodeMappingStr)
			return nil, newApiErr
		}
		return usage, nil
	}

	usage, newApiErr := openaichannel.OaiResponsesToChatHandler(c, info, httpResp)
	if newApiErr != nil {
		service.ResetStatusCode(newApiErr, statusCodeMappingStr)
		return nil, newApiErr
	}
	return usage, nil
}

func isResponsesEventStreamContentType(contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "text/event-stream")
}
