package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// RelayTranslations answers GET /v1/realtime/translations: one upstream
// translation session, billed as it ends. It follows the realtime route's
// lifecycle — channel selection, pre-charge, refund on failure — and upgrades
// the client's WebSocket itself, because the surface carries no JSON body.
func RelayTranslations(c *gin.Context) {
	requestID := c.GetString(common.RequestIdKey)
	var newAPIError *types.NewAPIError
	defer func() {
		if newAPIError != nil {
			logger.LogError(c, common.LogText("relay error: %s", common.LocalLogPreview(newAPIError.Error())))
			newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestID))
			helper.WssError(c, nil, newAPIError.ToOpenAIError())
		}
	}()

	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAIRealtime, &dto.BaseRequest{}, nil)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}
	if newAPIError = relay.PrepareRequestBilling(c, relayInfo); newAPIError != nil {
		return
	}
	defer func() {
		newAPIError = relay.RefundFailedRequestBilling(c, relayInfo, newAPIError)
	}()

	// Channel selection moves the relay into the group it chose, so base
	// pricing before the attempt the way the relay loop does.
	if billingErr := service.PrepareTieredBillingForSelectedGroup(c, relayInfo); billingErr != nil {
		newAPIError = billingErr
		return
	}
	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: common.NormalizeRelayPath(c.Request.URL.Path),
		Retry:       common.GetPointer(0),
	}
	channel, channelErr := getChannel(c, relayInfo, retryParam)
	if channelErr != nil {
		newAPIError = channelErr
		return
	}
	service.AppendUsedChannel(c, channel.Id)
	newAPIError = relay.TranslateRealtime(c, relayInfo)
	if newAPIError == nil {
		service.MarkRequestPolicySuccess(c, relayInfo.StreamStatus)
	}
}
