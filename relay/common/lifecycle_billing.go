package common

import "github.com/186526/new-api/pkg/billingexpr"

// RequestPolicyFrozen protects a pre-charge whose price reads the exact
// inbound parameters. Token-only prices settle against observed usage.
func (info *RelayInfo) RequestPolicyFrozen() bool {
	snapshot := info.TieredBillingSnapshot
	if snapshot == nil {
		return false
	}
	variables := billingexpr.UsedVarsByHash(snapshot.ExprString, snapshot.ExprHash)
	return variables == nil || variables["param"]
}
