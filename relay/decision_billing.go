package relay

import (
	"errors"
	"slices"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/billingexpr"
	relaycommon "github.com/186526/new-api/relay/common"
	media "github.com/186526/new-api/relay/decision"
	"github.com/186526/new-api/relay/helper"
	kit "github.com/186526/new-api/relaykit/decision"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/setting/operation_setting"
	"github.com/186526/new-api/setting/websearch_setting"
	"github.com/186526/new-api/tokenkit"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func (run *decisionRun) priceName() string {
	actual := run.info.UpstreamModelName
	member := run.ctx.GetString("decision_model")
	if run.input.Model != member {
		for _, aliasPrice := range []string{"decisions/" + run.input.Model, run.input.Model} {
			if helper.HasPriceOrRatioEntry(aliasPrice) {
				return aliasPrice
			}
		}
	}
	if price := decisionModelPrice(actual); price != "" || member == actual || !run.info.IsModelMapped {
		return price
	}
	// Private deployments can share a model prefix with public models. Only
	// fall back to the member price when the group does not expose the target.
	routes, err := model.EnabledChannelRouteAbilities(run.info.UsingGroup, []string{actual}, common.MemoryCacheEnabled)
	if err != nil || len(routes) != 0 {
		return ""
	}
	return decisionModelPrice(member)
}

func decisionModelPrice(modelName string) string {
	for _, name := range []string{"decisions/" + modelName, modelName} {
		if helper.HasPriceOrRatioEntry(name) {
			return name
		}
	}
	return ""
}

func (run *decisionRun) reserve(caps kit.DecisionCapabilities, payload *media.Payload, log gin.H) *types.NewAPIError {
	info := run.info
	info.Request = &dto.SystemOneRequest{Model: info.UpstreamModelName, RawBody: payload.JSON}
	info.BillingRequestInput = &billingexpr.RequestInput{Body: payload.JSON, Headers: info.RequestHeaders}
	info.TieredBillingSnapshot = nil
	info.DecisionContextLimit = caps.Context
	switch {
	case caps.Provider == "typesafe":
		info.DecisionContextLimit = common.LowerDecisionLimit(caps.Context, systemOneLongContextBudget)
	case caps.Provider == "cloudflare" && strings.Contains(caps.Model, "clef"):
		info.DecisionContextLimit = common.LowerDecisionLimit(caps.Context, 65536)
	case strings.HasPrefix(caps.Model, "gpt-6-luna"):
		info.DecisionContextLimit = common.LowerDecisionLimit(caps.Context, 1048576)
	}
	if info.DecisionContextLimit == 0 {
		info.DecisionContextLimit = -1
	}
	if caps.Provider == "cloudflare" && strings.Contains(caps.Model, "clef") {
		// State may be silently truncated. Count the serialized text conservatively
		// even when normal token estimation has been disabled.
		if len(payload.JSON)+1024*len(gjson.GetBytes(payload.JSON, "images").Array()) > info.DecisionContextLimit {
			return decisionError(422, errors.New("decision context limit exceeded"))
		}
	} else if caps.Context > 0 && tokenkit.Count(caps.Model, string(payload.JSON)) > caps.Context {
		return decisionError(422, errors.New("decision context limit exceeded"))
	}
	info.ResponsesUsageInfo = nil
	if run.noBilling {
		return nil
	}
	info.BillingModelName = run.priceName()
	if info.BillingModelName == "" {
		return decisionError(400, errors.New("decision model price unavailable"))
	}
	if caps.Provider == "perplexity" && gjson.GetBytes(payload.JSON, "mode").String() == "web_grounding" {
		if failure := run.authorizeGrounding(); failure != nil {
			return failure
		}
	}
	log["billing_model"] = info.BillingModelName
	if refusal := PrepareRequestBilling(run.ctx, info); refusal != nil {
		return refusal
	}
	if info.DecisionContextLimit > 0 && info.GetEstimatePromptTokens() > info.DecisionContextLimit {
		return decisionError(422, errors.New("decision context limit exceeded"))
	}
	return nil
}

func (run *decisionRun) settle(usage *kit.DecisionUsage, log gin.H) {
	if run.noBilling || run.settled {
		return
	}
	run.settled = true
	if usage == nil && run.info.GetEstimatePromptTokens() == 0 {
		run.info.SetEstimatePromptTokens(tokenkit.Estimate(run.info.UpstreamModelName, string(run.info.BillingRequestInput.Body)))
	}
	var charge *dto.Usage
	log["usage_source"] = "estimated"
	if usage != nil && usage.Input+usage.Output > 0 {
		log["usage_source"] = "upstream"
		charge = &dto.Usage{PromptTokens: usage.Input, CompletionTokens: usage.Output, TotalTokens: usage.Input + usage.Output,
			PromptTokensDetails:    dto.InputTokenDetails{CachedTokens: usage.Cached, CacheWriteTokens: usage.CacheWrite, ImageTokens: usage.Image, AudioTokens: usage.Audio},
			CompletionTokenDetails: dto.OutputTokenDetails{ReasoningTokens: usage.Reasoning}}
	}
	if charge != nil && usage.CacheWrite12h > 0 {
		charge.PromptTokensDetails.CacheWriteTokensDetails = &dto.CacheWriteTokenDetails{TTL30mTokens: usage.CacheWrite - usage.CacheWrite12h, TTL12hTokens: usage.CacheWrite12h}
	}
	if run.info.ResponsesUsageInfo != nil && usage != nil {
		tools := run.info.ResponsesUsageInfo.BuiltInTools
		tools["search_web"].CallCount = usage.Searches
		tools["fetch_url"].CallCount = usage.Fetches
	}
	service.PostTextConsumeQuota(run.ctx, run.info, charge, nil)
}

func (run *decisionRun) decode(converted *kit.Conversion, raw []byte, log gin.H) ([]byte, bool, *types.NewAPIError) {
	if converted.Target.Provider == "cloudflare" {
		if result := gjson.GetBytes(raw, "result"); result.IsObject() {
			raw = []byte(result.Raw)
		}
	}
	usage, err := kit.ParseUsage(converted.Target.Protocol, raw)
	if err == nil && run.ctx.GetBool("decision_internal_systemone") && converted.Target.Protocol == kit.SystemOne && gjson.GetBytes(raw, "answers").IsObject() {
		run.settle(usage, log)
		return raw, false, nil
	}
	var body []byte
	if err == nil {
		body, err = converted.Restore(raw)
	}
	if err != nil {
		log["error"] = "invalid_decision_response"
		if errors.Is(err, kit.ErrRefusal) {
			log["error"] = "content_refusal"
		}
	}
	if err == nil || usage != nil && usage.Input+usage.Output > 0 {
		run.settle(usage, log)
	}
	if errors.Is(err, kit.ErrRefusal) {
		refusal := decisionError(422, kit.ErrRefusal)
		if run.input.Protocol == kit.SystemOne {
			refusal.Metadata = []byte(`{"detail":{"error_type":"content_refusal","message":"Decision refused"}}`)
		}
		return nil, false, refusal
	}
	if err != nil {
		return nil, false, decisionError(502, errors.New("invalid decision response"))
	}
	return body, false, nil
}

func (run *decisionRun) authorizeGrounding() *types.NewAPIError {
	settings := websearch_setting.Get()
	group := run.info.UsingGroup
	tools := map[string]*relaycommon.BuildInToolInfo{}
	for tool, contract := range map[string]string{"search_web": websearch_setting.ContractToolsSearch, "fetch_url": websearch_setting.ContractToolsFetch} {
		mode := settings.GroupPolicyMode(group, contract)
		permission := constant.ToolsSearchModel
		if contract == websearch_setting.ContractToolsFetch {
			permission = constant.ToolsFetchModel
		}
		if !middleware.DecisionTokenAllows(run.ctx, permission) || mode == websearch_setting.GroupPolicyDisabled ||
			mode == websearch_setting.GroupPolicyOnly && !slices.Contains(settings.PreferredProviders(group, contract), "perplexity") {
			return decisionError(403, errors.New("decision web grounding not authorized"))
		}
		if operation_setting.GetToolPriceForModel(tool, run.info.BillingModelName) <= 0 {
			return decisionError(400, errors.New("missing decision web grounding price"))
		}
		tools[tool] = &relaycommon.BuildInToolInfo{ToolName: tool}
	}
	run.info.ResponsesUsageInfo = &relaycommon.ResponsesUsageInfo{BuiltInTools: tools}
	return nil
}
