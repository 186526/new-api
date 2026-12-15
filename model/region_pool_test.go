package model

import (
	"context"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func regionLeaseHash(t *testing.T, region string, subjectType string, subjectID string) map[string]string {
	t.Helper()
	values, err := common.RDB.HGetAll(context.Background(), regionSubjectKey(region, subjectType, subjectID)).Result()
	require.NoError(t, err)
	return values
}

func grantTestLease(t *testing.T, region string, subjectType string, subjectID string, amount int) {
	t.Helper()
	granted, err := GrantRegionLease(region, subjectType, subjectID, amount)
	require.NoError(t, err)
	require.Equal(t, amount, granted)
}

// A refund must hand quota back to the lease. Every upstream failure, cancelled
// request and over-reserve reaches the lease as a negative delta, and before
// the fix only TotalSpent moved: Available never did, so each refund shrank the
// region's spendable quota until ErrRegionLeaseUnavailable refused every
// request in it. The test drives the exported spend and refund wrappers rather
// than the script, so it measures the path production takes.
func TestRegionRefundReturnsQuotaToTheLease(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	useUserCacheMiniRedis(t)
	useRegionLeaseMode(t)

	user := createReserveTestUser(t, 1000)
	grantTestLease(t, common.Region, RegionSubjectUser, strconv.Itoa(user.Id), 100)

	require.NoError(t, DecreaseUserQuota(user.Id, 40, false))
	values := regionLeaseHash(t, common.Region, RegionSubjectUser, strconv.Itoa(user.Id))
	require.Equal(t, "60", values["Available"], "the charge spends the lease")
	require.Equal(t, "40", values["TotalSpent"])

	require.NoError(t, IncreaseUserQuota(user.Id, 40, false))
	values = regionLeaseHash(t, common.Region, RegionSubjectUser, strconv.Itoa(user.Id))
	require.Equal(t, "100", values["Available"], "the refund returns the quota to the lease")
	require.Equal(t, "0", values["TotalSpent"], "and unwinds the net spend it cancels")

	available, err := RegionAvailable(common.Region, RegionSubjectUser, strconv.Itoa(user.Id))
	require.NoError(t, err)
	require.Equal(t, 100, available)
}

// A refund is bounded by what the region actually spent, so a replayed refund
// cannot mint lease. TotalSpent is the region's own record of spend; refunding
// past it would leave a negative counter and the next report would credit the
// central balance for a charge that never happened.
func TestRegionRefundStopsAtWhatTheLeaseSpent(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	useUserCacheMiniRedis(t)
	useRegionLeaseMode(t)

	user := createReserveTestUser(t, 1000)
	grantTestLease(t, common.Region, RegionSubjectUser, strconv.Itoa(user.Id), 50)

	require.NoError(t, DecreaseUserQuota(user.Id, 30, false))
	require.NoError(t, IncreaseUserQuota(user.Id, 30, false))
	require.NoError(t, IncreaseUserQuota(user.Id, 30, false))

	values := regionLeaseHash(t, common.Region, RegionSubjectUser, strconv.Itoa(user.Id))
	require.Equal(t, "50", values["Available"], "the second refund has nothing left to return")
	require.Equal(t, "0", values["TotalSpent"])
}

// Quota the admin clawed back is gone from the lease. A refund after the
// claw-back must not put it back: the region may hold at most what was granted,
// so Available cannot rise above Granted.
func TestRegionRefundCannotExceedTheGrantedLease(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	useUserCacheMiniRedis(t)
	useRegionLeaseMode(t)

	user := createReserveTestUser(t, 1000)
	grantTestLease(t, common.Region, RegionSubjectUser, strconv.Itoa(user.Id), 50)
	require.NoError(t, DecreaseUserQuota(user.Id, 20, false))

	returned, err := revokeRegionLease(common.Region, RegionSubjectUser, strconv.Itoa(user.Id), 1)
	require.NoError(t, err)
	require.EqualValues(t, 50, returned, "the claw-back returns everything reported as unspent")

	require.NoError(t, IncreaseUserQuota(user.Id, 20, false))
	values := regionLeaseHash(t, common.Region, RegionSubjectUser, strconv.Itoa(user.Id))
	require.Equal(t, "0", values["Available"], "a refund cannot resurrect clawed-back quota")
}

// Two relay replicas report from the same region. Each snapshots its own batch
// under its own sequence number before delivering it, so the pending store must
// hold both: one slot per subject let the newer batch overwrite the older one,
// and the overwritten spend could never be reported again because its
// LastReported had already moved past it.
func TestPendingRegionReportsKeepOneBatchPerSequence(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	region := "test"

	first := &RegionReport{Region: region, SubjectType: RegionSubjectUser, SubjectID: "7", Seq: 11, Delta: 15}
	second := &RegionReport{Region: region, SubjectType: RegionSubjectUser, SubjectID: "7", Seq: 12, Delta: 25}
	require.NoError(t, SavePendingRegionReport(first))
	require.NoError(t, SavePendingRegionReport(second))

	pending, err := PendingRegionReports(region)
	require.NoError(t, err)
	require.ElementsMatch(t, []RegionReport{*first, *second}, pending,
		"the second replica's batch must not replace the first one's")
}

// Clearing a delivered batch removes exactly that batch. A replica that clears
// by subject alone deletes whichever batch is there, including a newer one
// another replica wrote while the delivery was in flight.
func TestClearPendingRegionReportRemovesOnlyItsOwnSequence(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	region := "test"

	delivered := &RegionReport{Region: region, SubjectType: RegionSubjectUser, SubjectID: "7", Seq: 11, Delta: 15}
	newer := &RegionReport{Region: region, SubjectType: RegionSubjectUser, SubjectID: "7", Seq: 12, Delta: 25}
	require.NoError(t, SavePendingRegionReport(delivered))
	require.NoError(t, SavePendingRegionReport(newer))

	require.NoError(t, ClearPendingRegionReport(region, RegionSubjectUser, "7", delivered.Seq))

	pending, err := PendingRegionReports(region)
	require.NoError(t, err)
	require.Equal(t, []RegionReport{*newer}, pending,
		"the newer batch survives the older batch's acknowledgement")

	require.NoError(t, ClearPendingRegionReport(region, RegionSubjectUser, "7", newer.Seq))
	pending, err = PendingRegionReports(region)
	require.NoError(t, err)
	require.Empty(t, pending)
}

// A batch written by the previous build sits under the old one-slot field, with
// "<seq>|<delta>" as its value. An upgrade must still deliver it, and clearing
// it must not delete a batch of a different sequence.
func TestPendingRegionReportsReadTheLegacyField(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	region := "test"
	ctx := context.Background()

	require.NoError(t, common.RDB.HSet(ctx, regionPendingKey(region),
		regionMember(RegionSubjectUser, "7"), "3|15").Err())

	pending, err := PendingRegionReports(region)
	require.NoError(t, err)
	require.Equal(t, []RegionReport{{Region: region, SubjectType: RegionSubjectUser, SubjectID: "7", Seq: 3, Delta: 15}}, pending)

	require.NoError(t, ClearPendingRegionReport(region, RegionSubjectUser, "7", 4))
	pending, err = PendingRegionReports(region)
	require.NoError(t, err)
	require.Len(t, pending, 1, "a batch of another sequence must not clear the legacy one")

	require.NoError(t, ClearPendingRegionReport(region, RegionSubjectUser, "7", 3))
	pending, err = PendingRegionReports(region)
	require.NoError(t, err)
	require.Empty(t, pending)
}
