package service

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

// ServerSearchQuota accumulates independently priced model rounds and tool calls.
// Only Post settles the enclosing request or writes its consume log.
type ServerSearchQuota struct {
	rounds []textCharge
	tools  []serverToolCharge
}

type serverToolCharge struct {
	Model   string `json:"model"`
	Channel int    `json:"channel_id"`
	Quota   int    `json:"quota"`
}

func (q *ServerSearchQuota) AddRound(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) error {
	charge := priceTextCharge(ctx, info, usage)
	if info.TieredBillingSnapshot != nil && !charge.tieredApplied || charge.tieredApplied && charge.tieredResult == nil {
		return errors.New("server search: model round pricing failed")
	}
	q.rounds = append(q.rounds, charge)
	return nil
}

func (q *ServerSearchQuota) AddTool(info *relaycommon.RelayInfo, quota, channelID int) {
	q.tools = append(q.tools, serverToolCharge{Model: info.GetBillingModelName(), Channel: channelID, Quota: quota})
}

func (q *ServerSearchQuota) ReservationTarget(chatEstimate, toolEstimate int) (int, error) {
	var modelUsed float64
	for _, round := range q.rounds {
		modelUsed += float64(round.summary.Quota)
	}
	target := max(modelUsed, float64(chatEstimate)) + float64(toolEstimate)
	for _, tool := range q.tools {
		target += float64(tool.Quota)
	}
	return common.QuotaFromFloatStrict(target)
}

func (q *ServerSearchQuota) Post(ctx *gin.Context, info *relaycommon.RelayInfo) {
	charge := q.rounds[len(q.rounds)-1]
	accumulated := &charge.summary
	for _, round := range q.rounds[:len(q.rounds)-1] {
		prior := round.summary
		accumulated.PromptTokens = boundedSearchSum(accumulated.PromptTokens, prior.PromptTokens)
		accumulated.CompletionTokens = boundedSearchSum(accumulated.CompletionTokens, prior.CompletionTokens)
		accumulated.TotalTokens = boundedSearchSum(accumulated.TotalTokens, prior.TotalTokens)
		accumulated.CacheTokens = boundedSearchSum(accumulated.CacheTokens, prior.CacheTokens)
		accumulated.CacheCreationTokens = boundedSearchSum(accumulated.CacheCreationTokens, prior.CacheCreationTokens)
		accumulated.CacheCreationTokens5m = boundedSearchSum(accumulated.CacheCreationTokens5m, prior.CacheCreationTokens5m)
		accumulated.CacheCreationTokens1h = boundedSearchSum(accumulated.CacheCreationTokens1h, prior.CacheCreationTokens1h)
		accumulated.CacheCreationTokens12h = boundedSearchSum(accumulated.CacheCreationTokens12h, prior.CacheCreationTokens12h)
		accumulated.ImageTokens = boundedSearchSum(accumulated.ImageTokens, prior.ImageTokens)
		accumulated.AudioTokens = boundedSearchSum(accumulated.AudioTokens, prior.AudioTokens)
		accumulated.FixedPriceBilling = accumulated.FixedPriceBilling || prior.FixedPriceBilling
		accumulated.ToolSurchargeItems = append(accumulated.ToolSurchargeItems, prior.ToolSurchargeItems...)
		accumulated.ToolCallSurchargeQuota = accumulated.ToolCallSurchargeQuota.Add(prior.ToolCallSurchargeQuota)
		accumulated.Quota = addSearchQuota(info, accumulated.Quota, prior.Quota)
	}
	accumulated.ToolSurchargeItems = mergeToolSurchargeItems(accumulated.ToolSurchargeItems)
	for _, tool := range q.tools {
		accumulated.Quota = addSearchQuota(info, accumulated.Quota, tool.Quota)
	}
	postTextCharge(ctx, info, charge, nil, q)
	info.PerformanceOutputTokens = int64(q.rounds[len(q.rounds)-1].summary.CompletionTokens)
}

func (q *ServerSearchQuota) updateChannelQuotas(chatChannelID int) {
	if chatChannelID > 0 {
		var quota int
		for _, round := range q.rounds {
			quota = boundedSearchSum(quota, round.summary.Quota)
		}
		if quota > 0 {
			model.UpdateChannelUsedQuota(chatChannelID, quota)
		}
	}
	for _, tool := range q.tools {
		if tool.Channel > 0 && tool.Quota > 0 {
			model.UpdateChannelUsedQuota(tool.Channel, tool.Quota)
		}
	}
}

func (q *ServerSearchQuota) appendLog(other *model.LogOther) {
	other.SetPublic("server_tool_charges", q.tools)
	type modelRound struct {
		Quota int    `json:"quota"`
		Tier  string `json:"tier,omitempty"`
	}
	rounds := make([]modelRound, 0, len(q.rounds))
	for _, charge := range q.rounds {
		round := modelRound{Quota: charge.summary.Quota}
		if charge.tieredResult != nil {
			round.Tier = charge.tieredResult.MatchedTier
		}
		rounds = append(rounds, round)
	}
	other.SetPublic("server_search_rounds", rounds)
}

func addSearchQuota(info *relaycommon.RelayInfo, left, right int) int {
	quota, clamp := common.QuotaFromFloatChecked(float64(max(left, 0)) + float64(max(right, 0)))
	noteQuotaClamp(info, clamp)
	return quota
}

func boundedSearchSum(left, right int) int {
	return min(max(left, 0), common.MaxQuota) + min(max(right, 0), common.MaxQuota-min(max(left, 0), common.MaxQuota))
}

// PriceServerTool prices a successful non-empty tool result using the tool
// model's rate, without settling or falling back to the chat precharge.
func PriceServerTool(ctx *gin.Context, info *relaycommon.RelayInfo) (int, error) {
	if info.TieredBillingSnapshot == nil && info.PriceData.UsePrice {
		return info.PriceData.QuotaToPreConsume, nil
	}
	charge := priceTextCharge(ctx, info, &dto.Usage{})
	if charge.tieredApplied && charge.tieredResult == nil {
		return 0, errors.New("server search: tool pricing failed")
	}
	return charge.summary.Quota, nil
}
