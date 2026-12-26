package model

import (
	"fmt"
	"sync"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestSessionUsageConcurrentReplay(t *testing.T) {
	db := setupQuotaReviewSQLite(t)
	require.NoError(t, db.AutoMigrate(&SessionUsageSummary{}, &SessionUsageEvent{}))
	store := NewSessionUsageStore()
	ctx := t.Context()
	const workers = 32
	errors := make(chan error, workers)
	var group sync.WaitGroup
	for worker := range workers {
		group.Go(func() {
			event := SessionUsageEvent{
				SessionKey: "shared", OperationID: fmt.Sprintf("op-%d", worker%16),
				SessionCounters: SessionCounters{
					Quota: 5, CostUSD: decimal.NewFromFloat(0.00001),
					InputTokens: 6, OutputTokens: 3, CacheReadTokens: 2, CacheWriteTokens: 1,
				},
			}
			errors <- store.Record(ctx, event, fmt.Sprintf("root-%d", worker%4))
		})
	}
	group.Wait()
	close(errors)
	for err := range errors {
		require.NoError(t, err)
	}
	counts, err := store.Read(ctx, "shared")
	require.NoError(t, err)
	require.EqualValues(t, 4, counts.Requests)
	require.EqualValues(t, 80, counts.Quota)
	require.EqualValues(t, 96, counts.InputTokens)
	require.EqualValues(t, 48, counts.OutputTokens)
	require.EqualValues(t, 32, counts.CacheReadTokens)
	require.EqualValues(t, 16, counts.CacheWriteTokens)
	require.Equal(t, "0.00016", counts.CostUSD.Round(12).String())
}

func TestSessionUsageRepair(t *testing.T) {
	db := setupQuotaReviewSQLite(t)
	require.NoError(t, db.AutoMigrate(&SessionUsageSummary{}, &SessionUsageEvent{}))
	store := NewSessionUsageStore()
	ctx := t.Context()
	require.NoError(t, store.Reconcile(ctx, "empty"))
	event := SessionUsageEvent{SessionKey: "caller", OperationID: "payment", SessionCounters: SessionCounters{Quota: 90}}
	require.NoError(t, db.Create(&event).Error)
	first, err := store.Read(ctx, "caller")
	require.NoError(t, err)
	require.EqualValues(t, 90, first.Quota)
	require.NoError(t, db.Model(&SessionUsageSummary{}).Where("session_key = ?", "caller").Update("quota", 500).Error)
	require.NoError(t, store.Reconcile(ctx, "caller"))
	event.OperationID, event.Quota = "refund", -90
	require.NoError(t, store.Record(ctx, event, ""))
	counts, err := store.Read(ctx, "caller")
	require.NoError(t, err)
	require.Zero(t, counts.Quota)
	require.Zero(t, counts.Requests)
}
