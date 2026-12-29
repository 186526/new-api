package service

import (
	"github.com/186526/new-api/pkg/billingexpr"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// EstimateDubiasCharge skips the cache-affinity and usage side effects of
// priceTextCharge. A failed expression is never presented as its reservation.
func EstimateDubiasCharge(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) (int, bool) {
	if snap := info.TieredBillingSnapshot; snap != nil {
		vars := billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash)
		params := BuildTieredTokenParams(usage, info.RelayFormat == types.RelayFormatClaude, vars)
		result, err := billingexpr.ComputeTieredQuotaWithRequest(snap, params, *info.BillingRequestInput)
		return result.ActualQuotaAfterGroup, err == nil && result.Clamp == nil
	}
	summary := calculateTextQuotaSummary(ctx, info, usage)
	return summary.Quota, info.QuotaClamp == nil
}
