package batchsettle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/service/batchusage"
	"github.com/QuantumNous/new-api/setting/batch_settlement_setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hostreasoning "github.com/QuantumNous/new-api/setting/reasoning"
	hosttypes "github.com/QuantumNous/new-api/types"
)

// SettlementResult is the accounting answer for one batch.
type SettlementResult struct {
	Passed           bool
	Charged          int
	RefundQuota      int
	PromptTokens     int
	CompletionTokens int
	PassCount        int
	Unbilled         bool
	// AdditionalQuota is the part of Charged above PrechargedQuota. The host's
	// Record callback must debit this amount together with writing the log.
	AdditionalQuota int
	// TimedOut marks a record charged from its reservation after MaxTrackSeconds.
	TimedOut       bool
	TrackedSeconds int
}

// Settle prices the successful output lines of one batch. Failed lines and
// damaged records do not contribute usage. A successful response without
// usage uses the operator's per-request fallback instead of guessing tokens.
func Settle(ctx context.Context, record Record, output io.Reader) (SettlementResult, error) {
	if record.PrechargedQuota < 0 {
		return SettlementResult{}, errors.New("precharged quota cannot be negative")
	}
	lines, readErr := batchusage.ReadOutput(output)
	setting := batch_settlement_setting.Get()
	result := SettlementResult{}
	if !record.CreatedAt.IsZero() {
		result.TrackedSeconds = int(maxInt64(0, int64(time.Since(record.CreatedAt).Seconds())))
	}
	if readErr != nil {
		result.Passed = true
		result.Charged = record.PrechargedQuota
		result.PassCount = record.RequestCount
		return result, nil
	}

	charged := 0
	successfulLines := 0
	for _, line := range lines {
		if !isSuccessfulLine(line) {
			continue
		}
		successfulLines++
		result.PassCount++
		if !hasUsage(line.Usage) {
			charged = saturatingAdd(charged, common.QuotaFromFloat(setting.PrechargePerRequest))
			continue
		}

		var usage dto.Usage
		if err := json.Unmarshal(line.Usage, &usage); err != nil {
			return SettlementResult{}, fmt.Errorf("parse usage for batch request %s: %w", line.CustomID, err)
		}
		if !hasBillableUsage(&usage) {
			charged = saturatingAdd(charged, common.QuotaFromFloat(setting.PrechargePerRequest))
			continue
		}
		usage = *canonicalBatchUsage(&usage)
		result.PromptTokens = saturatingAdd(result.PromptTokens, maxInt(usage.PromptTokens, 0))
		result.CompletionTokens = saturatingAdd(result.CompletionTokens, maxInt(usage.CompletionTokens, 0))
		modelName := line.Model
		if modelName == "" {
			modelName = record.Model
		}
		usageQuota, err := PriceUsage(ctx, record, modelName, &usage)
		if err != nil {
			return SettlementResult{}, err
		}
		charged = saturatingAdd(charged, maxInt(usageQuota, 0))
	}
	if successfulLines == 0 {
		result.Unbilled = true
		result.RefundQuota = record.PrechargedQuota
		return result, nil
	}

	result.Passed = true
	result.Charged = common.QuotaFromFloat(float64(charged))
	result.RefundQuota = maxInt(record.PrechargedQuota-result.Charged, 0)
	result.AdditionalQuota = maxInt(result.Charged-record.PrechargedQuota, 0)
	return result, nil
}

func isSuccessfulLine(line batchusage.Line) bool {
	return !line.Error && line.StatusCode >= 200 && line.StatusCode < 300
}

func hasUsage(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

func hasBillableUsage(usage *dto.Usage) bool {
	if usage == nil {
		return false
	}
	if usage.BillingUsage != nil {
		if canonical, ok := usage.BillingUsage.CanonicalUsage(); ok {
			usage = canonical
		}
	}
	return usage.PromptTokens > 0 || usage.CompletionTokens > 0 ||
		usage.InputTokens > 0 || usage.OutputTokens > 0 ||
		usage.PromptTokensDetails.CachedTokens > 0 ||
		usage.PromptTokensDetails.CacheCreationTokensTotal() > 0
}

func canonicalBatchUsage(usage *dto.Usage) *dto.Usage {
	if usage != nil && usage.BillingUsage != nil {
		if canonical, ok := usage.BillingUsage.CanonicalUsage(); ok {
			return canonical
		}
	}
	return usage
}

// PriceUsage is the pricing hook for one batch output line. The default uses
// the gateway's current billing settings. The host may replace it when an
// integration needs additional request-dependent pricing context.
var PriceUsage = PriceBatchUsage

// PriceBatchUsage prices one usage with the gateway's ordinary ratio or
// expression settings. It does not require a gin request. Request-conditional
// expression probes use their default branches because an output JSONL line
// does not retain the original request headers or body.
func PriceBatchUsage(_ context.Context, record Record, modelName string, usage *dto.Usage) (int, error) {
	if usage == nil {
		return 0, nil
	}
	usage = canonicalBatchUsage(usage)
	modelName = resolveBatchBillingModelName(modelName)
	groupRatio := batchGroupRatio(record.Group)
	if billing_setting.GetBillingMode(modelName) == billing_setting.BillingModeTieredExpr {
		return priceBatchTiered(modelName, groupRatio, usage)
	}
	return priceBatchRatio(modelName, groupRatio, usage)
}

func batchGroupRatio(group string) float64 {
	if group == "" {
		group = "default"
	}
	if customRatio, ok := ratio_setting.GetGroupGroupRatio(group, group); ok {
		return customRatio
	}
	return ratio_setting.GetGroupRatio(group)
}

func priceBatchTiered(modelName string, groupRatio float64, usage *dto.Usage) (int, error) {
	expression, ok := billing_setting.GetBillingExpr(modelName)
	if !ok {
		return 0, fmt.Errorf("model %s has no billing expression", modelName)
	}
	expressionHash := billingexpr.ExprHashString(expression)
	parameters := batchTokenParameters(usage, billingexpr.UsedVarsByHash(expression, expressionHash))
	result, err := billingexpr.ComputeTieredQuotaWithRequest(&billingexpr.BillingSnapshot{
		ExprString:   expression,
		ExprHash:     expressionHash,
		GroupRatio:   groupRatio,
		QuotaPerUnit: common.QuotaPerUnit,
		ExprVersion:  billingexpr.ExprVersion(expression),
	}, parameters, billingexpr.RequestInput{})
	if err != nil {
		return 0, err
	}
	return result.ActualQuotaAfterGroup, nil
}

func priceBatchRatio(modelName string, groupRatio float64, usage *dto.Usage) (int, error) {
	if modelPrice, ok := ratio_setting.GetModelPrice(modelName, false); ok {
		return common.QuotaFromFloat(modelPrice * common.QuotaPerUnit * groupRatio), nil
	}
	modelRatio, ok, matchedName := ratio_setting.GetModelRatio(modelName)
	if !ok {
		return 0, fmt.Errorf("model %s ratio is not configured", matchedName)
	}
	completionRatio := ratio_setting.GetCompletionRatio(modelName)
	cacheRatio, _ := ratio_setting.GetCacheRatio(modelName)
	cacheCreationRatio, _ := ratio_setting.GetCreateCacheRatio(modelName)
	imageRatio, _ := ratio_setting.GetImageRatio(modelName)
	cost := ratioCost(usage, completionRatio, cacheRatio, cacheCreationRatio, imageRatio)
	cost *= modelRatio * groupRatio
	if audioTokens := maxInt(usage.PromptTokensDetails.AudioTokens, 0); audioTokens > 0 {
		audioPrice := operation_setting.GetGeminiInputAudioPricePerMillionTokens(modelName)
		if audioPrice > 0 {
			cost += float64(audioTokens) * audioPrice / 1_000_000 * common.QuotaPerUnit * groupRatio
		}
	}
	if modelRatio*groupRatio != 0 && cost == 0 && (usage.PromptTokens > 0 || usage.CompletionTokens > 0) {
		cost = 1
	}
	return common.QuotaFromFloat(cost), nil
}

func ratioCost(usage *dto.Usage, completionRatio, cacheRatio, cacheCreationRatio, imageRatio float64) float64 {
	promptTokens := float64(maxInt(usage.PromptTokens, 0))
	completionTokens := float64(maxInt(usage.CompletionTokens, 0))
	cacheTokens := float64(maxInt(usage.PromptTokensDetails.CachedTokens, 0))
	cacheCreationTokens := float64(maxInt(usage.PromptTokensDetails.CacheCreationTokensTotal(), 0))
	imageTokens := float64(maxInt(usage.PromptTokensDetails.ImageTokens, 0))
	cacheCreationOneHourRatio := cacheCreationRatio * hosttypes.ClaudeCacheCreation1hMultiplier
	basePrompt := promptTokens
	if usage.UsageSemantic != dto.BillingUsageSemanticAnthropic {
		basePrompt -= cacheTokens + cacheCreationTokens + imageTokens
		basePrompt = math.Max(basePrompt, 0)
	}
	weightedCacheCreation := cacheCreationTokens * cacheCreationRatio
	if usage.UsageSemantic == dto.BillingUsageSemanticAnthropic {
		remaining := maxInt(
			usage.PromptTokensDetails.CacheCreationTokensTotal()-usage.ClaudeCacheCreation5mTokens-usage.ClaudeCacheCreation1hTokens,
			0,
		)
		weightedCacheCreation =
			float64(remaining)*cacheCreationRatio +
				float64(maxInt(usage.ClaudeCacheCreation5mTokens, 0))*cacheCreationRatio +
				float64(maxInt(usage.ClaudeCacheCreation1hTokens, 0))*cacheCreationOneHourRatio
	} else {
		longLived := float64(usage.PromptTokensDetails.CacheWrite12hTokens())
		weightedCacheCreation =
			(cacheCreationTokens-longLived)*cacheCreationRatio +
				longLived*cacheCreationRatio*hosttypes.OpenAICacheCreation12hMultiplier
	}
	promptQuota := basePrompt +
		cacheTokens*cacheRatio +
		weightedCacheCreation +
		imageTokens*imageRatio
	return promptQuota + completionTokens*completionRatio
}

func resolveBatchBillingModelName(origin string) string {
	var candidates []string
	if !kitreasoning.ParseModelModifiers(origin).HasModifiers() {
		candidates = append(candidates, origin)
	}
	candidates = append(candidates, hostreasoning.CanonicalBillingModelNames(origin)...)
	base := hostreasoning.BaseModelName(origin)
	if deepSeekBase, _, _, ok := hostreasoning.ParseDeepSeekV4ThinkingSuffix(base); ok && !model_setting.ShouldPreserveThinkingSuffix(base) {
		candidates = append(candidates, deepSeekBase)
	}
	candidates = append(candidates, base)
	for _, candidate := range candidates {
		if hasBatchPrice(candidate) {
			return ratio_setting.FormatMatchingModelName(candidate)
		}
	}
	return ratio_setting.FormatMatchingModelName(base)
}

func hasBatchPrice(modelName string) bool {
	modelName = ratio_setting.FormatMatchingModelName(modelName)
	if _, ok := ratio_setting.GetModelPrice(modelName, false); ok {
		return true
	}
	if ratio_setting.HasConfiguredModelRatio(modelName) {
		return true
	}
	return billing_setting.GetBillingMode(modelName) == billing_setting.BillingModeTieredExpr
}

func batchTokenParameters(usage *dto.Usage, usedVars map[string]bool) billingexpr.TokenParams {
	p := float64(maxInt(usage.PromptTokens, 0))
	c := float64(maxInt(usage.CompletionTokens, 0))
	cr := float64(maxInt(usage.PromptTokensDetails.CachedTokens, 0))
	cc := float64(maxInt(usage.PromptTokensDetails.CacheCreationTokensTotal(), 0))
	cc1h := float64(0)
	cc12h := float64(0)
	if usage.UsageSemantic == dto.BillingUsageSemanticAnthropic {
		split5m, split1h := relayconvert.NormalizeCacheCreationSplit(
			usage.PromptTokensDetails.CacheCreationTokensTotal(),
			usage.ClaudeCacheCreation5mTokens,
			usage.ClaudeCacheCreation1hTokens,
		)
		cc = float64(maxInt(split5m, 0))
		cc1h = float64(maxInt(split1h, 0))
	}
	img := float64(maxInt(usage.PromptTokensDetails.ImageTokens, 0))
	ai := float64(maxInt(usage.PromptTokensDetails.AudioTokens, 0))
	imgO := float64(maxInt(usage.CompletionTokenDetails.ImageTokens, 0))
	ao := float64(maxInt(usage.CompletionTokenDetails.AudioTokens, 0))
	inputLen := p
	if usage.UsageSemantic == dto.BillingUsageSemanticAnthropic {
		inputLen = p + cr + cc + cc1h
		p += unpricedCache(usedVars, cr, cc, cc1h)
	} else {
		if usedVars["cr"] {
			p -= cr
		}
		cc12h = float64(usage.PromptTokensDetails.CacheWrite12hTokens())
		cc -= cc12h
		ccTokens := cc
		if usedVars["cc12h"] {
			p -= cc12h
		} else {
			ccTokens += cc12h
			cc += cc12h * hosttypes.OpenAICacheCreation12hMultiplier
			cc12h = 0
		}
		if usedVars["cc"] {
			p -= ccTokens
		} else {
			p += cc - ccTokens
			cc = 0
		}
		if usedVars["img"] {
			p -= img
		}
		if usedVars["ai"] {
			p -= ai
		}
		if usedVars["img_o"] {
			c -= imgO
		}
		if usedVars["ao"] {
			c -= ao
		}
	}
	return billingexpr.TokenParams{
		P:     math.Max(p, 0),
		C:     math.Max(c, 0),
		Len:   inputLen,
		CR:    cr,
		CC:    cc,
		CC1h:  cc1h,
		CC12h: cc12h,
		Img:   img,
		ImgO:  imgO,
		AI:    ai,
		AO:    ao,
	}
}

func unpricedCache(usedVars map[string]bool, cacheRead, cacheCreation, cacheCreation1h float64) float64 {
	total := float64(0)
	if !usedVars["cr"] {
		total += cacheRead
	}
	if !usedVars["cc1h"] {
		cacheCreation += cacheCreation1h * hosttypes.ClaudeCacheCreation1hMultiplier
	}
	if !usedVars["cc"] {
		total += cacheCreation
	}
	return total
}

func saturatingAdd(left, right int) int {
	if right > 0 && left > math.MaxInt-right {
		return math.MaxInt
	}
	if right < 0 && left < math.MinInt-right {
		return math.MinInt
	}
	return left + right
}

func maxInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}

func maxInt64(left, right int64) int64 {
	if left > right {
		return left
	}
	return right
}
