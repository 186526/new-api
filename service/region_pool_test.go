package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRegionLeaseZeroGrantIsUnavailableDespiteHTTP200(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != regionLeasePath {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = writer.Write([]byte(`{"granted":0}`))
	}))
	defer server.Close()
	t.Setenv("REGION_ADMIN_URL", server.URL)
	t.Setenv("REGION_INTERNAL_TOKEN", "fixture")
	granted, err := requestRegionLease("test", model.RegionSubjectUser, "7")
	require.Zero(t, granted)
	require.ErrorIs(t, err, model.ErrRegionLeaseUnavailable)
}

func TestRegionTopUpChecksLocalThresholdAndCentralHeadroom(t *testing.T) {
	truncate(t)
	t.Setenv("REGION_LEASE_CHUNK_QUOTA", "80")
	server := miniredis.RunT(t)
	previous := common.RDB
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() {
		_ = common.RDB.Close()
		common.RDB = previous
	})
	seedUser(t, 71, 80)
	granted, err := GrantRegionLeaseTopUp("local", model.RegionSubjectUser, "71")
	require.NoError(t, err)
	require.Equal(t, 80, granted)
	for _, region := range []string{"local", "other"} {
		granted, err = GrantRegionLeaseTopUp(region, model.RegionSubjectUser, "71")
		require.NoError(t, err)
		require.Zero(t, granted)
	}
	available, err := model.RegionAvailable("local", model.RegionSubjectUser, "71")
	require.NoError(t, err)
	require.Equal(t, 80, available)
	available, err = model.RegionAvailable("other", model.RegionSubjectUser, "71")
	require.NoError(t, err)
	require.Zero(t, available)
	server.SetError("OOM command not allowed")
	_, err = GrantRegionLeaseTopUp("local", model.RegionSubjectUser, "71")
	require.ErrorContains(t, err, "OOM")
}

// regionEventQueries counts the SELECTs the admin loop issues against
// region_quota_events, which is how a second fold loop becomes visible: each
// loop scans the table once per tick.
func regionEventQueries(t *testing.T, db *gorm.DB) *atomic.Int64 {
	t.Helper()
	const name = "test:count_region_event_queries"
	var count atomic.Int64
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == (model.RegionQuotaEvent{}).TableName() {
			count.Add(1)
		}
	}))
	t.Cleanup(func() { db.Callback().Query().Remove(name) })
	return &count
}

// The admin folds reported spend from one loop. Running a second
// applyRegionEvents loop beside it makes every due row of region_quota_events be
// read and locked twice per cycle without folding anything the first pass
// missed, so one apply interval must reach the table once.
func TestRegionAdminLoopFoldsEventsFromOneLoop(t *testing.T) {
	db := model.DB
	require.NoError(t, db.Exec(`CREATE TABLE IF NOT EXISTS region_quota_events (
		id INTEGER PRIMARY KEY, region TEXT, subject_type TEXT, subject_id TEXT,
		seq INTEGER, delta INTEGER, created_at INTEGER, applied_at INTEGER NOT NULL DEFAULT 0)`).Error)
	t.Cleanup(func() { db.Exec("DELETE FROM region_quota_events") })

	queries := regionEventQueries(t, db)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runRegionAdminLoop(ctx, time.Minute, 400*time.Millisecond)

	// One apply interval measured from the first scan: a second loop would issue
	// its own scan in the same window.
	require.Eventually(t, func() bool { return queries.Load() >= 1 }, 2*time.Second, 10*time.Millisecond,
		"the loop must fold reported events")
	time.Sleep(250 * time.Millisecond)
	cancel()
	require.EqualValues(t, 1, queries.Load(),
		"exactly one fold loop may scan region_quota_events per apply interval")
}
