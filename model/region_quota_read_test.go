package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useRegionLeaseMode turns this process into a relay instance serving one region
// and restores every global it touched. The model package runs no parallel
// tests, so cleanup is the only isolation this needs.
func useRegionLeaseMode(t *testing.T) {
	t.Helper()
	oldRole := common.ServerRole
	oldRegion := common.Region
	oldEnabled := common.RegionLeaseEnabled
	common.ServerRole = common.ServerRoleProxy
	common.Region = "rbx1"
	common.RegionLeaseEnabled = true
	require.True(t, RegionEnabled(), "test must run with region leases on")
	t.Cleanup(func() {
		common.ServerRole = oldRole
		common.Region = oldRegion
		common.RegionLeaseEnabled = oldEnabled
	})
}

func TestBalanceReadIsTheWalletNotTheLease(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	useRegionLeaseMode(t)

	user := createReserveTestUser(t, 1000)

	quota, err := GetUserQuota(user.Id, false)
	require.NoError(t, err)
	assert.Equal(t, 1000, quota, "an ungranted lease must not read as a zero wallet balance")

	assert.Zero(t, common.RDB.Exists(t.Context(),
		fmt.Sprintf("region:%s:user:%d", common.Region, user.Id)).Val(),
		"reading the wallet must not create a lease")
}

func TestSpendStillNeedsTheLease(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	useUserCacheMiniRedis(t)
	useRegionLeaseMode(t)
	t.Cleanup(func() { SetRegionLeaseRequest(nil) })

	user := createReserveTestUser(t, 1000)

	reserved, err := TryReserveUserQuota(user.Id, 10)
	require.NoError(t, err)
	assert.False(t, reserved, "no lease and no admin must still refuse the spend")

	leaseKey := fmt.Sprintf("region:%s:user:%d", common.Region, user.Id)
	SetRegionLeaseRequest(func(subjectType string, subjectID string) error {
		return common.RDB.HIncrBy(t.Context(), leaseKey, "Available", 1000).Err()
	})

	reserved, err = TryReserveUserQuota(user.Id, 10)
	require.NoError(t, err)
	assert.True(t, reserved, "the spend asks for a lease and then draws from it")
	available, err := common.RDB.HGet(t.Context(), leaseKey, "Available").Int()
	require.NoError(t, err)
	assert.Equal(t, 990, available)

	quota, err := GetUserSpendableQuota(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 990, quota, "the spendable read answers the lease remainder")
}
