package service

import (
	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service/gatewaybudget"
	"github.com/gin-gonic/gin"
)

const compactionKey = "gateway_compaction_round"

type compactionBudget struct {
	owner           *relaycommon.RelayInfo
	active          bool
	parent, summary int
}

// A summary and the final answer settle in the same billing session. The
// NoBilling marker suppresses just the summary's standalone settlement.
func BeginGatewayCompaction(c *gin.Context, info *relaycommon.RelayInfo) func() {
	if guardedScope(c, info).Limits == (gatewaybudget.Limits{}) {
		return func() {}
	}
	state := &compactionBudget{owner: info, active: true}
	// A channel retry replaces the previous summary. Its reservation already
	// includes the parent, and Extend keeps the larger of the two attempts.
	if previous := compactionFor(c, info); previous != nil {
		state.parent = previous.parent
	} else if session, ok := info.Billing.(*BillingSession); ok {
		session.mu.Lock()
		if session.budget != nil {
			state.parent = session.budget.amount
		}
		session.mu.Unlock()
	}
	c.Set(compactionKey, state)
	return func() { state.active = false }
}

func compactionFor(c *gin.Context, info *relaycommon.RelayInfo) *compactionBudget {
	value, _ := c.Get(compactionKey)
	state, _ := value.(*compactionBudget)
	if state == nil || state.owner != info {
		return nil
	}
	return state
}

func isBudgetedCompaction(c *gin.Context, info *relaycommon.RelayInfo) bool {
	state := compactionFor(c, info)
	return state != nil && state.active
}

func includeCompactionBudget(c *gin.Context, info *relaycommon.RelayInfo, amount int) (int, error) {
	state := compactionFor(c, info)
	if state == nil {
		return amount, nil
	}
	additional := state.summary
	if state.active {
		state.summary = max(state.summary, amount)
		additional = state.parent
	}
	return common.QuotaFromFloatStrict(float64(amount) + float64(additional))
}
