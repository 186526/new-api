package service

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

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
