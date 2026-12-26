package controller

import (
	"context"
	"encoding/json"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/replay"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/tokenkit"
	hosttypes "github.com/QuantumNous/new-api/types"
)

const shadowOutputLimit = 64

// Estimates use a unit group ratio and the sanitized request. No wallet,
// subscription, quota ledger or production billing session is consulted.
func (gatewayReplayHost) Project(_ context.Context, result *replay.Result, body json.RawMessage) {
	usage := dto.Usage{PromptTokens: tokenkit.Estimate(result.Model, string(body)), CompletionTokens: shadowOutputLimit}
	if result.InputTokens != nil {
		usage.PromptTokens = *result.InputTokens
	}
	if result.OutputTokens != nil {
		usage.CompletionTokens = *result.OutputTokens
	}
	if result.ReasoningTokens != nil {
		usage.CompletionTokenDetails.ReasoningTokens = *result.ReasoningTokens
	}
	if result.CacheReadTokens != nil {
		usage.PromptTokensDetails.CachedTokens = *result.CacheReadTokens
	}
	if result.CacheWriteTokens != nil {
		usage.PromptTokensDetails.CachedCreationTokens = *result.CacheWriteTokens
	}
	if result.Protocol == types.RelayFormatClaude {
		usage.UsageSemantic = dto.BillingUsageSemanticAnthropic
	}
	result.ProjectedQuota = shadowPrice(result.Model, &usage, body)
}

func shadowPrice(name string, usage *dto.Usage, body []byte) *int {
	name = ratio_setting.FormatMatchingModelName(name)
	if billing_setting.GetBillingMode(name) == billing_setting.BillingModeTieredExpr {
		expr, ok := billing_setting.GetBillingExpr(name)
		if !ok {
			return nil
		}
		frozen := &billingexpr.BillingSnapshot{ExprString: expr, ExprHash: billingexpr.ExprHashString(expr),
			ExprVersion: billingexpr.ExprVersion(expr), QuotaPerUnit: common.QuotaPerUnit, GroupRatio: 1}
		params := service.BuildTieredTokenParams(usage, usage.UsageSemantic == dto.BillingUsageSemanticAnthropic, billingexpr.UsedVars(expr))
		answer, err := billingexpr.ComputeTieredQuotaWithRequest(frozen, params, billingexpr.RequestInput{Body: body})
		if err != nil || answer.Clamp != nil || answer.ActualQuotaBeforeGroup < 0 {
			return nil
		}
		return &answer.ActualQuotaAfterGroup
	}
	price, fixed := ratio_setting.GetModelPrice(name, false)
	if fixed {
		return shadowUnits(price * common.QuotaPerUnit)
	}
	if !ratio_setting.HasConfiguredModelRatio(name) {
		return nil
	}
	ratio, _, _ := ratio_setting.GetModelRatio(name)
	cacheRatio, _ := ratio_setting.GetCacheRatio(name)
	writeRatio, _ := ratio_setting.GetCreateCacheRatio(name)
	read := usage.PromptTokensDetails.CachedTokens
	write := usage.PromptTokensDetails.CacheCreationTokensTotal()
	prompt := usage.PromptTokens
	if usage.UsageSemantic != dto.BillingUsageSemanticAnthropic {
		prompt = max(0, prompt-read-write)
	}
	cost := float64(prompt) + float64(read)*cacheRatio + float64(write)*writeRatio
	return shadowUnits(ratio * (cost + float64(usage.CompletionTokens)*ratio_setting.GetCompletionRatio(name)))
}

func shadowUnits(amount float64) *int {
	quota, err := common.QuotaRoundStrict(amount)
	if err != nil || amount < 0 {
		return nil
	}
	return &quota
}

// The highest token count alone can fall in a cheaper tier. Reserve against
// every branch, including cache writes for a previously unseen prefix.
func shadowUpperBound(name string, input int) *int {
	name = ratio_setting.FormatMatchingModelName(name)
	if billing_setting.GetBillingMode(name) == billing_setting.BillingModeTieredExpr {
		expr, ok := billing_setting.GetBillingExpr(name)
		if !ok {
			return nil
		}
		frozen := &billingexpr.BillingSnapshot{ExprString: expr, ExprHash: billingexpr.ExprHashString(expr),
			ExprVersion: billingexpr.ExprVersion(expr), QuotaPerUnit: common.QuotaPerUnit, GroupRatio: 1}
		amount, err := billingexpr.BudgetQuota(frozen, input, shadowOutputLimit)
		if err != nil {
			return nil
		}
		return &amount
	}
	if price, fixed := ratio_setting.GetModelPrice(name, false); fixed {
		return shadowUnits(math.Ceil(price * common.QuotaPerUnit))
	}
	if !ratio_setting.HasConfiguredModelRatio(name) {
		return nil
	}
	ratio, _, _ := ratio_setting.GetModelRatio(name)
	completion := ratio_setting.GetCompletionRatio(name)
	read, _ := ratio_setting.GetCacheRatio(name)
	write, _ := ratio_setting.GetCreateCacheRatio(name)
	if ratio < 0 || completion < 0 || write < 0 || read < 0 {
		return nil
	}
	multiplier := max(1.0, hosttypes.ClaudeCacheCreation1hMultiplier, hosttypes.OpenAICacheCreation12hMultiplier)
	return shadowUnits(math.Ceil(ratio * (float64(input)*(1+read+write*multiplier) + shadowOutputLimit*completion)))
}

func reserveProbe(probe replay.Probe, body []byte, result *replay.Result) bool {
	upper := shadowUpperBound(result.Model, len(body)+512)
	if upper == nil {
		result.Error = "price_unavailable"
		return false
	}
	if err := probe.Reserve(max(1, *upper)); err != nil {
		result.Error = "budget_exceeded"
		return false
	}
	return true
}
