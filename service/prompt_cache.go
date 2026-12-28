package service

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// Price only the cache-related input, using the ratios frozen for this attempt.
// An opaque expression or overlapping usage cannot establish attribution.
func promptCacheEvent(info *relaycommon.RelayInfo, charge textCharge) model.PromptCacheEvent {
	tokens := sessionTextTokens(info, charge)
	summary := charge.summary
	event := model.PromptCacheEvent{
		EventKey:  common.GenerateHMAC(fmt.Sprintf("cache-usage:%d:%d:%s", info.UserId, info.TokenId, info.RequestId)),
		HourStart: time.Now().Truncate(time.Hour).Unix(), UserID: info.UserId, TokenID: info.TokenId,
		ChannelID: info.GetChannelID(), UseGroup: info.UsingGroup, ModelName: summary.ModelName,
		InputTokens: tokens.InputTokens, ReadTokens: tokens.CacheReadTokens, WriteTokens: tokens.CacheWriteTokens,
		Write5m: int64(summary.CacheCreationTokens5m), Write1h: int64(summary.CacheCreationTokens1h), Write12h: int64(summary.CacheCreationTokens12h),
	}
	if charge.tieredApplied || info.TieredBillingSnapshot != nil || info.PriceData.UsePrice || summary.FixedPriceBilling ||
		summary.ModelRatio <= 0 || summary.GroupRatio <= 0 || summary.Quota <= 0 || info.QuotaClamp != nil ||
		len(info.PriceData.OtherRatios()) > 0 || event.ReadTokens+event.WriteTokens > event.InputTokens {
		return event
	}
	remaining := event.WriteTokens - event.Write5m - event.Write1h - event.Write12h
	if remaining < 0 || event.Write5m < 0 || event.Write1h < 0 || event.Write12h < 0 {
		return event
	}
	unit := summary.ModelRatio * summary.GroupRatio
	read := float64(event.ReadTokens) * summary.CacheRatio * unit
	write := (float64(remaining)*summary.CacheCreationRatio + float64(event.Write5m)*summary.CacheCreationRatio5m +
		float64(event.Write1h)*summary.CacheCreationRatio1h + float64(event.Write12h)*summary.CacheCreationRatio12h) * unit
	saved := float64(event.ReadTokens+event.WriteTokens)*unit - read - write
	if read >= 0 && write >= 0 && !math.IsNaN(saved) && !math.IsInf(saved, 0) {
		event.ReadQuota, event.WriteQuota, event.SavedQuota = &read, &write, &saved
	}
	return event
}

func hasPromptCacheEvidence(charge textCharge) bool {
	usage := charge.originUsage
	return reportsCacheUsageFields(usage) || usage != nil && (usage.PromptTokensDetails.CacheReadReported ||
		usage.InputTokensDetails != nil && usage.InputTokensDetails.CacheReadReported)
}

// Persist a category only. A changed prefix is evidence of a difference, not proof of causality.
func promptMissReason(request *gin.Context, info *relaycommon.RelayInfo) string {
	current := observation(request)
	if current == nil || current.info != info || current.history == nil {
		return "unavailable"
	}
	diff := current.history.Compare(current.turn)
	switch {
	case diff.ModelChanged:
		return "model_changed"
	case diff.ChannelChanged:
		return "channel_changed"
	case diff.KeyChanged:
		return "key_changed"
	case diff.ProtocolChanged:
		return "protocol_changed"
	default:
		return diff.Output.Kind
	}
}

func recordPromptCache(request *gin.Context, info *relaycommon.RelayInfo, charge textCharge) {
	if info.UserId <= 0 || info.RequestId == "" || !hasPromptCacheEvidence(charge) || info.IsChannelTest {
		return
	}
	if info.StreamStatus != nil && info.StreamStatus.Observation().UsageSource == relaycommon.StreamUsageSourceLocal {
		return
	}
	event := promptCacheEvent(info, charge)
	if event.ReadTokens == 0 && event.InputTokens > 0 {
		event.MissReason = promptMissReason(request, info)
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionStoreTimeout)
	defer cancel()
	if err := event.Record(ctx); err != nil {
		common.SysError(common.LogText("failed to persist prompt cache usage: %s", err.Error()))
	}
}
