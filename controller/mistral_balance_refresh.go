package controller

import (
	appmetrics "github.com/QuantumNous/new-api/pkg/metrics"
	"github.com/QuantumNous/new-api/service"
)

// mistralQuotaWindows lists the allowances the source reported, one window per
// budget. A plan that carries a Vibe and an API side publishes both, each with
// its own plan amount and reset date; a plan whose API side has no allowance
// publishes the Vibe side alone.
func mistralQuotaWindows(quota *service.MistralQuota) []appmetrics.QuotaWindow {
	windows := make([]appmetrics.QuotaWindow, 0, len(quota.Budgets))
	for _, budget := range quota.Budgets {
		windows = append(windows, appmetrics.QuotaWindow{
			Scope:          budget.Scope,
			Window:         "monthly",
			RemainingRatio: clampMistralQuotaRatio(1 - budget.UsagePercentage/100),
			ResetAt:        budget.ResetAt,
		})
	}
	return windows
}

func clampMistralQuotaRatio(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}
