package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// persistUserQuotaDelta 把已在缓存侧预扣成功的增量落库；批量模式下入队，
// 直写模式下要求行存在（用户已删除时报错，交由调用方补偿缓存）。
func persistUserQuotaDelta(id int, delta int) error {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, id, delta)
		return nil
	}
	result := DB.Model(&User{}).Where("id = ?", id).Update("quota", gorm.Expr("quota + ?", delta))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func persistTokenQuotaDelta(id int, delta int) error {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeTokenQuota, id, delta)
		return nil
	}
	result := DB.Model(&Token{}).Where("id = ?", id).Updates(
		map[string]any{
			"remain_quota":  gorm.Expr("remain_quota + ?", delta),
			"used_quota":    gorm.Expr("used_quota - ?", delta),
			"accessed_time": common.GetTimestamp(),
		},
	)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// reserveUserQuotaDB writes a wallet reservation against the row, treating the
// delta the accumulator still owes that row as part of the balance the WHERE
// clause sees. A queued debit lowers what the row may fund and a queued credit
// raises it, so the comparison answers the balance the wallet holds rather than
// the balance the row happens to hold, and a credit is never a reason to refuse.
func reserveUserQuotaDB(id int, quota int, owed int) (bool, error) {
	result := DB.Model(&User{}).
		Where("id = ? AND quota + ? >= ?", id, owed, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	return result.RowsAffected == 1, result.Error
}

func reserveTokenQuotaDB(id int, quota int, owed int) (bool, error) {
	result := DB.Model(&Token{}).
		Where("id = ? AND remain_quota + ? >= ?", id, owed, quota).
		Updates(map[string]any{
			"remain_quota":  gorm.Expr("remain_quota - ?", quota),
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"accessed_time": common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

// reserveQuotaHoldingAccumulator runs a row reservation with the accumulator for
// this kind held still, so a spend queued between the balance the WHERE clause
// sees and the write cannot slip through: the read of the owed delta and the
// update it authorizes are one critical section. The reserve callback is handed
// that owed delta, which it folds into the comparison.
//
// Both locks are part of that section, and they cover two different windows.
//
// The kind lock covers the check-then-act window. Queuing a delta takes only the
// kind lock, so if this released it before the write, a committed spend queued in
// between would be counted by the accumulator and again by the update, which is
// how a wallet of 100 came to pay 30+100.
//
// The flush lock covers the window after the rows are written and before the
// in-flight record is cleared. In that window batchUpdateInFlight still holds the
// delta the rows now carry, so the owed delta counts it twice: a wallet whose row
// already reached 150 while in-flight still holds its +50 reads as 200, and a
// reserve of 200 against a drained 150-row is accepted. The swap window needs no
// lock of its own — takeBatchUpdateStores records the in-flight map in the same
// critical section that empties the stores, so a mid-swap read of stores plus
// in-flight is already correct.
//
// The cost of holding both is one database round trip while the flush lock and
// this kind's lock are held, and the kind lock is process-wide for the kind
// rather than per subject. On the fallback path that stalls addNewRecord for
// every subject of this kind, and it stalls the flush ticker too, because
// batchUpdate takes the same flush lock. It is a latency coupling, not a
// correctness one: the reserve's own debit is queued after the update returns,
// so nothing is lost. Reading the owed delta and then issuing the conditional
// update without the kind lock is not an alternative — that reopens exactly the
// window above, only now with the spend landing mid-round-trip. Narrowing it
// would take a per-subject lock, which the accumulator does not have; the
// read path's seed takes the flush lock across a row read and pays the same
// coupling. The lock order is flush then kind, matching takeBatchUpdateStores,
// so nothing here can close a cycle with a flush.
func reserveQuotaHoldingAccumulator(kind int, subject int, reserve func(owed int) (bool, error)) (bool, error) {
	if !common.BatchUpdateEnabled {
		return reserve(0)
	}
	batchUpdateFlushLock.Lock()
	defer batchUpdateFlushLock.Unlock()
	batchUpdateLocks[kind].Lock()
	defer batchUpdateLocks[kind].Unlock()
	owed := batchUpdateStores[kind][subject] + batchUpdateInFlight[kind][subject]
	return reserve(owed)
}

// reserveUserQuotaFromRow and reserveTokenQuotaFromRow are the shorthand the
// reserve paths use: the row answers, with the accumulator held still.
func reserveUserQuotaFromRow(id int, quota int) (bool, error) {
	return reserveQuotaHoldingAccumulator(BatchUpdateTypeUserQuota, id,
		func(owed int) (bool, error) { return reserveUserQuotaDB(id, quota, owed) })
}

func reserveTokenQuotaFromRow(id int, quota int) (bool, error) {
	return reserveQuotaHoldingAccumulator(BatchUpdateTypeTokenQuota, id,
		func(owed int) (bool, error) { return reserveTokenQuotaDB(id, quota, owed) })
}

// quotaBalanceHeldByAccumulator answers the balance a subject holds right now,
// given a row read the caller supplies. It holds the flush lock across that
// read, so the row and the deltas the accumulator still owes it describe the
// same instant: a flush either has not swapped its deltas out yet — they are in
// the accumulator and not in the row — or it has written the rows and cleared
// them, so they are in the row and not in the accumulator. Reading the two
// without the lock is what lets a stale row authorize a spend.
//
// The wait this imposes on a flush is the length of one row read, and it is
// taken only when a balance outside the signed ledger is needed.
func quotaBalanceHeldByAccumulator(subject int, kind int, readRow func() (int, error)) (int, error) {
	if !common.BatchUpdateEnabled {
		return readRow()
	}
	batchUpdateFlushLock.Lock()
	defer batchUpdateFlushLock.Unlock()
	balance, err := readRow()
	if err != nil {
		return 0, err
	}
	return balance + unflushedQuotaDelta(subject, kind), nil
}

// unflushedQuotaDelta reports how much the batch accumulator still owes this
// subject's database row: everything queued since the last flush plus everything
// the flush swapped out and has not written yet.
func unflushedQuotaDelta(subject int, kind int) int {
	if !common.BatchUpdateEnabled {
		return 0
	}
	batchUpdateLocks[kind].Lock()
	defer batchUpdateLocks[kind].Unlock()
	return batchUpdateStores[kind][subject] + batchUpdateInFlight[kind][subject]
}
