package model

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestSessionUsageRefundRecovery(t *testing.T) {
	db := setupQuotaReviewSQLite(t)
	require.NoError(t, db.AutoMigrate(&QuotaRefundReceipt{}, &SessionUsageEvent{}, &SessionUsageSummary{}, &SubscriptionPlan{}, &UserSubscription{}, &SubscriptionPreConsumeRecord{}, &Token{}, &User{}))
	prepareQuotaProtocolFixture(t, db)
	plan := SubscriptionPlan{QuotaResetPeriod: SubscriptionResetNever}
	require.NoError(t, db.Create(&plan).Error)
	now := GetDBTimestamp()
	sub := UserSubscription{UserId: 42, PlanId: plan.Id, Status: "active", StartTime: now - 1, EndTime: now + 3600, AmountTotal: 100}
	require.NoError(t, db.Create(&sub).Error)
	token := Token{UserId: 42, Key: "refund-usage-fixture", RemainQuota: 20}
	require.NoError(t, db.Create(&token).Error)
	op := SQLSubscriptionDebit{ID: "usage-partial", UserID: 42, TokenID: token.Id}
	_, err := op.Reserve(4, 10)
	require.NoError(t, err)
	require.NoError(t, db.Model(&sub).UpdateColumn("amount_used", 6).Error)
	identity := &relaycommon.SessionAttribution{Key: "scope", RootID: "root", OperationID: "partial", QuotaPerUnit: 10}
	require.NoError(t, op.DecideSessionRefund(identity))
	for range 2 {
		require.NoError(t, RecoverQuotaRefunds(t.Context()))
	}
	totals, err := NewSessionUsageStore().Read(t.Context(), "scope")
	require.NoError(t, err)
	require.EqualValues(t, 1, totals.Requests)
	require.EqualValues(t, 4, totals.Quota)
	require.True(t, decimal.NewFromFloat(0.4).Equal(totals.CostUSD))
	require.NoError(t, db.Create(&User{Id: 42, Username: "wallet-usage", Quota: 50}).Error)
	wallet := SQLQuotaDebit{ID: "usage-wallet", UserID: 42, TokenID: token.Id}
	require.NoError(t, wallet.Reserve(5, true))
	identity.RootID, identity.OperationID = "second", "wallet"
	require.NoError(t, wallet.DecideSessionRefund(identity))
	require.NoError(t, RecoverQuotaRefunds(t.Context()))
	totals, err = NewSessionUsageStore().Read(t.Context(), "scope")
	require.NoError(t, err)
	require.EqualValues(t, 2, totals.Requests)
	require.EqualValues(t, 4, totals.Quota)
}

func TestSessionUsageLegacySubscriptionRefundReplay(t *testing.T) {
	db := setupQuotaReviewSQLite(t)
	require.NoError(t, db.AutoMigrate(&UserSubscription{}, &SubscriptionPreConsumeRecord{}))
	sub := UserSubscription{UserId: 42, AmountUsed: 6, AmountTotal: 100}
	require.NoError(t, db.Create(&sub).Error)
	record := SubscriptionPreConsumeRecord{RequestId: "refund", UserSubscriptionId: sub.Id, PreConsumed: 10}
	require.NoError(t, db.Create(&record).Error)
	for range 2 {
		retained, err := RefundSubscriptionRetained(record.RequestId)
		require.NoError(t, err)
		require.EqualValues(t, 4, retained)
	}
}
