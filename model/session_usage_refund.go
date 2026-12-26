package model

import (
	"math"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func (counters *SessionCounters) SetCost(quotaPerUnit float64) {
	if quotaPerUnit > 0 && !math.IsInf(quotaPerUnit, 0) {
		counters.CostUSD = decimal.NewFromInt(counters.Quota).DivRound(decimal.NewFromFloat(quotaPerUnit), 12)
	}
}

// The same decision can be executed by the request or by another process
// after restart. Persist the original scope and conversion rate with it.
func refundDecision(session *relaycommon.SessionAttribution) (map[string]any, error) {
	fields := map[string]any{"status": RefundRequested, "requested_at": common.GetTimestamp()}
	if session != nil && session.Key != "" {
		raw, err := common.Marshal(session)
		if err != nil {
			return nil, err
		}
		fields["session_ref"] = string(raw)
	}
	return fields, nil
}

// Commit only the retained funding amount with the ledger update. A token
// adjustment is a second limit on the same spend, never another charge.
func appendRefundUsage(tx *gorm.DB, reference string, retained int) error {
	if reference == "" {
		return nil
	}
	var session relaycommon.SessionAttribution
	if err := common.Unmarshal([]byte(reference), &session); err != nil {
		return err
	}
	event := SessionUsageEvent{SessionKey: session.Key, OperationID: session.OperationID + ":refund"}
	event.Quota = int64(retained)
	event.SetCost(session.QuotaPerUnit)
	return appendSessionUsage(tx, event, session.RootID)
}
