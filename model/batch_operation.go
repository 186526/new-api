package model

import (
	"context"
	"errors"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/pkg/metrics"
	"github.com/186526/new-api/service/batchsettle"
	"github.com/186526/new-api/service/gatewaybudget"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BatchReserved   = "reserved"
	BatchSubmitting = "submitting"
	BatchPending    = "pending"
	BatchReview     = "review"
	BatchApplying   = "applying"
	BatchDelivery   = "delivery"
	BatchDone       = "done"
	BatchRejected   = "rejected"
)

var ErrBatchConflict = errors.New("batch operation state changed")

// BatchInputFile records only the owner and the issuing channel, never file contents.
type BatchInputFile struct {
	Model     string `gorm:"size:255"`
	FileID    string `gorm:"primaryKey;size:255"`
	ChannelID int
	UserID    int
	CreatedAt time.Time
}

type BatchOperation struct {
	ID        string                       `gorm:"primaryKey;size:64" json:"operation_id"`
	State     string                       `gorm:"size:24;index:idx_batch_due,priority:1" json:"state"`
	Due       int64                        `gorm:"index:idx_batch_due,priority:2" json:"due"`
	Lease     string                       `gorm:"size:40" json:"-"`
	ChannelID int                          `json:"channel_id"`
	UserID    int                          `json:"user_id"`
	TokenID   int                          `json:"token_id"`
	Reserved  int                          `json:"reserved"`
	Actual    int                          `json:"actual"`
	BatchID   *string                      `gorm:"uniqueIndex;size:255" json:"batch_id"`
	Region    string                       `gorm:"size:64" json:"region,omitempty"`
	Legacy    bool                         `json:"legacy"`
	Rejected  bool                         `json:"-"`
	Cached    bool                         `json:"-"`
	Step      string                       `gorm:"size:40" json:"step"`
	Record    batchsettle.Record           `gorm:"serializer:json;type:text" json:"-"`
	Result    batchsettle.SettlementResult `gorm:"serializer:json;type:text" json:"-"`
	Budget    gatewaybudget.Scope          `gorm:"serializer:json;type:text" json:"-"`
	Audit     string                       `gorm:"type:text" json:"audit,omitempty"`
	CreatedAt time.Time                    `json:"created_at"`
	UpdatedAt time.Time                    `json:"updated_at"`
}

func ListBatchReviews(ctx context.Context, offset int) ([]BatchOperation, error) {
	var items []BatchOperation
	err := DB.WithContext(ctx).Where("state = ?", BatchReview).Order("created_at, id").Offset(offset).Limit(100).Find(&items).Error
	return items, err
}

func DueBatchOperations(ctx context.Context) ([]BatchOperation, error) {
	var items []BatchOperation
	err := DB.WithContext(ctx).Where("state IN ? AND due <= ?", []string{BatchPending, BatchReserved, BatchSubmitting, BatchApplying, BatchDelivery}, time.Now().Unix()).Order("due, id").Limit(100).Find(&items).Error
	return items, err
}

func (operation *BatchOperation) save(db *gorm.DB, previous string) error {
	lease := common.GetUUID()
	result := db.Model(&BatchOperation{}).Where("id = ? AND lease = ?", operation.ID, previous).
		Select("*").Omit("id", "created_at").Updates(withLease(*operation, lease))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrBatchConflict
	}
	operation.Lease = lease
	return nil
}

func withLease(operation BatchOperation, lease string) BatchOperation {
	operation.Lease = lease
	return operation
}

func (operation *BatchOperation) Move(ctx context.Context, state, step string, delay time.Duration) error {
	operation.State, operation.Step, operation.Due = state, step, time.Now().Add(delay).Unix()
	return operation.save(DB.WithContext(ctx), operation.Lease)
}

const BatchLease = 3 * time.Minute

func ReserveBatch(ctx context.Context, record batchsettle.Record, scope gatewaybudget.Scope) (*BatchOperation, error) {
	if record.PrechargedQuota < 0 || record.PrechargedQuota > common.MaxQuota || record.UserID <= 0 || record.TokenID <= 0 {
		return nil, ErrBatchConflict
	}
	if common.RegionLeaseEnabled && !RegionEnabled() || common.RedisEnabled && common.RDB == nil {
		return nil, ErrRegionLeaseUnavailable
	}
	record.TokenKey = ""
	if record.OperationID == "" {
		record.OperationID = common.GetUUID()
	}
	operation := &BatchOperation{ID: record.OperationID, UserID: record.UserID, ChannelID: record.ChannelID, TokenID: record.TokenID,
		Record: record, Reserved: record.PrechargedQuota, Budget: scope, Cached: common.RedisEnabled, State: BatchApplying, Step: "budget",
		Lease: common.GetUUID(), Due: time.Now().Add(BatchLease).Unix()}
	if RegionEnabled() {
		operation.Region = common.Region
	}
	if err := DB.WithContext(ctx).Create(operation).Error; err != nil {
		return nil, err
	}
	if hold := operation.budget(); hold != nil {
		if _, err := hold.Reserve(ctx, operation.Reserved); err != nil {
			if errors.Is(err, gatewaybudget.ErrLimit) || errors.Is(err, gatewaybudget.ErrConflict) {
				return nil, errors.Join(err, operation.Move(ctx, BatchRejected, "budget_denied", 0))
			}
			return nil, err
		}
	}
	if err := operation.Move(ctx, BatchApplying, "reserve", BatchLease); err != nil {
		return nil, err
	}
	if err := operation.change(ctx, true); err != nil {
		if errors.Is(err, ErrQuotaTokenInsufficient) || errors.Is(err, ErrQuotaWalletInsufficient) || errors.Is(err, ErrRegionLeaseUnavailable) {
			if hold := operation.budget(); hold != nil {
				if releaseErr := hold.Finish(0); releaseErr != nil {
					return nil, errors.Join(err, releaseErr)
				}
			}
			return nil, errors.Join(err, operation.Move(ctx, BatchRejected, "insufficient", 0))
		}
		return nil, err
	}
	return operation, nil
}

func (operation BatchOperation) budget() *gatewaybudget.Reservation {
	if operation.Budget.Limits == (gatewaybudget.Limits{}) {
		return nil
	}
	return gatewaybudget.Resume(common.RDB, operation.Budget, operation.ID)
}

// Settle claims the stored version before it can touch either ledger.
func (operation *BatchOperation) Settle(ctx context.Context, result batchsettle.SettlementResult, rejected bool) error {
	if result.Charged < 0 || result.Charged > common.MaxQuota || rejected && result.Charged != 0 {
		return ErrBatchConflict
	}
	switch operation.State {
	case BatchReserved, BatchSubmitting, BatchPending, BatchReview:
	default:
		return ErrBatchConflict
	}
	operation.Actual, operation.Result, operation.Rejected = result.Charged, result, rejected
	if err := operation.Move(ctx, BatchApplying, "settle", BatchLease); err != nil {
		return err
	}
	if hold := operation.budget(); hold != nil {
		if _, err := hold.Extend(ctx, operation.Actual); err != nil {
			return errors.Join(err, operation.Move(ctx, BatchReview, "budget_adjust", 0))
		}
	}
	return operation.change(ctx, false)
}

func (operation BatchOperation) adjustment(reserve bool) int {
	if reserve {
		return operation.Reserved
	}
	return operation.Actual - operation.Reserved
}

func (operation *BatchOperation) change(ctx context.Context, reserve bool) error {
	delta := operation.adjustment(reserve)
	if operation.Cached != common.RedisEnabled {
		return ErrBatchConflict
	}
	if operation.Cached && (delta != 0 || operation.Legacy && operation.Actual != 0) {
		if err := operation.applyLedger(ctx, delta, reserve); err != nil {
			return err
		}
	}
	return operation.commit(ctx, reserve)
}

// Recovery never repeats an uncertain Redis mutation. Only an authenticated
// receipt permits the primary database projection to catch up automatically.
func (operation *BatchOperation) Recover(ctx context.Context) error {
	if operation.State != BatchApplying {
		return ErrBatchConflict
	}
	if operation.Step == "budget" {
		return operation.cancelBeforeDebit(ctx)
	}
	reserve := operation.Step == "reserve"
	if !reserve && operation.Step != "settle" {
		return operation.Move(ctx, BatchReview, operation.Step, 0)
	}
	delta := operation.adjustment(reserve)
	if operation.Cached && (delta != 0 || operation.Legacy && operation.Actual != 0) {
		if common.RDB == nil {
			return ErrBatchConflict
		}
		key, value := operation.receipt(delta, reserve)
		stored, err := common.RDB.Get(ctx, key).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return err
		}
		if stored != value {
			return operation.Move(ctx, BatchReview, "ledger_uncertain", 0)
		}
	} else if reserve {
		return operation.cancelBeforeDebit(ctx)
	}
	if !reserve {
		if hold := operation.budget(); hold != nil {
			if err := hold.Verify(operation.Actual); err != nil {
				if !errors.Is(err, gatewaybudget.ErrConflict) {
					return err
				}
				return operation.Move(ctx, BatchReview, "budget_adjust", 0)
			}
		}
	}
	return operation.commit(ctx, reserve)
}

// The budget step precedes both ledgers. Only finish this operation's hold.
// A lost Redis response can be retried, a missing owner requires review.
func (operation *BatchOperation) cancelBeforeDebit(ctx context.Context) error {
	if hold := operation.budget(); hold != nil {
		if err := hold.Finish(0); err != nil {
			if errors.Is(err, gatewaybudget.ErrConflict) {
				return operation.Move(ctx, BatchReview, "budget", 0)
			}
			return err
		}
	}
	return operation.Move(ctx, BatchRejected, "unsent", 0)
}

func (operation *BatchOperation) commit(ctx context.Context, reserve bool) error {
	next := *operation
	next.State, next.Step, next.Due = BatchDelivery, "budget", time.Now().Add(BatchLease).Unix()
	if reserve {
		next.State, next.Step, next.Due = BatchReserved, "held", time.Now().Add(BatchLease).Unix()
	}
	if common.BatchUpdateEnabled && !operation.Cached && reserve {
		batchUpdateFlushLock.Lock()
		defer batchUpdateFlushLock.Unlock()
		for _, kind := range []int{BatchUpdateTypeUserQuota, BatchUpdateTypeTokenQuota} {
			batchUpdateLocks[kind].Lock()
			defer batchUpdateLocks[kind].Unlock()
		}
	}
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := next.save(tx, operation.Lease); err != nil {
			return err
		}
		return next.project(tx, reserve)
	})
	if err == nil {
		*operation = next
	}
	return err
}

func (operation BatchOperation) project(tx *gorm.DB, reserve bool) error {
	delta := operation.adjustment(reserve)
	required := reserve && !operation.Cached
	if required && common.BatchUpdateEnabled {
		if err := operation.checkAccumulated(tx); err != nil {
			return err
		}
		required = false
	}
	tokenRows := tx
	if !reserve {
		// Clone each statement so that publishing the balance uses its own table.
		tokenRows = tx.Unscoped().Session(&gorm.Session{})
	}
	if err := updateSQLDebitToken(tokenRows, operation.UserID, operation.TokenID, delta, required); err != nil {
		return err
	}
	if operation.Region == "" {
		if err := updateSQLDebitWallet(tx, operation.UserID, operation.walletDelta(delta), required); err != nil {
			return err
		}
	}
	if delta == 0 {
		return nil
	}
	return tx.Model(&User{}).Where("id = ?", operation.UserID).UpdateColumn("used_quota", gorm.Expr("used_quota + ?", delta)).Error
}

func (operation BatchOperation) checkAccumulated(tx *gorm.DB) error {
	owed := func(kind, id int) int { return batchUpdateStores[kind][id] + batchUpdateInFlight[kind][id] }
	var token Token
	if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", operation.TokenID, operation.UserID).Take(&token).Error; err != nil {
		return err
	}
	if !token.UnlimitedQuota && token.RemainQuota+owed(BatchUpdateTypeTokenQuota, token.Id) < operation.Reserved {
		return ErrQuotaTokenInsufficient
	}
	var user User
	if err := lockForUpdate(tx).Where("id = ?", operation.UserID).Take(&user).Error; err != nil {
		return err
	}
	if user.Quota+owed(BatchUpdateTypeUserQuota, user.Id) < operation.Reserved {
		return ErrQuotaWalletInsufficient
	}
	return nil
}

func (operation *BatchOperation) FinishBudget(ctx context.Context) error {
	if hold := operation.budget(); hold != nil {
		if err := hold.Finish(operation.Actual); err != nil {
			return err
		}
	}
	if operation.Rejected {
		return operation.Move(ctx, BatchRejected, "refunded", 0)
	}
	return operation.Move(ctx, BatchDelivery, "session", BatchLease)
}

// A legacy record proves a Token precharge only. It does not prove whether a
// crashed legacy worker already applied part of its final adjustment.
func ReviewLegacyBatch(ctx context.Context, record batchsettle.Record, result batchsettle.SettlementResult) error {
	record.TokenKey = ""
	record.OperationID = common.GetUUID()
	row := BatchOperation{ID: record.OperationID, State: BatchReview, Step: "legacy", Legacy: true,
		Lease: common.GetUUID(), Record: record, Result: result, Actual: result.Charged, Reserved: record.PrechargedQuota,
		BatchID: &record.BatchID, UserID: record.UserID, TokenID: record.TokenID, ChannelID: record.ChannelID, Cached: common.RedisEnabled}
	return DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}
func OwnedBatchFile(ctx context.Context, id string, user int) (BatchInputFile, error) {
	var file BatchInputFile
	if id == "" || user <= 0 {
		return file, gorm.ErrRecordNotFound
	}
	err := DB.WithContext(ctx).Where("file_id = ? AND user_id = ?", id, user).Take(&file).Error
	if err == nil && file.FileID != id {
		return BatchInputFile{}, gorm.ErrRecordNotFound
	}
	return file, err
}
func (operation BatchOperation) walletDelta(delta int) int {
	if operation.Legacy {
		return operation.Actual
	}
	return delta
}

func (operation *BatchOperation) PublishSession(ctx context.Context) error {
	identity := operation.Record.Session
	if identity != nil && !operation.Result.Unbilled {
		result := operation.Result
		counters := SessionCounters{Quota: int64(operation.Actual), InputTokens: int64(result.InputTokens()), OutputTokens: int64(result.CompletionTokens), CacheReadTokens: int64(result.CacheReadTokens), CacheWriteTokens: int64(result.CacheWriteTokens)}
		counters.SetCost(identity.QuotaPerUnit)
		event := SessionUsageEvent{OperationID: identity.OperationID + ":batch", SessionKey: identity.Key, SessionCounters: counters}
		if err := NewSessionUsageStore().Record(ctx, event, identity.RootID); err != nil {
			return err
		}
	}
	return operation.Move(ctx, BatchDelivery, "log", BatchLease)
}
func BatchModels(ctx context.Context, channelID int, group string) (map[string]bool, error) {
	var names []string
	err := DB.WithContext(ctx).Model(&Ability{}).Where(map[string]any{"group": group, "channel_id": channelID, "enabled": true}).Pluck("model", &names).Error
	if err != nil {
		return nil, err
	}
	models := make(map[string]bool, len(names))
	for _, name := range names {
		models[name] = true
	}
	return models, nil
}

func RefreshBatchReviewMetrics(ctx context.Context) error {
	if !metrics.Enabled() {
		return nil
	}
	var summary struct {
		Total int64
		Quota int64
	}
	err := DB.WithContext(ctx).Model(&BatchOperation{}).Where("state = ?", BatchReview).Select("COUNT(*) AS total, COALESCE(SUM(reserved), 0) AS quota").Scan(&summary).Error
	if err != nil {
		return err
	}
	var age int64
	if summary.Total != 0 {
		var oldest BatchOperation
		if err := DB.WithContext(ctx).Select("updated_at").Where("state = ?", BatchReview).Order("updated_at").Take(&oldest).Error; err != nil {
			return err
		}
		age = max(0, time.Now().Unix()-oldest.UpdatedAt.Unix())
	}
	metrics.ObserveBatchReview(summary.Total, summary.Quota, age)
	return nil
}
