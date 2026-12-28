package batchsettle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/pkg/billingexpr"
	"github.com/186526/new-api/relaykit/dto"
	kitreasoning "github.com/186526/new-api/relaykit/relayconvert/reasoning"
	"github.com/186526/new-api/service/batchusage"
	"github.com/186526/new-api/service/internal/usageparams"
	"github.com/186526/new-api/setting/batch_settlement_setting"
	"github.com/186526/new-api/setting/billing_setting"
	"github.com/186526/new-api/setting/model_setting"
	"github.com/186526/new-api/setting/operation_setting"
	"github.com/186526/new-api/setting/ratio_setting"
	hostreasoning "github.com/186526/new-api/setting/reasoning"
	hosttypes "github.com/186526/new-api/types"
)

// SettlementResult is the accounting answer for one batch.
type SettlementResult struct {
	Passed           bool
	Charged          int
	RefundQuota      int
	PromptTokens     int
	CompletionTokens int
	CacheReadTokens  int
	CacheWriteTokens int
	PassCount        int
	Unbilled         bool
	// AdditionalQuota is the part of Charged above PrechargedQuota. The host's
	// Record callback must debit this amount together with writing the log.
	AdditionalQuota int
	// TimedOut marks a record charged from its reservation after MaxTrackSeconds.
	TimedOut       bool
	TrackedSeconds int
	// The consume log keeps prompt counts in the provider's billing semantic.
	CacheOutsidePrompt int
}

// InputTokens includes cache tokens that Anthropic reports outside the prompt.
func (result SettlementResult) InputTokens() int {
	return saturatingAdd(result.PromptTokens, result.CacheOutsidePrompt)
}

func (result *SettlementResult) addUsage(usage *dto.Usage) {
	read := max(usage.PromptTokensDetails.CachedTokens, 0)
	write := usage.PromptTokensDetails.CacheCreationTokensTotal()
	if usage.UsageSemantic == dto.BillingUsageSemanticAnthropic {
		split := saturatingAdd(max(usage.ClaudeCacheCreation5mTokens, 0), max(usage.ClaudeCacheCreation1hTokens, 0))
		write = max(write, split)
		result.CacheOutsidePrompt = saturatingAdd(result.CacheOutsidePrompt, saturatingAdd(read, write))
	}
	result.PromptTokens = saturatingAdd(result.PromptTokens, max(usage.PromptTokens, 0))
	result.CompletionTokens = saturatingAdd(result.CompletionTokens, max(usage.CompletionTokens, 0))
	result.CacheReadTokens = saturatingAdd(result.CacheReadTokens, read)
	result.CacheWriteTokens = saturatingAdd(result.CacheWriteTokens, write)
}

// Settle prices the successful output lines of one batch. Damaged output
// invalidates a durable settlement and never yields a partial charge. Successful
// responses without usage use the operator's per-request fallback.
func Settle(ctx context.Context, record Record, output io.Reader) (SettlementResult, error) {
	if record.PrechargedQuota < 0 {
		return SettlementResult{}, errors.New("precharged quota cannot be negative")
	}
	expected := 0
	if record.OperationID != "" {
		expected = record.RequestCount
		if expected <= 0 || expected > batchusage.MaxRequests {
			return SettlementResult{}, errors.New("invalid batch request count")
		}
	}
	result := SettlementResult{}
	if !record.CreatedAt.IsZero() {
		result.TrackedSeconds = int(maxInt64(0, int64(time.Since(record.CreatedAt).Seconds())))
	}
	setting := batch_settlement_setting.Get()
	price := func(model string, usage *dto.Usage) (int, error) {
		if model == "" {
			model = record.Model
		}
		if record.FreeModels[model] {
			return 0, nil
		}
		if record.Fallback != nil && (usage == nil || !hasBatchPrice(resolveBatchBillingModelName(model))) {
			return *record.Fallback, nil
		}
		if usage == nil {
			return common.QuotaFromFloatStrict(max(0, setting.PrechargePerRequest))
		}
		return PriceUsage(ctx, record, model, usage)
	}
	err := batchusage.VisitOutput(output, expected, func(line batchusage.Line) error {
		return result.accumulate(ctx, line, price)
	})
	if err != nil {
		if record.OperationID == "" && errors.Is(err, batchusage.ErrOutputRead) {
			return SettlementResult{Passed: true, Charged: record.PrechargedQuota, PassCount: record.RequestCount, TrackedSeconds: result.TrackedSeconds}, nil
		}
		return SettlementResult{}, err
	}
	if result.PassCount == 0 {
		result.Unbilled = true
		result.RefundQuota = record.PrechargedQuota
		return result, nil
	}

	result.Passed = true

	result.RefundQuota = maxInt(record.PrechargedQuota-result.Charged, 0)
	result.AdditionalQuota = maxInt(result.Charged-record.PrechargedQuota, 0)
	return result, nil
}

// MeasureUsage reads the same terminal output without pricing it. A failed
// read must remain retryable because there is no reservation to fall back on.
func MeasureUsage(ctx context.Context, output io.Reader) (SettlementResult, error) {
	var result SettlementResult
	err := batchusage.VisitOutput(output, 0, func(line batchusage.Line) error {
		return result.accumulate(ctx, line, nil)
	})
	if err != nil {
		return SettlementResult{}, err
	}
	return result, nil
}

func (result *SettlementResult) accumulate(ctx context.Context, line batchusage.Line, price func(string, *dto.Usage) (int, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !isSuccessfulLine(line) {
		return nil
	}
	result.PassCount++
	usage, err := parseBatchUsage(line.Usage)
	if err != nil {
		return fmt.Errorf("parse usage for batch request %s: %w", line.CustomID, err)
	}
	if hasBillableUsage(usage) {
		result.addUsage(usage)
	} else {
		usage = nil
	}
	if price == nil {
		return nil
	}
	quota, err := price(line.Model, usage)
	if err != nil {
		return err
	}
	if quota < 0 || quota > common.MaxQuota-result.Charged {
		return errors.New("invalid batch amount")
	}
	result.Charged += quota
	return nil
}

func isSuccessfulLine(line batchusage.Line) bool {
	return !line.Error && line.StatusCode >= 200 && line.StatusCode < 300
}

func parseBatchUsage(raw json.RawMessage) (*dto.Usage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var usage dto.Usage
	if err := json.Unmarshal(raw, &usage); err != nil {
		return nil, err
	}
	return canonicalBatchUsage(&usage), nil
}

func hasBillableUsage(usage *dto.Usage) bool {
	if usage == nil {
		return false
	}
	return usage.PromptTokens > 0 || usage.CompletionTokens > 0 ||
		usage.InputTokens > 0 || usage.OutputTokens > 0 ||
		usage.PromptTokensDetails.CachedTokens > 0 ||
		usage.PromptTokensDetails.CacheCreationTokensTotal() > 0
}

func canonicalBatchUsage(usage *dto.Usage) *dto.Usage {
	if canonical, ok := usage.BillingUsage.CanonicalUsage(); ok {
		return canonical
	}
	// Native Responses JSONL has no gateway snapshot. Its cache breakdown
	// and token counts use input/output names rather than prompt/completion.
	if (usage.UsageSemantic == "" || usage.UsageSemantic == dto.BillingUsageSemanticOpenAI) &&
		(usage.InputTokens != 0 || usage.OutputTokens != 0 || usage.InputTokensDetails != nil) {
		if canonical, ok := dto.NewOpenAIResponsesBillingUsage(usage).CanonicalUsage(); ok {
			return canonical
		}
	}
	return usage
}

// PriceUsage is the pricing hook for one batch output line. The default uses
// the gateway's current billing settings. The host may replace it when an
// integration needs additional request-dependent pricing context.
var PriceUsage = priceCanonicalUsage

// PriceBatchUsage prices one usage with the gateway's ordinary ratio or
// expression settings. It does not require a gin request. Request-conditional
// expression probes use their default branches because an output JSONL line
// does not retain the original request headers or body.
func PriceBatchUsage(ctx context.Context, record Record, modelName string, usage *dto.Usage) (int, error) {
	if usage == nil {
		return 0, nil
	}
	return priceCanonicalUsage(ctx, record, modelName, canonicalBatchUsage(usage))
}

func priceCanonicalUsage(_ context.Context, record Record, modelName string, usage *dto.Usage) (int, error) {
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
		return common.QuotaFromFloatStrict(modelPrice * common.QuotaPerUnit * groupRatio)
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
	return common.QuotaFromFloatStrict(cost)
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
	// Batch output is external JSONL. Clamp each component before subtraction
	// and keep aggregate cache usage without inferring an image-cache split.
	counts := usageparams.Counts(usage)
	counts.P = max(counts.P, 0)
	counts.C = max(counts.C, 0)
	counts.CR = max(counts.CR, 0)
	counts.CC = max(counts.CC, 0)
	counts.CC1h = max(counts.CC1h, 0)
	counts.Img = max(counts.Img, 0)
	counts.AI = max(counts.AI, 0)
	counts.ImgO = max(counts.ImgO, 0)
	counts.AO = max(counts.AO, 0)
	if usage.UsageSemantic != dto.BillingUsageSemanticAnthropic {
		return usageparams.OpenAI(counts, usedVars)
	}
	// Batch expressions retain the physical counts for each write lifetime.
	normalized := usageparams.Anthropic(counts, usedVars)
	normalized.CC, normalized.CC1h = counts.CC, counts.CC1h
	return normalized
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
