package model

import (
	"math"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/shopspring/decimal"
)

// Epay allows custom method names, including "creem" and "stripe". Only
// historical ref_ orders can use the method to disambiguate those providers.
func (topUp *TopUp) creditProvider() string {
	if topUp.PaymentProvider != "" {
		return topUp.PaymentProvider
	}
	switch {
	case strings.HasPrefix(topUp.TradeNo, "ref_"):
		if topUp.PaymentMethod == PaymentMethodCreem || topUp.PaymentMethod == PaymentMethodStripe {
			return topUp.PaymentMethod
		}
	case strings.HasPrefix(topUp.TradeNo, "USR"):
		return PaymentProviderEpay
	case strings.HasPrefix(topUp.TradeNo, "WAFFO-"):
		return PaymentProviderWaffo
	case strings.HasPrefix(topUp.TradeNo, "WAFFO_PANCAKE-"):
		return PaymentProviderWaffoPancake
	}
	return ""
}

// Creem sells raw quota. Stripe stores the charge after group discounts in
// Money, while the other providers store purchased units in Amount.
func (topUp *TopUp) creditedQuota() (int, error) {
	quotaPerUnit := common.QuotaPerUnit
	quotaPerUnitValid := quotaPerUnit > 0 && !math.IsInf(quotaPerUnit, 0)
	var amount decimal.Decimal
	switch topUp.creditProvider() {
	case PaymentProviderCreem:
		if topUp.Amount <= 0 {
			return 0, ErrInvalidTopUpQuota
		}
		amount = decimal.NewFromInt(topUp.Amount)
	case PaymentProviderStripe:
		if !quotaPerUnitValid || !(topUp.Money > 0) || math.IsInf(topUp.Money, 0) {
			return 0, ErrInvalidTopUpQuota
		}
		amount = decimal.NewFromFloat(topUp.Money).Mul(decimal.NewFromFloat(quotaPerUnit))
	case PaymentProviderEpay, PaymentProviderWaffo, PaymentProviderWaffoPancake:
		if !quotaPerUnitValid || topUp.Amount <= 0 {
			return 0, ErrInvalidTopUpQuota
		}
		amount = decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(quotaPerUnit))
	default:
		return 0, ErrInvalidTopUpQuota
	}

	quota, err := common.WalletQuotaFromDecimalStrict(amount)
	if err != nil || quota <= 0 {
		return 0, ErrInvalidTopUpQuota
	}
	return quota, nil
}
