package relay

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/logger"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relay/helper"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

// PrepareRequestBilling estimates and reserves one request's charge. Transports
// provide the current request body through BodyStorage or BillingRequestInput;
// channel retries retain the resulting billing session and pricing snapshot.
func PrepareRequestBilling(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	service.BindSessionUsage(c, info)
	budgetInput, refusal := service.GatewayBudgetInput(c, info)
	if refusal != nil {
		return refusal
	}
	needSensitiveCheck := setting.ShouldCheckPromptSensitive()
	meta := &types.TokenCountMeta{TokenType: types.TokenTypeTokenizer}
	if info.Request != nil && (needSensitiveCheck || constant.CountToken) {
		meta = info.Request.GetTokenCountMeta()
	} else {
		// Avoid building CombineText when only the pricing quantities are needed.
		switch request := info.Request.(type) {
		case *dto.GeneralOpenAIRequest:
			meta.MaxTokens = int(max(lo.FromPtr(request.MaxTokens), lo.FromPtr(request.MaxCompletionTokens)))
		case *dto.OpenAIResponsesRequest:
			meta.MaxTokens = int(lo.FromPtr(request.MaxOutputTokens))
		case *dto.ClaudeRequest:
			meta.MaxTokens = int(lo.FromPtr(request.MaxTokens))
		case *dto.ImageRequest:
			meta = request.GetTokenCountMeta()
		}
	}

	if needSensitiveCheck && meta != nil {
		if contains, words := service.CheckSensitiveText(meta.CombineText); contains {
			service.RequestPolicy(c).AddEvent(service.PolicyEvent{ErrorCode: string(types.ErrorCodeSensitiveWordsDetected), ErrorSource: "local", Decision: service.PolicyDecision{Action: "stop", Reason: "local_rejection", Source: "global"}, Health: "unchanged"})
			message := fmt.Sprintf("user sensitive words detected: %s", strings.Join(words, ", "))
			logger.LogWarn(c, message)
			return types.NewError(errors.New(message), types.ErrorCodeSensitiveWordsDetected)
		}
	}

	tokens, err := service.EstimateRequestToken(c, meta, info)
	if err != nil {
		if service.IsMediaInputError(err) {
			return types.NewError(err, types.ErrorCodeCountTokenFailed, types.ErrOptionWithStatusCode(http.StatusBadRequest), types.ErrOptionWithSkipRetry())
		}
		return types.NewError(err, types.ErrorCodeCountTokenFailed)
	}
	info.SetEstimatePromptTokens(tokens)

	priceData, err := helper.ModelPriceHelper(c, info, tokens, meta)
	if err != nil {
		return types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
	}
	if budgetInput != nil {
		if !helper.HasPriceOrRatioEntry(info.GetBillingModelName()) {
			return service.GatewayUnboundedPrice(c)
		}
		return service.PreConsumeGatewayBilling(c, info, budgetInput)
	}
	if priceData.FreeModel {
		logger.LogInfo(c, common.LogText("model %s is free, skipping pre-consume", info.OriginModelName))
		return nil
	}
	return service.PreConsumeBilling(c, priceData.QuotaToPreConsume, info)
}

func prepareServerToolBilling(c *gin.Context, tool, chat *relaycommon.RelayInfo, quota *service.ServerSearchQuota) *types.NewAPIError {
	price, err := helper.ModelPriceHelper(c, tool, 0, &types.TokenCountMeta{})
	if err != nil {
		return searchPricingError(err)
	}
	if refusal := service.GuardGatewayBudgetTool(c, chat, tool, quota); refusal != nil {
		return refusal
	}
	if price.FreeModel || price.QuotaToPreConsume == 0 {
		return nil
	}
	target, err := quota.ReservationTarget(chat.PriceData.QuotaToPreConsume, price.QuotaToPreConsume)
	if err != nil {
		return searchPricingError(err)
	}
	return service.PreConsumeBilling(c, target, chat)
}

// settleCanceledRequestBilling keeps the reservation of a request whose client
// disconnected while the upstream call was in flight. The upstream accepted the
// work, so the request is charged at the reserved amount instead of refunded; a
// free refund would let a client end every call after dispatch and pay nothing.
// It answers true when the reservation was handled here.
func settleCanceledRequestBilling(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if info == nil || !info.ClientCanceledUpstream || info.Billing == nil {
		return false
	}
	quota := info.Billing.GetPreConsumedQuota()
	if quota <= 0 {
		return false
	}
	if err := info.Billing.Settle(quota); err != nil {
		logger.LogError(c, fmt.Sprintf("failed to settle the reservation of a client-canceled request: %s", err.Error()))
	}
	return true
}

// RefundFailedRequestBilling applies the common final-failure policy after all
// eligible attempts have ended. A settled BillingSession never refunds again.
func RefundFailedRequestBilling(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError) *types.NewAPIError {
	if apiErr == nil {
		return nil
	}
	apiErr = service.NormalizeViolationFeeError(apiErr)
	if !settleCanceledRequestBilling(c, info) {
		service.RefundRequestBilling(c, info)
	}
	service.ChargeViolationFeeIfNeeded(c, info, apiErr)
	return apiErr
}
