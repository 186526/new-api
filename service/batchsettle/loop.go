package batchsettle

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/batch_settlement_setting"
	"github.com/go-redis/redis/v8"
)

const loopLockKey = "newapi:batch_settle_loop_lock"

var releaseLoopLockScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

// BatchPendingError reports a batch that has not reached a terminal state.
// The caller defines how it learns that state because the package owns no
// upstream HTTP behaviour.
func BatchPendingError(err error) error {
	return &pendingBatchError{err: err}
}

// BatchTerminalWithoutOutput reports a terminal batch with no output file.
// The loop keeps the precharge and writes the settlement callback once.
func BatchTerminalWithoutOutput(err error) error {
	return &terminalBatchFetchError{err: err}
}

// Fetch reads the output for one terminal batch. Returning BatchPendingError
// keeps the record indexed for a later pass. Returning
// BatchTerminalWithoutOutput settles from the reservation. Any other error
// releases the per-record claim for a later retry.
type Fetch func(ctx context.Context, record Record) (io.ReadCloser, error)

// RecordResult persists one settlement and writes its consume log. The
// applied quota is supplied separately so a callback can refund or debit the
// difference from the reservation. The record is removed only after the
// callback succeeds.
type RecordResult func(ctx context.Context, record Record, result SettlementResult) error

// RecordSettlement is the accounting version of RecordResult. applyQuota is
// Charged-PrechargedQuota: negative refunds and positive debits.
type RecordSettlement func(ctx context.Context, record Record, result SettlementResult, applyQuota int) error

// RunLoop rereads the setting on every pass, takes one cross-instance Redis
// lock and settles every indexed batch. RunOnce is exported for tests and
// host-owned scheduling.
func RunLoop(ctx context.Context, fetch Fetch, record RecordResult) error {
	for {
		setting := batch_settlement_setting.Get()
		if setting.SettleEnabled {
			if err := RunOnce(ctx, fetch, record); err != nil && ctx.Err() == nil {
				common.SysError(common.LogText("batch settlement pass failed: %s", err.Error()))
			}
		}
		interval := time.Duration(maxInt(setting.PollIntervalSeconds, 1)) * time.Second
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// Start runs the settlement loop only while Redis and the setting allow it.
// The caller must wire this on the admin role so both sides share one leader.
func Start(ctx context.Context, fetch Fetch, record RecordResult) {
	if common.RDB == nil || !batch_settlement_setting.Get().SettleEnabled {
		return
	}
	go func() {
		_ = RunLoop(ctx, fetch, record)
	}()
}

// RunOnce takes the loop lock and settles every due record once. RunLoop calls
// it each tick.
func RunOnce(ctx context.Context, fetch Fetch, record RecordResult) error {
	if common.RDB == nil {
		return nil
	}
	setting := batch_settlement_setting.Get()
	interval := time.Duration(maxInt(setting.PollIntervalSeconds, 1)) * time.Second
	owner := randomLockOwner()
	acquired, err := common.RDB.SetNX(ctx, loopLockKey, owner, 2*interval).Result()
	if err != nil || !acquired {
		return err
	}
	defer releaseLoopLock(ctx, owner)

	records, err := List(ctx)
	if err != nil {
		return err
	}
	maxTrack := time.Duration(setting.MaxTrackSeconds) * time.Second
	for _, candidate := range records {
		if err := settleRecord(ctx, candidate, maxTrack, fetch, record); err != nil {
			// A non-terminal batch remains indexed for the next pass. Only actual
			// settlement failures need an operator-visible log entry.
			if isPendingBatchError(err) {
				continue
			}
			common.SysError(common.LogText("batch settlement skipped batch %s: %s", candidate.BatchID, err.Error()))
		}
	}
	return nil
}

func settleRecord(ctx context.Context, candidate Record, maxTrack time.Duration, fetch Fetch, record RecordResult) error {
	claimed, err := Claim(ctx, candidate.BatchID)
	if err != nil {
		return err
	}
	if !claimed {
		// Another pass is settling this batch, or already did.
		return nil
	}
	settled := false
	defer func() {
		if !settled {
			Release(ctx, candidate.BatchID)
		}
	}()
	finish := func() error {
		if err := Finish(ctx, candidate.BatchID); err != nil {
			return err
		}
		settled = true
		return nil
	}
	if time.Since(candidate.CreatedAt) >= maxTrack {
		result := SettlementResult{
			Passed:         true,
			Charged:        candidate.PrechargedQuota,
			PassCount:      candidate.RequestCount,
			TimedOut:       true,
			TrackedSeconds: int(time.Since(candidate.CreatedAt).Seconds()),
		}
		if err := record(ctx, candidate, result); err != nil {
			return err
		}
		return finish()
	}
	output, err := fetch(ctx, candidate)
	if err != nil {
		if isTerminalBatchFetchError(err) {
			result := SettlementResult{
				Passed:         true,
				Charged:        candidate.PrechargedQuota,
				PassCount:      candidate.RequestCount,
				TimedOut:       true,
				TrackedSeconds: int(time.Since(candidate.CreatedAt).Seconds()),
			}
			if recordErr := record(ctx, candidate, result); recordErr != nil {
				return recordErr
			}
			return finish()
		}
		return &pendingBatchError{err: err}
	}
	if output == nil {
		return errors.New("batch output fetch returned nil")
	}
	defer output.Close()
	result, err := Settle(ctx, candidate, output)
	if err != nil {
		return err
	}
	if err := record(ctx, candidate, result); err != nil {
		return err
	}
	return finish()
}

type pendingBatchError struct {
	err error
}

func (e *pendingBatchError) Error() string {
	return e.err.Error()
}

func (e *pendingBatchError) Unwrap() error {
	return e.err
}

func isPendingBatchError(err error) bool {
	var pending *pendingBatchError
	return errors.As(err, &pending)
}

// terminalBatchFetchError means the batch ended without a readable output.
// That case is documented by the host and settles from the reservation.
type terminalBatchFetchError struct {
	err error
}

func (e *terminalBatchFetchError) Error() string {
	return e.err.Error()
}

func (e *terminalBatchFetchError) Unwrap() error {
	return e.err
}

func isTerminalBatchFetchError(err error) bool {
	var terminal *terminalBatchFetchError
	return errors.As(err, &terminal)
}

func randomLockOwner() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(bytes)
}

func releaseLoopLock(ctx context.Context, owner string) {
	if err := releaseLoopLockScript.Run(context.WithoutCancel(ctx), common.RDB, []string{loopLockKey}, owner).Err(); err != nil && !errors.Is(err, redis.Nil) {
		common.SysError(common.LogText("failed to release batch settlement lock: %s", err.Error()))
	}
}
