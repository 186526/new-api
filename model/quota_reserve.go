package model

import (
	"errors"
	"fmt"
	"strconv"
	"sync"

	"github.com/QuantumNous/new-api/common"
)

type cacheQuotaResult int

const (
	cacheQuotaInsufficient cacheQuotaResult = iota
	cacheQuotaOK
	cacheQuotaMiss
	// cacheQuotaUnverified means the hash answered but its quota counters
	// contradict the signature they were published with.
	cacheQuotaUnverified
)

// ErrQuotaLedgerUnverified reports a cached quota counter that contradicts its
// signature or its own invariants. It is not a cache failure: Redis answered,
// but the balance derived from that state must not authorize a spend.
var ErrQuotaLedgerUnverified = errors.New("cached quota ledger failed verification")

// ErrPreLedgerHashCarriesNoSignature reports a user hash that carries no ledger
// signature this build produced. Every deployed image wrote userCacheSchemaVersion
// 2 with no ledger at all, and no metadata write signs the ledger fields, so such
// a hash can appear at any schema number: a settings save stamps the current one,
// and a writer holding only Redis access can raise it. Its balance lives in the
// unsigned Quota mirror alone, and neither the mirror nor the database row is
// safe to spend from — under batch accumulation the row predates the spend the
// accumulator still owes it. A reservation therefore refuses it outright instead
// of discarding it and answering from the row; only the read path rebuilds it,
// and the rebuild signs the balance the accumulator holds.
var ErrPreLedgerHashCarriesNoSignature = errors.New("cached user hash carries no signed quota ledger")

// ErrPreLedgerTokenHashCarriesNoSignature is the token twin of
// ErrPreLedgerHashCarriesNoSignature: a token hash whose ledger signature this
// build did not produce, whether because it never carried one or because a
// writer holding only Redis access deleted or changed a field the signature
// covers. The token signature covers every field the reservation reads (Id,
// QuotaGranted, UsedQuota and the expiry), so damage to any of them lands here,
// and the answer must stay away from the database row for the same reason: under
// batch accumulation the row predates the debit the accumulator still owes it. A
// reservation refuses such a hash and leaves it in place; the read path
// republishes a hash that carries no MAC at all, signing the counter the hash
// still holds, and leaves a hash that still carries its MAC to its own TTL.
var ErrPreLedgerTokenHashCarriesNoSignature = errors.New("cached token hash carries no signed quota ledger")

// ErrDamagedTokenQuotaLedger reports a token hash that still carries a
// QuotaLedgerMAC but has lost a field that signature covers. It wraps
// ErrPreLedgerTokenHashCarriesNoSignature, because the reservation answers both
// the same way: refused, never from the row. The read path keeps them apart. A
// hash with no MAC at all is reported stale and rebuilt, and the rebuild signs
// the counter the hash still holds. One whose MAC is still on it cannot be
// repaired that way, because the seed only signs a hash that carries no MAC at
// all; the read keeps answering it from the mirror plus the accumulator's owed
// delta and the hash waits out its own TTL.
var ErrDamagedTokenQuotaLedger = fmt.Errorf("%w: a field the signature covers is gone or changed", ErrPreLedgerTokenHashCarriesNoSignature)

// errQuotaLedgerBoundsRefused reports a committed delta the signed ledger cannot
// hold. The counter is left alone so the cached balance stays below the
// committed one until the hash is reloaded from the database.
var errQuotaLedgerBoundsRefused = errors.New("cached quota ledger cannot hold the committed delta")

// errQuotaLedgerContended reports that a reservation lost the signature race to
// a concurrent writer often enough to give up. The wallet was never consulted,
// so answering it as an empty wallet is wrong, and answering it from the
// database is wrong too: under batch accumulation that row predates the debit.
// No caller retries this, so the read-CAS-write loop is serialized per subject
// (quotaLedgerStripe) and a write that is going to land does so on the first
// attempt; this error is the backstop for a subject two replicas are writing at
// the same instant, not the normal path.
var errQuotaLedgerContended = errors.New("cached quota ledger contention")

// errQuotaLedgerHashGone reports a committed delta with no signed hash to apply
// it to. The delta cannot be written anywhere, so it is reported rather than
// answered as success: a delta the caller is told succeeded while nothing moved
// leaves the cache authorizing quota the commit already spent.
var errQuotaLedgerHashGone = errors.New("cached quota ledger is not present")

// quotaLedgerStripe serializes the read-CAS-write loops that touch one subject's
// ledger. Every one of those loops reads a signed state, computes the next MAC
// and writes it only if the hash still carries the state it read; two of them
// interleaving in one process is what turns ordinary concurrent traffic into
// contention, because the loser has to re-read and try again. Serializing per
// subject means a write issued in this process never loses to another write in
// this process, so the retry budget only has to absorb a peer replica. Two
// subjects that share a stripe only serialize against each other, never against
// themselves, and a stripe is held only across one loop, never across a call
// that takes another stripe.
var quotaLedgerStripes [256]sync.Mutex

func quotaLedgerStripe(subject int) *sync.Mutex {
	return &quotaLedgerStripes[uint(subject)%uint(len(quotaLedgerStripes))]
}

// quotaLedgerRetryAttempts bounds how often a peer replica may move the ledger
// between a read and its write before a reservation reports itself contended.
// Writes issued in this process are serialized by quotaLedgerStripe, so the
// only writer that can still steal the CAS is another process; the budget is
// the number of such collisions a burst may absorb, not the concurrency the
// wallet sees. Measured with the stripe held: 512-way unit reserves against a
// 1,000,000 wallet are accepted 512 of 512, the same as master.
const quotaLedgerRetryAttempts = 64

// quotaLedgerDeltaAttempts bounds how many times a committed delta re-reads a
// ledger a peer replica moved between its read and its write. Writes issued in
// this process are serialized by quotaLedgerStripe, so this cap only absorbs a
// collision with another process. The delta is never dropped at the end of it:
// an unapplied spend leaves the signed counter below the spend the commit
// recorded, which authorizes quota already spent, so the caller is told the
// delta did not land (errQuotaLedgerContended) instead of being told it did.
const quotaLedgerDeltaAttempts = 64

// TryReserveUserQuota atomically checks and deducts a user's wallet quota.
// 缓存命中时以签名账本为准（避免批量模式下过期的数据库余额放大并发超扣）；
// Redis 异常或水合失败时降级为数据库条件更新。哈希里根本没有本版本签出的账本时
// 直接拒绝并返回 ErrPreLedgerHashCarriesNoSignature：它的余额只在未签名的 Quota
// 镜像里，批量模式下数据库行还是扣款前的值，回退到行会把已花的额度再花一次。
func TryReserveUserQuota(id int, quota int) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota cannot be negative")
	}
	if quota == 0 {
		return true, nil
	}
	if RegionEnabled() {
		return reserveRegionQuota(RegionSubjectUser, strconv.Itoa(id), quota)
	}
	if !common.RedisEnabled {
		return reserveUserQuotaFromRow(id, quota)
	}

	reserved, fromDB, err := reserveUserQuotaCached(id, quota)
	if fromDB {
		return reserved, err
	}
	if errors.Is(err, errQuotaLedgerContended) {
		// Falling back here is the over-spend the ledger exists to stop: the
		// wallet was never consulted, so the caller is told to try again.
		return false, err
	}
	if errors.Is(err, ErrPreLedgerHashCarriesNoSignature) {
		// The fallback would answer from a row the accumulator has not reached yet.
		// The hash recorded the spend and its signature is gone, so the row is a
		// pre-spend balance; refusing is the only answer that cannot hand quota back.
		return false, err
	}
	if err != nil {
		// A Redis that answers LOADING or times out is the one moment the
		// accumulator is the only record of a committed spend, so this exit needs
		// the accumulator held still more than the others, not less.
		common.SysLog(common.LogText("user quota cache reserve unavailable, answering from the database: %s", err.Error()))
		return reserveUserQuotaFromRow(id, quota)
	}
	if !reserved {
		return false, nil
	}
	if err = persistUserQuotaDelta(id, -quota); err != nil {
		compensated, compensateErr := cacheReleaseUserQuota(id, int64(quota))
		if compensateErr != nil || compensated != cacheQuotaOK {
			common.SysError(common.LogText("failed to compensate reserved user quota: result=%d error=%v", compensated, compensateErr))
		}
		return false, err
	}
	return true, nil
}

// TryReserveTokenQuota atomically checks and deducts a token quota. Unlimited
// tokens skip the balance check but still update remain/used accounting.
// 哈希里没有本版本签出的账本（或某个被签字段被删）时直接拒绝并返回
// ErrPreLedgerTokenHashCarriesNoSignature：批量模式下数据库行还是扣款前的值，
// 回退到行会把已花的额度再花一次。
func TryReserveTokenQuota(id int, key string, quota int, unlimited bool) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota cannot be negative")
	}
	if quota == 0 {
		return true, nil
	}
	if unlimited {
		return true, DecreaseTokenQuota(id, key, quota)
	}
	if !common.RedisEnabled {
		return reserveTokenQuotaFromRow(id, quota)
	}

	reserved, fromDB, err := reserveTokenQuotaCached(id, key, quota)
	if fromDB {
		return reserved, err
	}
	if errors.Is(err, errQuotaLedgerContended) {
		return false, err
	}
	if errors.Is(err, ErrPreLedgerTokenHashCarriesNoSignature) {
		// See the user twin: the fallback would answer from a row the accumulator
		// has not reached yet, so refusing is the only answer that cannot hand
		// quota back.
		return false, err
	}
	if err != nil {
		// See the user twin: a Redis that is down is the moment the accumulator is
		// the only record of a committed spend.
		common.SysLog(common.LogText("token quota cache reserve unavailable, answering from the database: %s", err.Error()))
		return reserveTokenQuotaFromRow(id, quota)
	}
	if !reserved {
		return false, nil
	}
	if err = persistTokenQuotaDelta(id, -quota); err != nil {
		compensated, compensateErr := cacheReleaseTokenQuota(id, key, int64(quota))
		if compensateErr != nil || compensated != cacheQuotaOK {
			common.SysError(common.LogText("failed to compensate reserved token quota: result=%d error=%v", compensated, compensateErr))
		}
		return false, err
	}
	return true, nil
}

// reserveRegionQuota spends from the region lease. A region never falls back
// to the database: that would bypass the lease and let every region spend the
// whole central balance.
func reserveRegionQuota(subjectType string, subjectID string, quota int) (bool, error) {
	err := spendRegionLease(subjectType, subjectID, int64(quota))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, ErrRegionLeaseUnavailable) {
		return false, nil
	}
	return false, err
}
