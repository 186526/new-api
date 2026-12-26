package service

import (
	"testing"

	"github.com/QuantumNous/new-api/service/safeguard"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/stretchr/testify/require"
)

func TestGatewayBudgetCompactionSharesParent(t *testing.T) {
	body := []byte(`{"max_tokens":10}`)
	for _, limit := range []int{70, 100} {
		c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: limit})
		info := budgetRelayInfo()
		session := &BillingSession{relayInfo: info, funding: &WalletFunding{}}
		info.Billing = session
		require.Nil(t, GuardGatewayBudgetPayload(c, info, body))
		first := session.budget.amount
		parent := c.Request
		finish := BeginGatewayCompaction(c, info)
		c.Request = parent.WithContext(safeguard.WithNoBilling(parent.Context()))
		require.True(t, isBudgetedCompaction(c, info))
		require.False(t, isBudgetedCompaction(c.Copy(), budgetRelayInfo()))
		refusal := GuardGatewayBudgetPayload(c, info, body)
		c.Request = parent
		finish()
		require.False(t, isBudgetedCompaction(c, info))
		if 2*first > limit {
			require.NotNil(t, refusal)
			continue
		}
		require.Nil(t, refusal)
		require.Equal(t, 2*first, session.budget.amount)
		require.Nil(t, GuardGatewayBudgetPayload(c, info, body))
		require.Equal(t, 2*first, session.budget.amount)
		retryFinished := BeginGatewayCompaction(c, info)
		c.Request = parent.WithContext(safeguard.WithNoBilling(parent.Context()))
		retryRefusal := GuardGatewayBudgetPayload(c, info, body)
		c.Request = parent
		retryFinished()
		require.Nil(t, retryRefusal)
		require.Equal(t, 2*first, session.budget.amount)
		require.NotNil(t, GuardGatewayBudgetPayload(c, info, []byte(`{"max_tokens":25}`)))
	}
}
