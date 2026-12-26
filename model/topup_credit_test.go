package model

import (
	"math"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRechargeCreemAndManualCompletionCreditSameQuota(t *testing.T) {
	truncateTables(t)

	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	user := insertUserForPaymentGuardTest(t, 602, 0)
	for _, tradeNo := range []string{"CREEMCALLBACK", "CREEMMANUAL"} {
		topUp := &TopUp{
			UserId:          user.Id,
			Amount:          500000,
			Money:           9.99,
			TradeNo:         tradeNo,
			PaymentMethod:   PaymentMethodCreem,
			PaymentProvider: PaymentProviderCreem,
			CreateTime:      common.GetTimestamp(),
			Status:          common.TopUpStatusPending,
		}
		require.NoError(t, topUp.Insert())
	}

	require.NoError(t, RechargeCreem("CREEMCALLBACK", "", "", "127.0.0.1"))
	assert.Equal(t, 500000, getUserQuotaForPaymentGuardTest(t, user.Id))

	require.NoError(t, ManualCompleteTopUp("CREEMMANUAL", "127.0.0.1"))
	assert.Equal(t, 1000000, getUserQuotaForPaymentGuardTest(t, user.Id))
}

// Manual completion must credit the same quota as the provider callback for
// each order shape, including orders created before PaymentProvider existed.
func TestManualCompleteTopUpCreditsProviderQuota(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	const quotaPerUnit = 500000.0
	testCases := []struct {
		name            string
		tradeNo         string
		paymentProvider string
		paymentMethod   string
		amount          int64
		money           float64
		quotaPerUnit    float64
		wantQuota       int
		wantErr         error
	}{
		{name: "creem amount is raw quota", tradeNo: "ref_creem", paymentProvider: PaymentProviderCreem, paymentMethod: PaymentMethodCreem, amount: 500000, money: 9.99, quotaPerUnit: quotaPerUnit, wantQuota: 500000},
		{name: "legacy creem amount is raw quota", tradeNo: "ref_legacy_creem", paymentMethod: PaymentMethodCreem, amount: 500000, money: 9.99, quotaPerUnit: quotaPerUnit, wantQuota: 500000},
		{name: "stripe uses money", tradeNo: "ref_stripe", paymentProvider: PaymentProviderStripe, paymentMethod: PaymentMethodStripe, amount: 2, money: 3.5, quotaPerUnit: quotaPerUnit, wantQuota: 1750000},
		{name: "legacy stripe uses money", tradeNo: "ref_legacy_stripe", paymentMethod: PaymentMethodStripe, amount: 2, money: 3.5, quotaPerUnit: quotaPerUnit, wantQuota: 1750000},
		{name: "epay uses amount units", tradeNo: "USR1NOepay", paymentProvider: PaymentProviderEpay, paymentMethod: "alipay", amount: 2, money: 14, quotaPerUnit: quotaPerUnit, wantQuota: 1000000},
		{name: "waffo uses amount units", tradeNo: "WAFFO1", paymentProvider: PaymentProviderWaffo, paymentMethod: PaymentMethodWaffo, amount: 3, money: 3, quotaPerUnit: quotaPerUnit, wantQuota: 1500000},
		{name: "legacy epay with stripe method uses amount units", tradeNo: "USR1NOstripe", paymentMethod: PaymentMethodStripe, amount: 2, money: 14, quotaPerUnit: quotaPerUnit, wantQuota: 1000000},
		{name: "legacy epay with creem method uses amount units", tradeNo: "USR1NOcreem", paymentMethod: PaymentMethodCreem, amount: 2, money: 14, quotaPerUnit: quotaPerUnit, wantQuota: 1000000},
		{name: "ambiguous legacy ref order fails closed", tradeNo: "ref_ambiguous", amount: 500000, money: 9.99, quotaPerUnit: quotaPerUnit, wantErr: ErrInvalidTopUpQuota},
		{name: "unknown legacy trade number", tradeNo: "unknown", paymentMethod: PaymentMethodCreem, amount: 500000, quotaPerUnit: quotaPerUnit, wantErr: ErrInvalidTopUpQuota},
		{name: "legacy waffo", tradeNo: "WAFFO-1-2-3", amount: 2, quotaPerUnit: quotaPerUnit, wantQuota: 1000000},
		{name: "legacy pancake", tradeNo: "WAFFO_PANCAKE-1-2-3", amount: 2, quotaPerUnit: quotaPerUnit, wantQuota: 1000000},
		{name: "zero creem quota", tradeNo: "ref_zero", paymentProvider: PaymentProviderCreem, paymentMethod: PaymentMethodCreem, amount: 0, money: 9.99, quotaPerUnit: quotaPerUnit, wantErr: ErrInvalidTopUpQuota},
		{name: "negative epay amount", tradeNo: "USR1NOnegative", paymentProvider: PaymentProviderEpay, paymentMethod: "alipay", amount: -1, money: 7, quotaPerUnit: quotaPerUnit, wantErr: ErrInvalidTopUpQuota},
		{name: "oversized creem quota", tradeNo: "ref_oversized", paymentProvider: PaymentProviderCreem, paymentMethod: PaymentMethodCreem, amount: int64(common.MaxWalletQuota) + 1, money: 9.99, quotaPerUnit: quotaPerUnit, wantErr: ErrInvalidTopUpQuota},
		{name: "negative stripe money with negative quota per unit", tradeNo: "ref_negative", paymentProvider: PaymentProviderStripe, paymentMethod: PaymentMethodStripe, amount: 2, money: -3.5, quotaPerUnit: -quotaPerUnit, wantErr: ErrInvalidTopUpQuota},
		{name: "negative epay amount with negative quota per unit", tradeNo: "USR1NOdoubleneg", paymentProvider: PaymentProviderEpay, paymentMethod: "alipay", amount: -2, money: 14, quotaPerUnit: -quotaPerUnit, wantErr: ErrInvalidTopUpQuota},
		{name: "stripe with NaN quota per unit", tradeNo: "ref_nan_qpu", paymentProvider: PaymentProviderStripe, paymentMethod: PaymentMethodStripe, amount: 2, money: 3.5, quotaPerUnit: math.NaN(), wantErr: ErrInvalidTopUpQuota},
		{name: "epay with infinite quota per unit", tradeNo: "USR1NOinf", paymentProvider: PaymentProviderEpay, paymentMethod: "alipay", amount: 2, money: 14, quotaPerUnit: math.Inf(1), wantErr: ErrInvalidTopUpQuota},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			truncateTables(t)
			common.QuotaPerUnit = tc.quotaPerUnit
			user := insertUserForPaymentGuardTest(t, 601, 5)
			topUp := &TopUp{
				UserId:          user.Id,
				Amount:          tc.amount,
				Money:           tc.money,
				TradeNo:         tc.tradeNo,
				PaymentMethod:   tc.paymentMethod,
				PaymentProvider: tc.paymentProvider,
				CreateTime:      common.GetTimestamp(),
				Status:          common.TopUpStatusPending,
			}
			require.NoError(t, topUp.Insert())

			err := ManualCompleteTopUp(topUp.TradeNo, "127.0.0.1")
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.Equal(t, 5, getUserQuotaForPaymentGuardTest(t, user.Id))
				assert.Equal(t, common.TopUpStatusPending, getTopUpStatusForPaymentGuardTest(t, topUp.TradeNo))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 5+tc.wantQuota, getUserQuotaForPaymentGuardTest(t, user.Id))
			assert.Equal(t, common.TopUpStatusSuccess, getTopUpStatusForPaymentGuardTest(t, topUp.TradeNo))
		})
	}
}

// Non-finite Money cannot round-trip through every database, so it is checked
// on the order value directly. decimal.NewFromFloat panics on these inputs.
func TestTopUpCreditedQuotaRejectsNonFiniteStripeMoney(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	for _, money := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		topUp := &TopUp{TradeNo: "ref_nonfinite", PaymentProvider: PaymentProviderStripe, PaymentMethod: PaymentMethodStripe, Money: money}
		require.NotPanics(t, func() {
			quota, err := topUp.creditedQuota()
			assert.ErrorIs(t, err, ErrInvalidTopUpQuota)
			assert.Zero(t, quota)
		})
	}
}

func TestCreemCreditsOnlyOnceAcrossConcurrentCallbacksAndManualCompletion(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	const tradeNo = "ref_concurrent"
	user := insertUserForPaymentGuardTest(t, 603, 10)
	require.NoError(t, populateUserCache(*user))
	insertTopUpForPaymentGuardTest(t, tradeNo, user.Id, PaymentProviderCreem)
	results := make(chan error, 2)
	go func() { results <- RechargeCreem(tradeNo, "", "", "127.0.0.1") }()
	go func() { results <- ManualCompleteTopUp(tradeNo, "127.0.0.1") }()
	first, second := <-results, <-results
	require.NoError(t, first)
	require.NoError(t, second)
	require.NoError(t, RechargeCreem(tradeNo, "", "", "127.0.0.1"))
	require.NoError(t, ManualCompleteTopUp(tradeNo, "127.0.0.1"))
	assert.Equal(t, 12, getUserQuotaForPaymentGuardTest(t, user.Id))
	cached, err := cacheGetUserBase(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 12, cached.Quota)
	var count int64
	require.NoError(t, LOG_DB.Model(&Log{}).Where("user_id = ? AND type = ?", user.Id, LogTypeTopup).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestCreemWalletLimitRollsBackCredit(t *testing.T) {
	truncateTables(t)
	const tradeNo = "ref_wallet"
	user := insertUserForPaymentGuardTest(t, 604, common.MaxWalletQuota-1)
	insertTopUpForPaymentGuardTest(t, tradeNo, user.Id, PaymentProviderCreem)
	require.ErrorIs(t, ManualCompleteTopUp(tradeNo, "127.0.0.1"), ErrTopUpQuotaLimitExceeded)
	require.Error(t, RechargeCreem(tradeNo, "", "", "127.0.0.1"))
	assert.Equal(t, common.MaxWalletQuota-1, getUserQuotaForPaymentGuardTest(t, user.Id))
	assert.Equal(t, common.TopUpStatusPending, getTopUpStatusForPaymentGuardTest(t, tradeNo))
}

func TestCreemLegacyCallbackRequiresMatchingProvider(t *testing.T) {
	truncateTables(t)
	user := insertUserForPaymentGuardTest(t, 605, 0)
	for _, tradeNo := range []string{"USR605NOlegacy", "ref_legacy"} {
		order := createEpayTestOrder(t, user.Id, tradeNo, "", common.TopUpStatusPending)
		order.PaymentMethod = PaymentMethodCreem
		require.NoError(t, order.Update())
	}
	require.Error(t, RechargeCreem("USR605NOlegacy", "", "", "127.0.0.1"))
	require.NoError(t, RechargeCreem("ref_legacy", "", "", "127.0.0.1"))
	assert.Equal(t, 2, getUserQuotaForPaymentGuardTest(t, user.Id))
}
