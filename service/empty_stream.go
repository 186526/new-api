package service

import (
	"errors"
	"net/http"

	"github.com/186526/new-api/i18n"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func waiveEmptyModelCharge(ctx *gin.Context, info *relaycommon.RelayInfo) bool {
	return info.IsStream && info.ChannelMeta != nil && info.ChannelSetting.NoChargeEmptyFailure &&
		!info.PerformanceBusinessRejection && !inboundRequestCanceled(ctx) && info.StreamStatus.EmptyFailure()
}

// EmptyStreamRefusal runs before an adapter synthesizes a closing frame. Once
// a protocol terminal or an independent tool charge exists, normal settlement
// must still run and waive only the model component.
func EmptyStreamRefusal(ctx *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	if !waiveEmptyModelCharge(ctx, info) || info.StreamStatus.Observation().DownstreamTerminalFlushed {
		return nil
	}
	if emptyStreamHasTools(ctx, info) {
		return nil
	}
	return types.NewErrorWithStatusCode(errors.New(i18n.T(ctx, i18n.MsgRelayUpstreamNoOutput)), types.ErrorCodeEmptyResponse, http.StatusBadGateway)
}

// SettleEmptyStreamTools preserves work that settles independently of model output.
func SettleEmptyStreamTools(ctx *gin.Context, info *relaycommon.RelayInfo) bool {
	return waiveEmptyModelCharge(ctx, info) && emptyStreamHasTools(ctx, info)
}

func emptyStreamHasTools(ctx *gin.Context, info *relaycommon.RelayInfo) bool {
	if ClientSearchBackfill(ctx) != nil {
		return true
	}
	if info.ResponsesUsageInfo != nil {
		for _, tool := range info.ResponsesUsageInfo.BuiltInTools {
			if tool != nil && tool.CallCount > 0 {
				return true
			}
		}
	}
	return false
}
