package model

import (
	"strconv"
	"sync"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/service/batchsettle"
	"github.com/186526/new-api/service/gatewaybudget"
	"github.com/stretchr/testify/require"
)

func batchFixture(t *testing.T) batchsettle.Record {
	t.Helper()
	truncateTables(t)
	resetBatchUpdateTestState(t)
	require.NoError(t, DB.AutoMigrate(&BatchOperation{}, &QuotaBalancePublication{}))
	user := createReserveTestUser(t, 100)
	token := createReserveTestToken(t, 80)
	require.NoError(t, DB.Model(&token).Update("user_id", user.Id).Error)
	return batchsettle.Record{ChannelID: 4, UserID: user.Id, TokenID: token.Id, Model: "m", PrechargedQuota: 60, TokenKey: token.Key}
}

func TestBatchOperationQuota(t *testing.T) {
	for _, mode := range []string{"sql", "redis", "region"} {
		t.Run(mode, func(t *testing.T) {
			record := batchFixture(t)
			if mode != "sql" {
				useUserCacheMiniRedis(t)
			}
			if mode == "region" {
				useRegionLeaseMode(t)
				grantTestLease(t, common.Region, RegionSubjectUser, strconv.Itoa(record.UserID), 100)
			}
			operation, err := ReserveBatch(t.Context(), record, gatewaybudget.Scope{})
			require.NoError(t, err)
			require.Empty(t, operation.Record.TokenKey)
			require.Equal(t, 20, getTokenFromDB(t, record.TokenID).RemainQuota)
			if mode != "region" {
				require.Equal(t, 40, getUserQuotaFromDB(t, record.UserID))
			}
			require.NoError(t, operation.Move(t.Context(), BatchPending, "accepted", 0))
			stale := *operation
			require.NoError(t, operation.Settle(t.Context(), batchsettle.SettlementResult{Charged: 35}, false))
			require.ErrorIs(t, stale.Settle(t.Context(), batchsettle.SettlementResult{Charged: 35}, false), ErrBatchConflict)
			require.Equal(t, 45, getTokenFromDB(t, record.TokenID).RemainQuota)
			if mode == "region" {
				require.Equal(t, 100, getUserQuotaFromDB(t, record.UserID))
				available, err := RegionAvailable(common.Region, RegionSubjectUser, strconv.Itoa(record.UserID))
				require.NoError(t, err)
				require.Equal(t, 65, available)
			} else {
				require.Equal(t, 65, getUserQuotaFromDB(t, record.UserID))
			}
			if mode == "redis" {
				amount, err := GetUserQuota(record.UserID, false)
				require.NoError(t, err)
				require.Equal(t, 65, amount)
			}
		})
	}
}

func TestBatchSettlementWithDeletedToken(t *testing.T) {
	for _, mode := range []string{"sql", "redis", "region"} {
		t.Run(mode, func(t *testing.T) {
			record := batchFixture(t)
			if mode != "sql" {
				useUserCacheMiniRedis(t)
			}
			if mode == "region" {
				useRegionLeaseMode(t)
				grantTestLease(t, common.Region, RegionSubjectUser, strconv.Itoa(record.UserID), 100)
			}
			operation, err := ReserveBatch(t.Context(), record, gatewaybudget.Scope{})
			require.NoError(t, err)
			require.NoError(t, operation.Move(t.Context(), BatchPending, "accepted", 0))
			require.NoError(t, DeleteTokenById(record.TokenID, record.UserID))
			require.NoError(t, operation.Settle(t.Context(), batchsettle.SettlementResult{Charged: 35}, false))
			require.Equal(t, BatchDelivery, operation.State)
			var deleted Token
			require.NoError(t, DB.Unscoped().First(&deleted, record.TokenID).Error)
			require.True(t, deleted.DeletedAt.Valid)
			require.Equal(t, 45, deleted.RemainQuota)
			if mode != "sql" {
				require.Zero(t, common.RDB.Exists(t.Context(), getTokenCacheKey(record.TokenKey)).Val())
			}
			if mode == "region" {
				available, err := RegionAvailable(common.Region, RegionSubjectUser, strconv.Itoa(record.UserID))
				require.NoError(t, err)
				require.Equal(t, 65, available)
				require.Equal(t, 100, getUserQuotaFromDB(t, record.UserID))
			} else {
				require.Equal(t, 65, getUserQuotaFromDB(t, record.UserID))
			}
		})
	}
}

func TestBatchDeclinedDoesNotDebitWallet(t *testing.T) {
	record := batchFixture(t)
	record.PrechargedQuota = 81
	_, err := ReserveBatch(t.Context(), record, gatewaybudget.Scope{})
	require.ErrorIs(t, err, ErrQuotaTokenInsufficient)
	require.Equal(t, 100, getUserQuotaFromDB(t, record.UserID))
	require.Equal(t, 80, getTokenFromDB(t, record.TokenID).RemainQuota)
}
func TestBatchRecoveryUsesReceiptBeforeSQL(t *testing.T) {
	record := batchFixture(t)
	useUserCacheMiniRedis(t)
	operation, err := ReserveBatch(t.Context(), record, gatewaybudget.Scope{})
	require.NoError(t, err)
	operation.Result = batchsettle.SettlementResult{Charged: 70}
	operation.Actual = 70
	require.NoError(t, operation.Move(t.Context(), BatchApplying, "settle", 0))
	require.NoError(t, operation.applyLedger(t.Context(), 10, false))
	require.Equal(t, 40, getUserQuotaFromDB(t, record.UserID))
	var next BatchOperation
	require.NoError(t, DB.Where("id = ?", operation.ID).Take(&next).Error)
	require.NoError(t, next.Recover(t.Context()))
	require.ErrorIs(t, operation.Recover(t.Context()), ErrBatchConflict)
	require.Equal(t, 30, getUserQuotaFromDB(t, record.UserID))
	quota, err := GetUserQuota(record.UserID, false)
	require.NoError(t, err)
	require.Equal(t, 30, quota)
	require.Equal(t, 10, getTokenFromDB(t, record.TokenID).RemainQuota)
}

func TestBatchConcurrentClaim(t *testing.T) {
	record := batchFixture(t)
	operation, err := ReserveBatch(t.Context(), record, gatewaybudget.Scope{})
	require.NoError(t, err)
	require.NoError(t, operation.Move(t.Context(), BatchPending, "accepted", 0))
	var workers sync.WaitGroup
	outcomes := make(chan error, 2)
	for range 2 {
		workers.Go(func() {
			copy := *operation
			outcomes <- copy.Settle(t.Context(), batchsettle.SettlementResult{Charged: 55}, false)
		})
	}
	workers.Wait()
	close(outcomes)
	successes := 0
	for err := range outcomes {
		if err == nil {
			successes++
		} else {
			require.ErrorIs(t, err, ErrBatchConflict)
		}
	}
	require.Equal(t, 1, successes)
	require.Equal(t, 45, getUserQuotaFromDB(t, record.UserID))
	require.Equal(t, 25, getTokenFromDB(t, record.TokenID).RemainQuota)
}

func TestBatchBudgetReservationAndRelease(t *testing.T) {
	record := batchFixture(t)
	useUserCacheMiniRedis(t)
	scope := gatewaybudget.Scope{Session: "batch-session", Request: "batch-a", Round: "round-a", Limits: gatewaybudget.Limits{Session: 75}}
	operation, err := ReserveBatch(t.Context(), record, scope)
	require.NoError(t, err)
	other := scope
	other.Round, other.Request = "round-b", "batch-b"
	record.PrechargedQuota = 20
	_, err = ReserveBatch(t.Context(), record, other)
	require.ErrorIs(t, err, gatewaybudget.ErrLimit)
	require.NoError(t, operation.Settle(t.Context(), batchsettle.SettlementResult{}, true))
	require.NoError(t, operation.FinishBudget(t.Context()))
	_, err = ReserveBatch(t.Context(), record, other)
	require.NoError(t, err)
	require.Equal(t, 80, getUserQuotaFromDB(t, record.UserID))
}

func TestBatchNoRegionFallback(t *testing.T) {
	record := batchFixture(t)
	useUserCacheMiniRedis(t)
	useRegionLeaseMode(t)
	common.RedisEnabled = false
	_, err := ReserveBatch(t.Context(), record, gatewaybudget.Scope{})
	require.ErrorIs(t, err, ErrRegionLeaseUnavailable)
	require.Equal(t, 100, getUserQuotaFromDB(t, record.UserID))
	require.Equal(t, 80, getTokenFromDB(t, record.TokenID).RemainQuota)
}

func TestBatchInterruptedBeforePrecharge(t *testing.T) {
	for _, mode := range []string{"sql", "budget", "budget_unavailable", "budget_missing"} {
		t.Run(mode, func(t *testing.T) {
			record := batchFixture(t)
			operation := BatchOperation{
				ID: common.GetUUID(), Lease: common.GetUUID(), UserID: record.UserID, TokenID: record.TokenID,
				State: BatchApplying, Step: "budget", Reserved: record.PrechargedQuota,
			}
			window := gatewaybudget.Window{Subject: "user:batch", Seconds: 3600, Quota: 80}
			if mode != "sql" {
				operation.Cached = true
				operation.Budget = gatewaybudget.Scope{Round: "batch", Request: operation.ID, Limits: gatewaybudget.Limits{}.WithWindow(window)}
			}
			require.NoError(t, DB.Create(&operation).Error)
			if mode != "sql" {
				server := useUserCacheMiniRedis(t)
				if mode != "budget_missing" {
					_, err := operation.budget().Reserve(t.Context(), operation.Reserved)
					require.NoError(t, err)
				}
				if mode == "budget_unavailable" {
					server.SetError("ERR unavailable")
					require.ErrorIs(t, operation.Recover(t.Context()), gatewaybudget.ErrUnavailable)
					require.Equal(t, BatchApplying, operation.State)
					server.SetError("")
				}
			}
			stale := operation
			require.NoError(t, operation.Recover(t.Context()))
			require.ErrorIs(t, stale.Recover(t.Context()), ErrBatchConflict)
			if mode == "budget_missing" {
				require.Equal(t, BatchReview, operation.State)
			} else {
				require.Equal(t, BatchRejected, operation.State)
			}
			if mode != "sql" {
				spent, pending, err := window.Usage(t.Context(), common.RDB)
				require.NoError(t, err)
				require.Zero(t, spent)
				require.Zero(t, pending)
			}
			require.Equal(t, 100, getUserQuotaFromDB(t, record.UserID))
			require.Equal(t, 80, getTokenFromDB(t, record.TokenID).RemainQuota)
		})
	}
}

func TestBatchRecoveryAfterReservedLedgerWrite(t *testing.T) {
	record := batchFixture(t)
	server := useUserCacheMiniRedis(t)
	operation := BatchOperation{
		ID: common.GetUUID(), Lease: common.GetUUID(), UserID: record.UserID, TokenID: record.TokenID,
		State: BatchApplying, Step: "reserve", Cached: true, Reserved: record.PrechargedQuota,
	}
	require.NoError(t, DB.Create(&operation).Error)
	require.NoError(t, operation.applyLedger(t.Context(), operation.Reserved, true))
	server.SetError("ERR unavailable")
	require.Error(t, operation.Recover(t.Context()))
	server.SetError("")
	var worker BatchOperation
	require.NoError(t, DB.Take(&worker, "id = ?", operation.ID).Error)
	require.Equal(t, BatchApplying, worker.State)
	require.NoError(t, worker.Recover(t.Context()))
	require.Equal(t, BatchReserved, worker.State)
	require.ErrorIs(t, operation.Recover(t.Context()), ErrBatchConflict)
	require.Equal(t, 40, getUserQuotaFromDB(t, record.UserID))
	require.Equal(t, 20, getTokenFromDB(t, record.TokenID).RemainQuota)
	require.NoError(t, worker.Settle(t.Context(), batchsettle.SettlementResult{Unbilled: true}, true))
	require.NoError(t, worker.FinishBudget(t.Context()))
	require.Equal(t, BatchRejected, worker.State)
	require.Equal(t, 100, getUserQuotaFromDB(t, record.UserID))
	require.Equal(t, 80, getTokenFromDB(t, record.TokenID).RemainQuota)
	quota, err := GetUserQuota(record.UserID, false)
	require.NoError(t, err)
	require.Equal(t, 100, quota)
}
