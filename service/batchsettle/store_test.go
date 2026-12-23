package batchsettle

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestStoreRoundTripAndRemove(t *testing.T) {
	server := useMiniRedis(t)
	ctx := context.Background()
	record := testRecord()

	require.NoError(t, Track(ctx, record))
	stored, found, err := Get(ctx, record.BatchID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, record.BatchID, stored.BatchID)
	require.Equal(t, record.PrechargedQuota, stored.PrechargedQuota)
	require.True(t, server.Exists(recordKey(record.BatchID)))
	require.Equal(t, recordTTL, server.TTL(recordKey(record.BatchID)))

	records, err := List(ctx)
	require.NoError(t, err)
	require.Len(t, records, 1)

	require.NoError(t, Remove(ctx, record.BatchID))
	_, found, err = Get(ctx, record.BatchID)
	require.NoError(t, err)
	require.False(t, found)
	records, err = List(ctx)
	require.NoError(t, err)
	require.Empty(t, records)
}

func TestListUsesCreationOrderAndDropsStaleMembers(t *testing.T) {
	server := useMiniRedis(t)
	ctx := context.Background()
	now := time.Now().UTC()
	newer := testRecord()
	newer.BatchID = "batch-7-newer"
	newer.CreatedAt = now
	older := testRecord()
	older.BatchID = "batch-7-older"
	older.CreatedAt = now.Add(-time.Minute)

	require.NoError(t, Track(ctx, newer))
	require.NoError(t, Track(ctx, older))
	records, err := List(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{older.BatchID, newer.BatchID}, []string{records[0].BatchID, records[1].BatchID})

	server.Del(recordKey(older.BatchID))
	records, err = List(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{newer.BatchID}, []string{records[0].BatchID})
}

func TestStoreNoopsWithoutRedis(t *testing.T) {
	previous := common.RDB
	common.RDB = nil
	t.Cleanup(func() { common.RDB = previous })
	ctx := context.Background()

	require.NoError(t, Track(ctx, testRecord()))
	_, found, err := Get(ctx, testRecord().BatchID)
	require.NoError(t, err)
	require.False(t, found)
	records, err := List(ctx)
	require.NoError(t, err)
	require.Empty(t, records)
	require.NoError(t, Remove(ctx, testRecord().BatchID))
}
