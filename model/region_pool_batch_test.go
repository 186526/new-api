package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func openRegionBatchFixture(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, quota BIGINT NOT NULL, deleted_at DATETIME)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO users (id, quota) VALUES (1, 100)`).Error)
	require.NoError(t, db.AutoMigrate(&RegionQuotaEvent{}))

	previousDB, previousRDB, previousRegion := DB, common.RDB, common.Region
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	DB, common.RDB, common.Region = db, client, "test"
	t.Cleanup(func() {
		_ = client.Close()
		DB, common.RDB, common.Region = previousDB, previousRDB, previousRegion
	})
	return db
}

// A region re-delivers a batch whose acknowledgement it never saw. The second
// delivery must not charge the wallet a second time, and the stored row must
// survive so a third delivery stays a no-op too.
func TestRegionBatchIsChargedOncePerSequence(t *testing.T) {
	db := openRegionBatchFixture(t)
	require.NoError(t, ReportRegionBatch("test", RegionSubjectUser, "1", 1, 6))
	applied, err := ApplyRegionEvents(10)
	require.NoError(t, err)
	require.Equal(t, 1, applied)
	require.EqualValues(t, 94, userQuota(t, db))

	require.NoError(t, ReportRegionBatch("test", RegionSubjectUser, "1", 1, 6))
	applied, err = ApplyRegionEvents(10)
	require.NoError(t, err)
	require.Zero(t, applied)
	require.EqualValues(t, 94, userQuota(t, db))

	var events []RegionQuotaEvent
	require.NoError(t, db.Find(&events).Error)
	require.Len(t, events, 1)
	require.Positive(t, events[0].AppliedAt)

	require.NoError(t, ReportRegionBatch("test", RegionSubjectUser, "1", 2, 4))
	applied, err = ApplyRegionEvents(10)
	require.NoError(t, err)
	require.Equal(t, 1, applied)
	require.EqualValues(t, 90, userQuota(t, db))
}

// A grant into an empty region hash must leave every field the spend and
// report scripts read, or the subject's spend can never be reported. Granted
// mirrors the pool key's cumulative total so a later claw-back cannot read a
// lease larger than it granted.
func TestRegionGrantWritesACompleteLeaseHash(t *testing.T) {
	openRegionBatchFixture(t)
	_, err := GrantRegionLease("test", RegionSubjectUser, "1", 50)
	require.NoError(t, err)
	values, err := common.RDB.HGetAll(context.Background(), regionSubjectKey("test", RegionSubjectUser, "1")).Result()
	require.NoError(t, err)
	require.Equal(t, "50", values["Available"])
	require.Equal(t, "0", values["TotalSpent"])
	require.Equal(t, "0", values["LastReported"])
	require.Equal(t, "50", values["Granted"])
	require.Equal(t, "0", values["Epoch"])

	pool, err := common.RDB.HGetAll(context.Background(), poolRegionKey("test", RegionSubjectUser, "1")).Result()
	require.NoError(t, err)
	require.Equal(t, values["Granted"], pool["Granted"])

	report, err := NextRegionReport("test", RegionSubjectUser, "1")
	require.NoError(t, err)
	require.Nil(t, report)
}

// A second grant keeps the lease's Granted equal to the pool's running total
// instead of leaving it at the first chunk.
func TestRegionGrantTracksTheCumulativePoolTotal(t *testing.T) {
	openRegionBatchFixture(t)
	_, err := GrantRegionLease("test", RegionSubjectUser, "1", 30)
	require.NoError(t, err)
	_, err = GrantRegionLease("test", RegionSubjectUser, "1", 20)
	require.NoError(t, err)

	values, err := common.RDB.HGetAll(context.Background(), regionSubjectKey("test", RegionSubjectUser, "1")).Result()
	require.NoError(t, err)
	require.Equal(t, "50", values["Available"])
	require.Equal(t, "50", values["Granted"])

	pool, err := common.RDB.HGetAll(context.Background(), poolRegionKey("test", RegionSubjectUser, "1")).Result()
	require.NoError(t, err)
	require.Equal(t, "50", pool["Granted"])
}

// A hash left behind by the old grant path carries Available but no
// TotalSpent. Reading the balance must complete it, otherwise the report
// script skips the subject and its spend never reaches the central balance.
func TestRegionLeaseRepairsALegacyPartialHash(t *testing.T) {
	openRegionBatchFixture(t)
	subjectKey := regionSubjectKey("test", RegionSubjectUser, "1")
	require.NoError(t, common.RDB.HSet(context.Background(), subjectKey, "Available", 40).Err())

	available, err := regionLeaseAvailable(RegionSubjectUser, "1")
	require.NoError(t, err)
	require.Equal(t, 40, available)
	require.NoError(t, common.RDB.HIncrBy(context.Background(), subjectKey, "TotalSpent", 5).Err())

	report, err := NextRegionReport("test", RegionSubjectUser, "1")
	require.NoError(t, err)
	require.NotNil(t, report)
	require.EqualValues(t, 5, report.Delta)
}

func userQuota(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var quota int64
	require.NoError(t, db.Raw("SELECT quota FROM users WHERE id = 1").Scan(&quota).Error)
	return quota
}
