package common

import (
	"testing"

	"github.com/186526/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/require"
)

func TestRequestPolicyFrozen(t *testing.T) {
	for _, test := range []struct {
		expression string
		frozen     bool
	}{
		{`tier("base",p+c)`, false},
		{`tier("base",p+c) * (param("reasoning_effort") == "high" ? 2 : 1)`, true},
		{`tier("base",p+c) * (param("messages.#") > 20 ? 2 : 1)`, true},
	} {
		info := RelayInfo{TieredBillingSnapshot: &billingexpr.BillingSnapshot{ExprString: test.expression, ExprHash: billingexpr.ExprHashString(test.expression)}}
		require.Equal(t, test.frozen, info.RequestPolicyFrozen(), test.expression)
	}
}
