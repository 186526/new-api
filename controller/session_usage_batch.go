package controller

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service/batchsettle"
	"github.com/QuantumNous/new-api/setting/batch_settlement_setting"
	"golang.org/x/sync/errgroup"
)

func trackSessionBatch(identity *relaycommon.SessionAttribution, channelID int, batchID string) {
	now := time.Now().Unix()
	batch := model.SessionUsageBatch{
		OperationID: identity.OperationID, RootID: identity.RootID,
		SessionKey: identity.Key, QuotaPerUnit: identity.QuotaPerUnit,
		ChannelID: channelID, BatchID: batchID, CreatedAt: now,
		NextPoll: now + int64(batch_settlement_setting.Get().PollIntervalSeconds),
	}
	// A disconnect after upstream acceptance must not cancel attribution.
	// Retain only the identifiers needed by the idempotent write.
	store := model.NewSessionUsageStore()
	save := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return store.TrackBatch(ctx, batch)
	}
	if err := save(); err != nil {
		model.GoDetachedQuotaWork(func() {
			time.Sleep(50 * time.Millisecond)
			if retryErr := save(); retryErr != nil {
				common.SysError(common.LogText("session usage persistence failed (operation=%s): %v", batch.OperationID, retryErr))
			}
		})
	}
}

// StartSessionBatchUsage runs on admin nodes. Existing submissions must
// finish even if paid settlement has since been turned on.
func StartSessionBatchUsage(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			settings := batch_settlement_setting.Get()
			if err := pollSessionBatches(ctx, time.Now(), settings); err != nil && ctx.Err() == nil {
				common.SysError(common.LogText("session batch polling failed (operation=%s): %v", "list", err))
			}
			timer := time.NewTimer(time.Duration(settings.PollIntervalSeconds) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func pollSessionBatches(ctx context.Context, now time.Time, settings batch_settlement_setting.Setting) error {
	store := model.NewSessionUsageStore()
	listCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	batches, err := store.DueBatches(listCtx, now.Unix())
	cancel()
	if err != nil {
		return err
	}
	var workers errgroup.Group
	workers.SetLimit(4)
	for _, batch := range batches {
		if ctx.Err() != nil {
			break
		}
		workers.Go(func() error {
			if err := pollSessionBatch(ctx, batch, now, settings); err != nil && ctx.Err() == nil && !errors.Is(err, errBatchStillRunning) {
				common.SysError(common.LogText("session batch polling failed (operation=%s): %v", batch.OperationID, err))
			}
			return nil
		})
	}
	return workers.Wait()
}

func pollSessionBatch(ctx context.Context, batch model.SessionUsageBatch, now time.Time, settings batch_settlement_setting.Setting) error {
	interval := time.Duration(settings.PollIntervalSeconds) * time.Second
	ctx, cancel := context.WithTimeout(ctx, min(interval, 30*time.Second))
	defer cancel()
	store := model.NewSessionUsageStore()
	until := max(time.Now().Unix(), now.Unix()) + int64(settings.PollIntervalSeconds)
	claimed, err := store.ClaimBatch(ctx, batch, until)
	if err != nil || !claimed {
		return err
	}
	batch.NextPoll = until
	if now.Unix()-batch.CreatedAt >= int64(settings.MaxTrackSeconds) {
		return store.FinishBatch(ctx, batch, model.SessionCounters{})
	}
	output, err := FetchBatchOutput(ctx, batchsettle.Record{ChannelID: batch.ChannelID, BatchID: batch.BatchID})
	if err != nil {
		return err
	}
	defer output.Close()
	usage, err := batchsettle.MeasureUsage(ctx, output)
	if err != nil {
		return err
	}
	bounded := func(value int) int64 { return int64(min(value, common.MaxQuota)) }
	return store.FinishBatch(ctx, batch, model.SessionCounters{
		InputTokens: bounded(usage.InputTokens()), OutputTokens: bounded(usage.CompletionTokens),
		CacheReadTokens: bounded(usage.CacheReadTokens), CacheWriteTokens: bounded(usage.CacheWriteTokens),
	})
}
