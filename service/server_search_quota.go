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
	calls  []ServerToolCall
	// backfilled keeps the text each query a client-owned search tool asked for
	// was answered with, so a retried attempt writes the same search from here
	// instead of running and paying for it again.
	backfilled map[string]string
}

type serverToolCharge struct {
	Model   string `json:"model"`
	Channel int    `json:"channel_id"`
	Quota   int    `json:"quota"`
}

// ServerToolCall is one tool execution a relay request ran in the middle layer:
// what it asked for, where the answer came from and what it cost. Charges say
// how much the request spent on tools in total; these say what that money was
// spent on, which a model-only log line cannot show.
type ServerToolCall struct {
	Tool     string `json:"tool"`
	Contract string `json:"contract"`
	Provider string `json:"provider,omitempty"`
	Outcome  string `json:"outcome"`
	CacheHit bool   `json:"cache_hit"`
	// Channel is the channel that answered the call: the tool channel, or 0
	// when a global credential or the in-process fetcher answered.
	Channel int `json:"channel_id"`
	Quota   int `json:"quota"`
	// Model is the tool model the call was priced under, kept for the same
	// reason serverToolCharge keeps it.
	Model string `json:"model"`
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

// RememberBackfill keeps the text a backfilled client search was answered with,
// keyed by its query.
func (q *ServerSearchQuota) RememberBackfill(query, text string) {
	if q.backfilled == nil {
		q.backfilled = make(map[string]string)
	}
	q.backfilled[query] = text
}

// Backfilled reports the text an earlier attempt of this request wrote for the
// query, and whether it wrote one.
func (q *ServerSearchQuota) Backfilled(query string) (string, bool) {
	text, ok := q.backfilled[query]
	return text, ok
}

// hasCalls reports whether any tool call was recorded in this ledger.
func (q *ServerSearchQuota) hasCalls() bool {
	return len(q.calls) > 0
}

// AddCall records one executed tool call and the quota it was charged. It is
// recorded whether or not the call was billable, because an empty result or an
// unavailable provider is what a caller needs to see when a search answered
// nothing.
func (q *ServerSearchQuota) AddCall(info *relaycommon.RelayInfo, call ServerToolCall) {
	call.Model = info.GetBillingModelName()
	q.calls = append(q.calls, call)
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
	if len(q.calls) > 0 {
		other.SetPublic("server_tool_calls", q.calls)
	}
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

// ToolExecution is the observation of the tools one request ran, in the shape
// the consume log publishes: the contract and cache state of the first call,
// and the outcome of the last one that followed it. A request runs one kind of
// tool per loop today, so that pair describes it; the per-call detail travels
// in server_tool_calls.
func (q *ServerSearchQuota) ToolExecution() *relaycommon.ToolExecutionMeta {
	if len(q.calls) == 0 {
		return nil
	}
	first, last := q.calls[0], q.calls[len(q.calls)-1]
	return &relaycommon.ToolExecutionMeta{
		Contract: first.Contract,
		Provider: first.Provider,
		Outcome:  last.Outcome,
		CacheHit: first.CacheHit,
	}
}
