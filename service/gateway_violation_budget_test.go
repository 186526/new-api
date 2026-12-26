package service

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/gatewaybudget"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/require"
)

func TestGatewayBudgetFailedFeeDoesNotSpend(t *testing.T) {
	c := gatewayBudgetFixture(t, gatewaypolicy.Limit{Round: 100})
	settings := model_setting.GetGrokSettings()
	old := *settings
	t.Cleanup(func() { *settings = old })
	settings.ViolationDeductionEnabled = true
	settings.ViolationDeductionAmount = 50 / common.QuotaPerUnit
	info := budgetRelayInfo()
	info.BillingSource = BillingSourceSubscription
	// A missing subscription ID fails before any funding or token change.
	require.False(t, ChargeViolationFeeIfNeeded(c, info, types.NewError(errors.New("test fee"), types.ErrorCodeViolationFeeGrokCSAM)))
	scope := gatewayScope(c, info)
	scope.Request = "remaining"
	_, err := gatewaybudget.New(common.RDB, scope).Reserve(t.Context(), 100)
	require.NoError(t, err)
}
