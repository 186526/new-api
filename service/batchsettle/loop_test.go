package batchsettle

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func useStoreRedis(t *testing.T) {
	t.Helper()
	previous := common.RDB
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RDB = client
	t.Cleanup(func() {
		_ = client.Close()
		common.RDB = previous
	})
}

func TestRunOnceSettlesAndRemovesWithoutHTTP(t *testing.T) {
	useStoreRedis(t)
	useRatioPrices(t, "batch-3-model", 1, 2)
	ctx := context.Background()
	record := Record{BatchID: "batch-3-upstream", Group: "default", Model: "batch-3-model", CreatedAt: time.Now(), PrechargedQuota: 5}
	require.NoError(t, Track(ctx, record))
	var recorded []SettlementResult
	fetches := 0
	require.NoError(t, RunOnce(ctx, func(context.Context, Record) (io.ReadCloser, error) {
		fetches++
		return io.NopCloser(strings.NewReader(`{"response":{"status_code":200,"body":{"usage":{"prompt_tokens":1,"completion_tokens":1}}}}`)), nil
	}, func(_ context.Context, _ Record, result SettlementResult) error {
		recorded = append(recorded, result)
		return nil
	}))
	require.NoError(t, RunOnce(ctx, func(context.Context, Record) (io.ReadCloser, error) {
		fetches++
		return nil, nil
	}, func(_ context.Context, _ Record, result SettlementResult) error {
		recorded = append(recorded, result)
		return nil
	}))
	require.Equal(t, 1, fetches)
	require.Len(t, recorded, 1)
	_, found, err := Get(ctx, record.BatchID)
	require.NoError(t, err)
	require.False(t, found)
}

func TestSettleRecordKeepsClaimAfterRecordFailure(t *testing.T) {
	useStoreRedis(t)
	ctx := context.Background()
	record := Record{BatchID: "batch-3-retry", CreatedAt: time.Now(), PrechargedQuota: 5}
	require.NoError(t, Track(ctx, record))

	err := settleRecord(ctx, record, time.Hour, func(context.Context, Record) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("not an output")), nil
	}, func(context.Context, Record, SettlementResult) error {
		return errors.New("log write failed")
	})
	require.Error(t, err)

	_, found, getErr := Get(ctx, record.BatchID)
	require.NoError(t, getErr)
	require.True(t, found)
}

func TestSettleRecordSettlesEachBatchOnce(t *testing.T) {
	useStoreRedis(t)
	useRatioPrices(t, "batch-3-once-model", 1, 1)
	ctx := context.Background()
	record := Record{BatchID: "batch-3-once", Group: "default", Model: "batch-3-once-model", CreatedAt: time.Now(), PrechargedQuota: 5}
	require.NoError(t, Track(ctx, record))
	records := 0
	recordResult := func(context.Context, Record, SettlementResult) error {
		records++
		return nil
	}
	fetch := func(context.Context, Record) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(`{"response":{"status_code":200,"body":{"usage":{"prompt_tokens":1,"completion_tokens":1}}}}`)), nil
	}
	require.NoError(t, settleRecord(ctx, record, time.Hour, fetch, recordResult))
	require.NoError(t, settleRecord(ctx, record, time.Hour, fetch, recordResult))
	require.Equal(t, 1, records, "a batch whose log was written must not be settled by another pass")
}

func TestSettleRecordReleasesTheClaimAfterAFailedPass(t *testing.T) {
	useStoreRedis(t)
	useRatioPrices(t, "batch-3-release-model", 1, 1)
	ctx := context.Background()
	record := Record{BatchID: "batch-3-release", Group: "default", Model: "batch-3-release-model", CreatedAt: time.Now(), PrechargedQuota: 5}
	require.NoError(t, Track(ctx, record))
	failing := func(context.Context, Record, SettlementResult) error { return errors.New("log write failed") }
	fetch := func(context.Context, Record) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(`{"response":{"status_code":200,"body":{"usage":{"prompt_tokens":1,"completion_tokens":1}}}}`)), nil
	}
	require.Error(t, settleRecord(ctx, record, time.Hour, fetch, failing))

	records := 0
	require.NoError(t, settleRecord(ctx, record, time.Hour, fetch, func(context.Context, Record, SettlementResult) error {
		records++
		return nil
	}))
	require.Equal(t, 1, records)
}

func TestSettleRecordMarksATimedOutBatch(t *testing.T) {
	useStoreRedis(t)
	ctx := context.Background()
	record := Record{BatchID: "batch-3-late", CreatedAt: time.Now().Add(-2 * time.Hour), PrechargedQuota: 5, RequestCount: 2}
	require.NoError(t, Track(ctx, record))
	var settled SettlementResult
	require.NoError(t, settleRecord(ctx, record, time.Hour, func(context.Context, Record) (io.ReadCloser, error) {
		t.Fatal("a batch past its tracking window must not be fetched")
		return nil, nil
	}, func(_ context.Context, _ Record, result SettlementResult) error {
		settled = result
		return nil
	}))
	require.True(t, settled.TimedOut)
	require.Equal(t, 5, settled.Charged)
	require.Equal(t, 2, settled.PassCount)
}
