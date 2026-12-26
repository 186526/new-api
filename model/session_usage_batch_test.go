package model

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSessionBatchClaimAndRecovery(t *testing.T) {
	db := setupQuotaReviewSQLite(t)
	require.NoError(t, db.AutoMigrate(&SessionUsageBatch{}, &SessionUsageEvent{}, &SessionUsageSummary{}))
	ctx := t.Context()
	store := NewSessionUsageStore()
	batch := SessionUsageBatch{
		OperationID: "operation", SessionKey: "session", RootID: "request",
		BatchID: "batch-4-job", ChannelID: 4, NextPoll: 10,
	}
	require.NoError(t, store.TrackBatch(ctx, batch))
	verifyExclusiveSessionBatchClaim(t, store, batch)
	require.NoError(t, store.TrackBatch(ctx, batch))
	rows, err := store.DueBatches(ctx, 19)
	require.NoError(t, err)
	require.Empty(t, rows)
	rows, err = store.DueBatches(ctx, 20)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	claimed, err := store.ClaimBatch(ctx, rows[0], 30)
	require.NoError(t, err)
	require.True(t, claimed)
	// Simulate a crash after usage is published and before tracking is removed.
	counts := SessionCounters{InputTokens: 21, OutputTokens: 8}
	require.NoError(t, store.Record(ctx, SessionUsageEvent{
		OperationID: batch.OperationID + ":batch", SessionKey: batch.SessionKey, SessionCounters: counts,
	}, batch.RootID))
	batch.NextPoll = 30
	require.NoError(t, store.FinishBatch(ctx, batch, counts))
	totals, err := store.Read(ctx, batch.SessionKey)
	require.NoError(t, err)
	require.EqualValues(t, 1, totals.Requests)
	require.EqualValues(t, 21, totals.InputTokens)
	require.EqualValues(t, 8, totals.OutputTokens)
	rows, err = store.DueBatches(ctx, 45)
	require.NoError(t, err)
	require.Empty(t, rows)
}

func verifyExclusiveSessionBatchClaim(t *testing.T, store SessionUsageStore, batch SessionUsageBatch) {
	t.Helper()
	ctx := t.Context()
	var won atomic.Int64
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			claimed, err := store.ClaimBatch(ctx, batch, 20)
			if err != nil {
				t.Error(err)
			}
			if claimed {
				won.Add(1)
			}
		})
	}
	group.Wait()
	require.EqualValues(t, 1, won.Load())
}
