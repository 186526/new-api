package relay

import (
	"fmt"
	"io"
	"net/http"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/logger"
	relaychannel "github.com/186526/new-api/relay/channel"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relay/requestplugin"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

// PrepareResponsesRequest applies the same model, conversion and channel rules
// for HTTP and WebSocket requests. The caller closes closer after the attempt;
// passthrough bodies remain owned by the incoming request's BodyStorage.
// The returned adaptor retains route/conversion state for DoRequest/DoResponse.
func PrepareResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, req *dto.OpenAIResponsesRequest) (relaychannel.Adaptor, common.ReplayableBody, io.Closer, *types.NewAPIError) {
	info.InitChannelMeta(c)
	// A retried attempt rebuilds the body, so the recorded bridge decision is
	// cleared first and set again only if this attempt is bridged.
	info.ProtocolBridgeApplied = ""
	if info.RelayMode == relayconstant.RelayModeResponsesCompact &&
		!common.SupportsResponsesCompact(info.ChannelType, info.ApiType) {
		return nil, nil, nil, types.NewErrorWithStatusCode(
			fmt.Errorf("unsupported endpoint %q for api type %d", "/v1/responses/compact", info.ApiType),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	request, err := common.DeepCopy(req)
	if err != nil {
		return nil, nil, nil, types.NewError(fmt.Errorf("failed to copy responses request: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if refusal := requestplugin.Request(c, info); refusal != nil {
		return nil, nil, nil, refusal
	}
	if err := helper.ApplyReasoningModelSuffix(c, info, request); err != nil {
		return nil, nil, nil, newConvertRequestFailedError(c, info, err)
	}

	adaptor := adaptorFor(info.ApiType)
	if adaptor == nil {
		return nil, nil, nil, types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		RecordRequestShape(info, RequestShapeFacts{PassThrough: true})
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return nil, nil, nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		body := common.NewReplayableBodyReader(storage)
		return adaptor, body, io.NopCloser(body), nil
	}

	if !common.EndpointSupportFor(info.GetChannelType()).Responses {
		return nil, nil, nil, rejectUnsupportedInbound(info, "/v1/responses")
	}
	relayconvert.StripNativeReasoningCarriers(request)
	// A channel whose adaptor serves the chat or Messages protocol natively
	// gets the request converted into that format here; bridgeRequest records
	// the decision on the relay info, and responsesHandler installs the writer
	// bridge from it before DoRequest.
	var convertedRequest any
	if bridgeApplies(info, types.RelayFormatOpenAIResponses) {
		// A tool_search declaration and a deferred function definition are
		// Responses members a Chat or Messages upstream cannot read; the bridge
		// converts the request into one of those formats, so the definitions are
		// expanded into the request first.
		expandDeferredResponsesTools(c, request)
		bridgedRequest, apiErr := bridgeRequest(c, info, adaptor, types.RelayFormatOpenAIResponses, request)
		if apiErr != nil {
			return nil, nil, nil, apiErr
		}
		convertedRequest = bridgedRequest
	} else {
		nativeRequest, err := adaptor.ConvertOpenAIResponsesRequest(c, info, *request)
		if err != nil {
			return nil, nil, nil, newConvertRequestFailedError(c, info, err)
		}
		// The native lane forwards the body, so a hosted tool the upstream does
		// not execute has to be removed here; the bridged lane reaches the same
		// filter inside relaykit, which strips every non-function type. The strip
		// answers with both the diagnostics and the request carrying the rewrite,
		// because it cannot modify a value answer through the interface, so the
		// returned request — not nativeRequest — is what this attempt sends.
		rewrittenRequest, diagnostics := stripUnsupportedResponsesHostedTools(nativeRequest, info)
		info.RecordConversionDiagnostics(c, diagnostics)
		convertedRequest = rewrittenRequest
	}
	relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)
	_, isRaw := convertedRequest.([]byte)
	jsonData, err := stripDisabledResponsesFields(convertedRequest, info)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	jsonData, refusal := requestplugin.Outbound(c, info, jsonData)
	if refusal != nil {
		return nil, nil, nil, refusal
	}
	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return nil, nil, nil, newAPIErrorFromParamOverride(err)
		}
	}

	finalizer, hasFinalizer := adaptor.(relaychannel.ResponsesRequestFinalizer)
	if hasFinalizer {
		jsonData, err = finalizer.FinalizeResponsesRequest(info, jsonData)
		if err != nil {
			return nil, nil, nil, newConvertRequestFailedError(c, info, err)
		}
	}

	RecordRequestShape(info, RequestShapeFacts{
		Bridged:         info.ProtocolBridgeApplied != "",
		CrossProtocol:   len(info.RequestConversionChain) > 1,
		ModelRewritten:  request.Model != info.OriginModelName,
		ReasoningIntent: info.ReasoningState() != nil,
		ParamOverride:   len(info.ParamOverride) > 0,
		DisabledFields:  responsesRequestHasDisabledField(request, info.ChannelOtherSettings),
		Finalizer:       hasFinalizer,
		Preprocessed:    info.ImageCompression != nil,
		AdaptorBytes:    isRaw,
		Serialized:      true,
	})
	logger.LogDebug(c, "requestBody: %s", jsonData)
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, nil, nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return adaptor, body, closer, nil
}
