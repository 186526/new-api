package gatewaybudget

import (
	"context"
	"errors"
	"time"

	"github.com/186526/new-api/common"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

const (
	prepared     = "prepared"
	dispatched   = "dispatched"
	decided      = "decided"
	review       = "review"
	completed    = "completed"
	leaseSeconds = 120
)

// BudgetOperation records only the Redis outcome. Recovery never touches a funding source.
type BudgetOperation struct {
	Owner      string `gorm:"primaryKey;size:64" json:"operation"`
	Scope      Scope  `gorm:"serializer:json;type:text" json:"-"`
	Status     string `gorm:"size:16;index:idx_budget_expiry,priority:1" json:"status"`
	Reserved   int    `json:"reserved"`
	Actual     int    `json:"actual"`
	LeaseUntil int64  `gorm:"index:idx_budget_expiry,priority:2" json:"lease_until"`
	Revision   int64  `json:"-"`
	CreatedAt  int64  `json:"created_at"`
}

type Journal struct {
	db    *gorm.DB
	owner string
	stop  context.CancelFunc
}

// Prepare persists the full scope before extending any of its windows.
func (reservation *Reservation) Prepare(ctx context.Context, db *gorm.DB, journal *Journal, amount int) (*Journal, error) {
	if reservation.scope.Limits.Rolling == nil {
		return nil, nil
	}
	if db == nil {
		return journal, ErrUnavailable
	}
	writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	next := BudgetOperation{Owner: reservation.owner, Scope: reservation.scope, Reserved: amount, Status: prepared, LeaseUntil: time.Now().Unix() + leaseSeconds}
	if journal != nil {
		result := journal.live(writeCtx).Select("Scope", "Reserved", "LeaseUntil", "Revision").Updates(&BudgetOperation{
			Scope: next.Scope, Reserved: amount, LeaseUntil: next.LeaseUntil, Revision: time.Now().UnixNano(),
		})
		return journal, affected(result)
	}
	if err := db.WithContext(writeCtx).Create(&next).Error; err != nil {
		return nil, ErrUnavailable
	}
	lifetime, stop := context.WithCancel(ctx)
	journal = &Journal{db: db, owner: reservation.owner, stop: stop}
	go journal.heartbeat(lifetime)
	return journal, nil
}

func affected(result *gorm.DB) error {
	if result.Error != nil {
		return ErrUnavailable
	}
	if result.RowsAffected != 1 {
		return ErrConflict
	}
	return nil
}

func (journal *Journal) live(ctx context.Context) *gorm.DB {
	return journal.db.WithContext(ctx).Model(&BudgetOperation{}).
		Where("owner = ? AND status IN ? AND lease_until > ?", journal.owner, []string{prepared, dispatched}, time.Now().Unix())
}

func (journal *Journal) heartbeat(ctx context.Context) {
	timer := time.NewTicker(leaseSeconds * time.Second / 3)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			touch, cancel := context.WithTimeout(ctx, 2*time.Second)
			result := journal.live(touch).Update("lease_until", time.Now().Unix()+leaseSeconds)
			cancel()
			if result.Error == nil && result.RowsAffected == 0 {
				return
			}
			if result.Error != nil && ctx.Err() == nil {
				common.SysError(common.LogText("gateway budget heartbeat failed"))
			}
		}
	}
}

// MarkSent must succeed before dispatch. A crashed worker beyond this fence
// leaves a conservative hold for review, even if transport later failed.
func (journal *Journal) MarkSent(parent context.Context) error {
	if journal == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	return affected(journal.live(ctx).Updates(map[string]any{"status": dispatched, "revision": gorm.Expr("revision+1")}))
}

func (journal *Journal) Rejected() error {
	journal.stop()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return affected(journal.db.WithContext(ctx).Model(&BudgetOperation{}).
		Where("owner = ? AND status = ?", journal.owner, prepared).Update("status", completed))
}

func (journal *Journal) Decide(actual int) error {
	if journal == nil {
		return nil
	}
	journal.stop()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return affected(journal.db.WithContext(ctx).Model(&BudgetOperation{}).
		Where("owner = ? AND status IN ?", journal.owner, []string{prepared, dispatched, review}).
		Updates(map[string]any{"actual": actual, "status": decided, "lease_until": time.Now().Unix() + leaseSeconds}))
}

func (journal *Journal) Complete() error {
	if journal == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return journal.db.WithContext(ctx).Model(&BudgetOperation{}).
		Where("owner = ? AND status = ?", journal.owner, decided).Update("status", completed).Error
}

func Recover(ctx context.Context, db *gorm.DB, client *redis.Client) error {
	now := time.Now().Unix()
	var overdue []BudgetOperation
	err := db.WithContext(ctx).Where("status IN ? AND lease_until <= ?", []string{prepared, dispatched, decided}, now).
		Order("lease_until").Limit(64).Find(&overdue).Error
	if err != nil {
		return err
	}
	var failures error
	for _, item := range overdue {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		failures = errors.Join(failures, item.recover(ctx, db, client))
	}
	return failures
}

func (item BudgetOperation) recover(ctx context.Context, db *gorm.DB, client *redis.Client) error {
	next := decided
	if item.Status == dispatched {
		next = review
	}
	result := db.WithContext(ctx).Model(&BudgetOperation{}).
		Where("owner = ? AND status = ? AND revision = ? AND lease_until = ?", item.Owner, item.Status, item.Revision, item.LeaseUntil).
		Updates(map[string]any{"status": next, "lease_until": time.Now().Unix() + leaseSeconds})
	if result.Error != nil || result.RowsAffected == 0 || next == review {
		return result.Error
	}
	reservation := Resume(client, item.Scope, item.Owner)
	_, err := reservation.apply(ctx, "finish", item.Actual)
	if errors.Is(err, ErrConflict) {
		return db.WithContext(ctx).Model(&BudgetOperation{}).Where("owner = ? AND status = ?", item.Owner, decided).Update("status", review).Error
	}
	if err != nil {
		return err
	}
	return (&Journal{db: db, owner: item.Owner}).Complete()
}

func StartRecovery(db *gorm.DB, client *redis.Client, notify func(context.Context) error) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTicker(30 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				sweep, stop := context.WithTimeout(ctx, 15*time.Second)
				err := errors.Join(Recover(sweep, db, client), notify(sweep))
				stop()
				if err != nil && ctx.Err() == nil {
					common.SysError(common.LogText("gateway budget recovery failed: %s", err))
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}
