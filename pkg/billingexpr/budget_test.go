package billingexpr

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBudgetQuotaBoundsAllTiers(t *testing.T) {
	for _, tc := range []struct {
		expr      string
		out, want int
	}{
		{`len < 10 ? tier("short", c * 20) : tier("long", c * 2)`, 50, 1000},
		{`tier("request", fixed(0.01))`, 0, 10000},
		{`tier("standard", p + cc * 3 + cr + c * 2) * (param("priority") == true ? 2 : 1)`, 10, 1640},
		{`tier("standard", ceil(max(p, c) / 3))`, 10, 67},
		{`tier("unbounded", c * 2)`, 0, -1},
		{`tier("unsupported", p / (c + 1))`, 10, -1},
		{`tier("unsupported", p - c)`, 10, -1},
		{`tier("overflow", p * 1e25)`, 10, -1},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			snap := &BillingSnapshot{ExprString: tc.expr, ExprHash: ExprHashString(tc.expr), QuotaPerUnit: 500000, GroupRatio: 2}
			bound, err := BudgetQuota(snap, 100, tc.out)
			if tc.want < 0 {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, bound)
		})
	}
}
