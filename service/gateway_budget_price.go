package service

import (
	"errors"
	"math"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/pkg/billingexpr"
	relaycommon "github.com/186526/new-api/relay/common"
	relayconstant "github.com/186526/new-api/relay/constant"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/setting/operation_setting"
	"github.com/tidwall/gjson"
)

var errBudgetPrice = errors.New("gateway request price cannot be bounded")

func gatewayMaximum(info *relaycommon.RelayInfo, raw []byte) (int, error) {
	doc := gjson.ParseBytes(raw)
	if !doc.IsObject() || !gjson.ValidBytes(raw) || info.QuotaClamp != nil {
		return 0, errBudgetPrice
	}
	if nested := doc.Get("response"); nested.IsObject() && doc.Get("type").String() == "response.create" {
		doc = nested
	}
	if nested := doc.Get("request"); nested.IsObject() {
		doc = nested
	}
	price := info.PriceData
	if price.GroupRatioInfo.GroupRatio < 0 || price.QuotaToPreConsume < 0 {
		return 0, errBudgetPrice
	}
	// The whole serialized request bounds the byte-level text tokenizer,
	// including tool definitions and message framing, even with counting off.
	input := max(len(raw), info.GetEstimatePromptTokens())
	output, err := gatewayOutputLimit(doc)
	if err != nil {
		return 0, err
	}
	if _, ok := info.Request.(*dto.SystemOneRequest); ok {
		// Decision models have no max_tokens field. The longest supported
		// context is the danger-zone ceiling in relay/systemone_validate.go.
		ceiling := info.DecisionContextLimit
		if ceiling < 0 {
			return 0, errBudgetPrice
		}
		if ceiling == 0 {
			ceiling = 262000
		}
		input, output = max(input, ceiling), ceiling
	}
	model, err := gatewayModelQuota(info, doc, input, output)
	if err != nil {
		return 0, err
	}
	tools, err := gatewayToolQuota(info, doc)
	if err != nil {
		return 0, err
	}
	return common.QuotaFromFloatStrict(max(float64(price.QuotaToPreConsume), float64(model)+float64(tools)))
}

func gatewayOutputLimit(doc gjson.Result) (int, error) {
	limit, count := 0, 1
	for _, field := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens", "max_tokens_to_sample", "generationConfig.maxOutputTokens", "generation_config.max_output_tokens", "inferenceConfig.maxTokens", "parameters.max_tokens", "n", "best_of", "generationConfig.candidateCount", "generation_config.candidate_count"} {
		value := doc.Get(field)
		if !value.Exists() {
			continue
		}
		// Same max_tokens boundary as relay/helper/valid_request.go, applied
		// again to the actual wire body after channel parameter overrides.
		if value.Type != gjson.Number || value.Num < 1 || value.Num > math.MaxInt32/2 || math.Trunc(value.Num) != value.Num {
			return 0, errBudgetPrice
		}
		number, err := common.QuotaFromFloatStrict(value.Num)
		if err != nil {
			return 0, err
		}
		switch field {
		case "n", "best_of", "generationConfig.candidateCount", "generation_config.candidate_count":
			count = max(count, number)
		default:
			limit = max(limit, number)
		}
	}
	return common.QuotaFromFloatStrict(float64(limit) * float64(count))
}

func gatewayModelQuota(info *relaycommon.RelayInfo, doc gjson.Result, input, output int) (int, error) {
	price := info.PriceData
	group := price.GroupRatioInfo.GroupRatio
	if group == 0 {
		return 0, nil
	}
	if price.UsePrice {
		if price.ModelPrice < 0 {
			return 0, errBudgetPrice
		}
		return common.QuotaFromFloatStrict(math.Ceil(price.ApplyOtherRatiosToFloat(price.ModelPrice * group * common.QuotaPerUnit)))
	}
	snap := info.TieredBillingSnapshot
	if gatewayExternalInput(doc) && !gatewayConstantPrice(snap) {
		return 0, errBudgetPrice
	}
	if snap != nil {
		copy := *snap
		copy.GroupRatio = max(group, snap.GroupRatio)
		return billingexpr.BudgetQuota(&copy, input, output)
	}
	if price.ModelRatio == 0 {
		return 0, nil
	}
	if price.ModelRatio < 0 || price.CompletionRatio < 0 || output == 0 && price.CompletionRatio > 0 {
		return 0, errBudgetPrice
	}
	// Cache reads and writes can overlap. Each reported class is bounded by
	// the full prompt, including the most expensive cache lifetime.
	cacheWrite := max(0, price.CacheCreationRatio, price.CacheCreation5mRatio, price.CacheCreation1hRatio, price.CacheCreation12hRatio)
	prompt := float64(input) * (1 + max(0, price.CacheRatio) + cacheWrite)
	completion := float64(output) * price.CompletionRatio
	total := price.ApplyOtherRatiosToFloat((prompt + completion) * price.ModelRatio * group)
	return common.QuotaFromFloatStrict(max(1, math.Ceil(total)))
}

func gatewayConstantPrice(snap *billingexpr.BillingSnapshot) bool {
	if snap == nil || !billingexpr.UsesFixedPricingByHash(snap.ExprString, snap.ExprHash) {
		return false
	}
	// A fixed leaf alone says nothing about the other branches. Only a
	// literal tier with no usage, time or request dependencies is exempt.
	used := billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash)
	return len(used) == 2 && used["tier"] && used["fixed"]
}

func gatewayExternalInput(value gjson.Result) bool {
	if !value.IsObject() && !value.IsArray() {
		return false
	}
	found := false
	value.ForEach(func(key, child gjson.Result) bool {
		switch key.String() {
		case "previous_response_id", "conversation", "cachedContent", "cached_content", "file_id", "file_data", "fileData", "inline_data", "inlineData", "image_url", "input_audio", "audio_url", "video_url", "assets":
			found = child.Type != gjson.Null
		case "type":
			switch child.String() {
			case "image", "audio", "video", "document", "input_image", "input_file", "input_audio", "item_reference":
				found = true
			}
		default:
			found = gatewayExternalInput(child)
		}
		return !found
	})
	return found
}

func gatewayToolQuota(info *relaycommon.RelayInfo, doc gjson.Result) (int, error) {
	names := map[string]bool{}
	if usage := info.ResponsesUsageInfo; usage != nil {
		for name := range usage.BuiltInTools {
			names[name] = true
		}
	}
	for _, field := range []string{"tools", "functions", "toolConfig.tools"} {
		doc.Get(field).ForEach(func(_, tool gjson.Result) bool {
			gatewayToolNames(names, tool, info)
			return true
		})
	}
	if doc.Get("web_search_options").Exists() || doc.Get("enable_search").Bool() {
		names[dto.BuildInToolWebSearchPreview] = true
		names[dto.BuildInToolWebSearch] = true
	}
	model := info.GetBillingModelName()
	var amount float64
	for name := range names {
		count := relaycommon.MaxBillableToolCallCount
		if name == dto.BuildInToolImageGeneration {
			count = dto.MaxImageN
		}
		if info.RelayFormat == types.RelayFormatOpenAIAlphaSearch {
			count = 1
		}
		amount += operation_setting.GetToolPriceForModel(name, model) * float64(count)
	}
	if info.RelayMode != relayconstant.RelayModeResponses && strings.HasSuffix(model, "search-preview") {
		amount += operation_setting.GetToolPriceForModel(dto.BuildInToolWebSearchPreview, model)
	}
	return common.QuotaFromFloatStrict(math.Ceil(amount / 1000 * common.QuotaPerUnit * info.PriceData.GroupRatioInfo.GroupRatio))
}

func gatewayToolNames(names map[string]bool, tool gjson.Result, info *relaycommon.RelayInfo) {
	kind := tool.Get("type").String()
	for _, field := range []string{"name", "function.name", "type"} {
		if name := tool.Get(field).String(); name != "" {
			names[name] = true
		}
	}
	for _, field := range []string{"functionDeclarations", "function_declarations"} {
		tool.Get(field).ForEach(func(_, item gjson.Result) bool {
			names[item.Get("name").String()] = true
			return true
		})
	}
	switch {
	case strings.HasPrefix(kind, "web_search"):
		names[dto.BuildInToolWebSearch] = true
		names[dto.BuildInToolWebSearchPreview] = true
		names[info.WebSearchBillingKey] = true
	case strings.HasPrefix(kind, "web_fetch"):
		names["web_fetch"] = true
		names[info.WebFetchBillingKey] = true
	case tool.Get("googleSearch").Exists() || tool.Get("google_search").Exists():
		names["google_search"] = true
		names[relaycommon.GoogleSearchGroundedPromptTool] = true
	case kind == "x_search":
		names["x_search_posts"] = true
		names["x_search_profiles"] = true
	}
}
