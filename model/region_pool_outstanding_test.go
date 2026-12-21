package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// The total a grant checks against the wallet has to equal what is leased out.
// It used to be a counter only grants raised: a reported batch moved Reported
// and the wallet, so every reported spend narrowed the free room twice. Once
// reported spend passed the wallet the room stayed negative, the admin refused
// every top-up, and a user whose wallet still held quota was refused for lack
// of quota until someone edited Redis by hand.
func TestReportedSpendNarrowsTheRoomOnce(t *testing.T) {
	openRegionBatchFixture(t)
	_, err := GrantRegionLease("test", RegionSubjectUser, "1", 60)
	require.NoError(t, err)
	require.NoError(t, spendRegionLease(RegionSubjectUser, "1", 40))
	require.NoError(t, ReportRegionBatch("test", RegionSubjectUser, "1", 1, 40))
	applied, err := ApplyRegionEvents(10)
	require.NoError(t, err)
	require.Equal(t, 1, applied)

	// The wallet went 100 → 60, and 20 of the 60 granted is still unspent, so 40
	// is free. A counter that only grants raised read 60 and refused this grant.
	granted, err := GrantRegionLease("test", RegionSubjectUser, "1", 30)
	require.NoError(t, err)
	require.Equal(t, 30, granted)

	held, err := common.RDB.HGet(context.Background(), poolOutstandingKey(RegionSubjectUser, "1"), "Total").Int()
	require.NoError(t, err)
	require.Equal(t, 50, held, "20 left on the old chunk plus the 30 just granted")
}

// A total a previous build inflated is repaired by the next grant instead of
// blocking it forever.
func TestGrantRepairsAnInflatedOutstandingTotal(t *testing.T) {
	openRegionBatchFixture(t)
	_, err := GrantRegionLease("test", RegionSubjectUser, "1", 60)
	require.NoError(t, err)
	require.NoError(t, common.RDB.HSet(context.Background(),
		poolOutstandingKey(RegionSubjectUser, "1"), "Total", 400).Err())

	granted, err := GrantRegionLease("test", RegionSubjectUser, "1", 30)
	require.NoError(t, err)
	require.Equal(t, 30, granted, "the room is read from the lease, so an inflated total no longer blocks it")

	held, err := common.RDB.HGet(context.Background(), poolOutstandingKey(RegionSubjectUser, "1"), "Total").Int()
	require.NoError(t, err)
	require.Equal(t, 90, held)
}
