package relay

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func ResponsesHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	var responsesReq *dto.OpenAIResponsesRequest
	var compactionReq *dto.OpenAIResponsesCompactionRequest
	switch req := info.Request.(type) {
	case *dto.OpenAIResponsesRequest:
		responsesReq = req
	case *dto.OpenAIResponsesCompactionRequest:
		compactionReq = req
		// Only fields documented for POST /v1/responses/compact are forwarded:
		// model, input, instructions, previous_response_id, prompt_cache_key,
		// prompt_cache_options, prompt_cache_retention, service_tier.
		// Undocumented Codex-parity fields (tools, reasoning, text) are parsed
		// for client compatibility but intentionally not sent upstream.
		responsesReq = responsesRequestFromCompaction(req)
	default:
		return types.NewErrorWithStatusCode(
			fmt.Errorf("invalid request type, expected dto.OpenAIResponsesRequest or dto.OpenAIResponsesCompactionRequest, got %T", info.Request),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	// A Responses input that ends with a compaction_trigger item asks for the
	// conversation to be summarized, not answered. The compact endpoint (or the
	// Chat fallback on a channel without one) produces that summary, and this
	// handler publishes it as a Responses answer. Only the Responses shape carries
	// a trigger, so the derived request of a compact call is skipped.
	if compactionReq == nil {
		if handled, apiErr := responsesCompactionTriggerAnswer(c, info, responsesReq); handled {
			return apiErr
		}
	}

	// background asks for an asynchronous response the client polls by id.
	// Only a stateful Responses upstream keeps that state; any other channel is
	// told so before it silently answers in the foreground.
	if backgroundRequested(c) && !relaycommon.TargetRequestFieldsFor(info).ResponsesStateful {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("background is not available on this channel: the answer is returned in the foreground; retry without background"),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	// A channel without a compact endpoint can still answer one by summarizing the
	// conversation with a Chat completion. The setting is off by default, so a
	// channel keeps the native endpoint (and its 400) unless an administrator
	// opted into the Chat fallback. The channel settings live on the attempt's
	// channel meta, which the handler attaches before reading them.
	if compactionReq != nil {
		info.InitChannelMeta(c)
		// The compact endpoint is answered as one document, so a client that asked
		// for a stream is told rather than silently given a single body it would
		// misread as an event sequence.
		if compactionReq.IsStream(c.Request) {
			return types.NewErrorWithStatusCode(
				fmt.Errorf("/v1/responses/compact does not support streaming; send stream:false"),
				types.ErrorCodeInvalidRequest,
				http.StatusBadRequest,
				types.ErrOptionWithSkipRetry(),
			)
		}
		if info.ChannelSetting.UsesChatCompaction() && !common.SupportsResponsesCompact(info.ChannelType, info.ApiType) {
			return responsesCompactionViaChat(c, info, compactionReq)
		}
	}

	// A hosted web tool the channel cannot run is served by the middle layer
	// instead: the request becomes function-tool rounds whose searches and fetches
	// this relay executes, and the client reads only the final answer. The tool
	// that is taken over is decided per tool, so a search the channel runs itself
	// stays in the body it sends. The channel settings that decide it live on the
	// attempt's channel meta, which the handler attaches before reading them, the
	// way the compaction branch above does.
	if compactionReq == nil {
		info.InitChannelMeta(c)
		if round, serveSearch := shouldResponsesUseServerSearch(c, info, responsesReq); serveSearch {
			return runResponsesServerSearch(c, info, responsesReq, round)
		}
	}

	adaptor, requestBody, closer, apiErr := PrepareResponsesRequest(c, info, responsesReq)
	if apiErr != nil {
		return apiErr
	}
	defer closer.Close()
	// The bridge has to be installed before DoRequest: it is what rewrites
	// RelayMode and RequestURLPath into the channel's native shape, and the
	// adaptor builds the upstream URL from them. PrepareResponsesRequest set
	// ProtocolBridgeApplied while it converted the body, so the two halves read
	// one decision.
	var bridge *protocolBridge
	if info.ProtocolBridgeApplied != "" {
		bridge = enterProtocolBridge(c, info, info.ProtocolBridgeApplied)
		if bridge == nil {
			return bridgeUnavailableError()
		}
		// The defer restores the relay info after the settlement read it, and
		// still covers every early return below.
		defer func() {
			if err := bridge.Restore(); err != nil && newAPIError == nil {
				newAPIError = err
			}
		}()
	}

	var httpResp *http.Response
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	if resp != nil {
		httpResp = resp.(*http.Response)

		if httpResp.StatusCode != http.StatusOK {
			// A Claude channel answers with the envelope of the Messages API,
			// which this relay converts from rather than writes, so an
			// image-ceiling envelope is read here with the status the upstream
			// answered with; every other failed answer is read the way it
			// always was.
			newAPIError = channelErrorEnvelopeRefusal(httpResp, info, constant.APITypeAnthropic)
			if newAPIError == nil {
				newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			}
			// reset status code 重置状态码
			service.ResetStatusCode(newAPIError, statusCodeMappingStr)
			return newAPIError
		}
	}

	usage, responseErr := adaptor.DoResponse(c, httpResp, info)
	if responseErr != nil {
		// reset status code 重置状态码
		service.ResetStatusCode(responseErr, statusCodeMappingStr)
		return responseErr
	}

	// The answer is delivered before the quota is settled, so a refused write is
	// the error this handler returns and the reservation it never delivered is
	// refunded, exactly as a native lane refunds it. The relay info keeps its
	// attempt shape until the deferred Restore, so the settlement prices the
	// attempt exactly as it did before the bridge reported delivery.
	if bridge != nil {
		if delivery := bridge.Deliver(); delivery != nil {
			return delivery
		}
	}

	usageDto := usage.(*dto.Usage)
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		originModelName := info.OriginModelName
		originPriceData := info.PriceData

		_, err := helper.ModelPriceHelper(c, info, info.GetEstimatePromptTokens(), &types.TokenCountMeta{})
		if err != nil {
			info.OriginModelName = originModelName
			info.PriceData = originPriceData
			return types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry(), types.ErrOptionWithStatusCode(http.StatusBadRequest))
		}
		service.PostTextConsumeQuota(c, info, usageDto, nil)

		info.OriginModelName = originModelName
		info.PriceData = originPriceData
		return nil
	}

	ConsumeResponsesQuota(c, info, usageDto)
	return nil
}

// responsesRequestFromCompaction projects the documented compact fields onto the
// Responses request the upstream convertor reads.
func responsesRequestFromCompaction(req *dto.OpenAIResponsesCompactionRequest) *dto.OpenAIResponsesRequest {
	return &dto.OpenAIResponsesRequest{
		Model:                req.Model,
		Input:                req.Input,
		Instructions:         req.Instructions,
		PreviousResponseID:   req.PreviousResponseID,
		ParallelToolCalls:    req.ParallelToolCalls,
		ServiceTier:          req.ServiceTier,
		PromptCacheKey:       req.PromptCacheKey,
		PromptCacheOptions:   req.PromptCacheOptions,
		PromptCacheRetention: req.PromptCacheRetention,
	}
}

// ConsumeResponsesQuota applies the same settlement dispatch to HTTP and
// WebSocket Responses usage. Compact requests keep their separate repricing.
func ConsumeResponsesQuota(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
	if strings.HasPrefix(info.OriginModelName, "gpt-4o-audio") {
		service.PostAudioConsumeQuota(c, info, usage, nil)
		return
	}
	service.PostTextConsumeQuota(c, info, usage, nil)
}
