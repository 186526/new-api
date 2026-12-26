package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service/batchsettle"
	"github.com/QuantumNous/new-api/types"
)

func sessionTokens(input, output, read, write int) types.SessionUsage {
	bounded := func(value int) int64 { return int64(min(max(value, 0), common.MaxQuota)) }
	return types.SessionUsage{
		InputTokens: bounded(input), OutputTokens: bounded(output),
		CacheReadTokens: bounded(read), CacheWriteTokens: bounded(write),
	}
}

func sessionTextTokens(info *relaycommon.RelayInfo, charge textCharge) types.SessionUsage {
	summary := charge.summary
	tokens := sessionTokens(summary.PromptTokens, summary.CompletionTokens, summary.CacheTokens, cacheWriteTokensTotal(summary))
	// Native Claude usage excludes cache reads and writes from input_tokens.
	if summary.IsClaudeUsageSemantic || isLegacyClaudeDerivedOpenAIUsage(info, charge.billingUsage) {
		tokens.InputTokens += tokens.CacheReadTokens + tokens.CacheWriteTokens
	}
	return tokens
}

type sessionSettlement struct {
	identity *relaycommon.SessionAttribution
	quota    int64
	tokens   types.SessionUsage
}

func settledSession(info *relaycommon.RelayInfo, actual int) sessionSettlement {
	if info == nil || info.SessionAttribution == nil {
		return sessionSettlement{}
	}
	return sessionSettlement{identity: info.SessionAttribution, quota: int64(actual), tokens: info.SessionTokens}
}

func (settlement sessionSettlement) record(action string) {
	identity := settlement.identity
	if identity == nil || identity.Key == "" || identity.OperationID == "" {
		return
	}
	counters := model.SessionCounters{
		Quota: settlement.quota, InputTokens: settlement.tokens.InputTokens, OutputTokens: settlement.tokens.OutputTokens,
		CacheReadTokens: settlement.tokens.CacheReadTokens, CacheWriteTokens: settlement.tokens.CacheWriteTokens,
	}
	counters.SetCost(identity.QuotaPerUnit)
	event := model.SessionUsageEvent{
		OperationID: identity.OperationID + ":" + action, SessionKey: identity.Key, SessionCounters: counters,
	}
	store := model.NewSessionUsageStore()
	rootID := identity.RootID
	save := func() error {
		// The money is already committed even when the client disconnected.
		ctx, cancel := context.WithTimeout(context.Background(), sessionStoreTimeout)
		defer cancel()
		return store.Record(ctx, event, rootID)
	}
	if err := save(); err != nil {
		receipt := pendingReceipt{event: event, rootID: rootID}
		if !delayedUsage.keep(receipt) {
			common.SysError(common.LogText("session usage retry buffer is full (operation=%s)", event.OperationID))
		}
		// Only replay the immutable usage receipt, never the funding operation.
		model.GoDetachedQuotaWork(func() {
			time.Sleep(50 * time.Millisecond)
			if retryErr := save(); retryErr != nil {
				common.SysError(common.LogText("session usage persistence failed (operation=%s): %v", event.OperationID, retryErr))
				return
			}
			delayedUsage.forget(receipt)
		})
	}
}

// RecordTerminalSessionUsage runs only after a terminal state was persisted.
// Transferred wallet reservations settle here. Other tasks already recorded
// their money on submission and post only new usage and funding differences.
func RecordTerminalSessionUsage(task *model.Task, result *relaycommon.TaskInfo) {
	if task.PrivateData.Session == nil {
		return
	}
	receipt := sessionSettlement{identity: task.PrivateData.Session}
	if result != nil && !usesTaskCredits(task, result) {
		output := max(result.CompletionTokens, 0)
		receipt.tokens = sessionTokens(max(result.TotalTokens, output)-output, output, 0, 0)
	}
	if task.PrivateData.WalletDebit != nil {
		if task.Status != model.TaskStatusSuccess {
			return
		}
		receipt.quota = int64(task.Quota)
		receipt.record("settle")
		return
	}
	if receipt.tokens.InputTokens != 0 || receipt.tokens.OutputTokens != 0 {
		receipt.record("task_tokens")
	}
}

// RecordBatchSessionUsage records one submission after its output is priced.
func RecordBatchSessionUsage(record batchsettle.Record, result batchsettle.SettlementResult) {
	if result.Unbilled {
		return
	}
	sessionSettlement{
		identity: record.Session, quota: int64(result.Charged),
		tokens: sessionTokens(result.InputTokens(), result.CompletionTokens, result.CacheReadTokens, result.CacheWriteTokens),
	}.record("batch")
}

// Some video plugins put billable credits in the legacy completion fields.
func usesTaskCredits(task *model.Task, result *relaycommon.TaskInfo) bool {
	if _, credits := result.UsageFacts["upstreamUnits"]; credits {
		return true
	}
	provenance := task.PrivateData.Execution
	_, units := result.UsageFacts["units"]
	return units && provenance != nil && provenance.TaskPlugin != nil && provenance.TaskPlugin.Key == "kling"
}
