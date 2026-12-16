package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
)

// cacheTryReserveUserQuota reserves quota from the signed ledger. A hash whose
// signature does not verify is reported as unverified; a write that lost the
// expiry race is retried against the state it just re-read.
func cacheTryReserveUserQuota(userID int, amount int64) (cacheQuotaResult, error) {
	for range quotaLedgerRetryAttempts {
		ledger, result, err := verifiedUserQuotaLedger(userID)
		if ledger == nil {
			return result, err
		}
		expiresAt := nextLedgerExpiry(ledger.expiresAt, userCacheTTLSeconds())
		nextSpent := ledger.spent + amount
		nextMAC, err := (UserBase{
			Id: userID, QuotaCredited: ledger.credited, QuotaSpent: nextSpent,
			QuotaLedgerExp: expiresAt,
		}).quotaLedgerMAC()
		if err != nil {
			return cacheQuotaMiss, err
		}
		raw, evalErr := evalLedgerScript(userQuotaReserveScript, getUserCacheKey(userID), userQuotaLedgerArgs{
			Amount: ledgerDecimal(amount), Id: userID, Schema: ledger.schema, AuthVersion: ledger.authVersion,
			Credited: ledgerDecimal(ledger.credited), Spent: ledgerDecimal(ledger.spent),
			NextSpent: ledgerDecimal(nextSpent), NextExpiry: ledgerDecimal(expiresAt),
			MAC: ledger.mac, NextMAC: nextMAC,
		})
		if evalErr != nil {
			return cacheQuotaMiss, evalErr
		}
		switch raw {
		case 1:
			return cacheQuotaOK, nil
		case 0:
			return cacheQuotaInsufficient, nil
		case -2:
			return cacheQuotaUnverified, ledgerRefusalError(raw)
		}
	}
	return cacheQuotaMiss, errQuotaLedgerContended
}

// cacheApplyUserQuotaDelta applies a delta the database already committed. A
// positive delta is quota credited and re-signs the ledger; a negative one is a
// committed spend that moves the signed counter.
//
// A committed spend that does not land leaves the signed counter *below* the
// spend the commit recorded, which is the direction that authorizes quota
// already spent, so this path never drops it: it retries under the subject's
// stripe until it lands, republishes a missing hash from the database first,
// and reports an error rather than success if neither is possible.
func cacheApplyUserQuotaDelta(userID int, delta int64) (cacheQuotaResult, error) {
	if delta == 0 {
		return cacheQuotaOK, nil
	}
	if !common.RedisEnabled {
		return cacheQuotaMiss, nil
	}
	if delta > 0 {
		return cacheCreditUserQuota(userID, delta)
	}
	stripe := quotaLedgerStripe(userID)
	stripe.Lock()
	defer stripe.Unlock()
	return applyUserQuotaDebit(userID, -delta, true)
}

// syncRowCommittedUserQuota hands a delta the caller already wrote to the row to
// the signed ledger. It never hydrates from the database: the row already holds
// this delta, so rebuilding the ledger from it and applying the delta again
// would count the same amount twice — measured at wallet 100, row debited 40,
// hash absent, this left cache=60 against row=100 when it hydrated under batch
// accumulation.
//
// An absent ledger is a no-op: the row is the authority for this delta and the
// next read republishes the ledger from it. An error is not a no-op — a Redis
// that answers LOADING or refuses the script reports `cacheQuotaMiss` with an
// error attached, and swallowing that would tell the caller a delta landed when
// nothing moved. The caller only ever sees success when the delta was applied
// or there was genuinely nothing to apply.
func syncRowCommittedUserQuota(userID int, delta int64) error {
	if delta == 0 || !common.RedisEnabled {
		return nil
	}
	stripe := quotaLedgerStripe(userID)
	stripe.Lock()
	defer stripe.Unlock()
	if delta > 0 {
		_, err := creditUserQuotaLocked(userID, delta)
		return err
	}
	_, err := applyUserQuotaDebit(userID, -delta, false)
	return err
}

// applyUserQuotaDebit moves the signed spend counter by amount. The caller holds
// the subject's stripe, so the only writer that can still steal the CAS is
// another process.
//
// Whether an absent hash should be republished depends on whether the row
// already holds this delta. The caller states that, because the batch flag does
// not decide it: the relay's reserve path queues its debit (row predates it),
// while the row-first callers below write the row directly in both modes.
//
//   - Row-first: the caller wrote the row before handing the delta to the cache,
//     so the row already holds it and is authoritative. There is nothing to
//     apply: the next read seeds the ledger from the row and the debit shows up
//     once. Republishing here would seed QuotaCredited from a row that already
//     includes the debit and then subtract it again, which leaves the cache
//     below the row and refuses a funded wallet. Measured under batch
//     accumulation, wallet 100 with the row debited 40: hydrate-and-apply left
//     cache=20 against row=60; skipping the rebuild leaves 60/60.
//   - Queued: the caller queued the debit in the accumulator and the row predates
//     it, so the cache is the only place that can carry it yet. A missing hash is
//     republished and the delta applied on top.
//
// The row-first callers that write the row directly in a transaction
// (PurchaseSubscriptionWithBalance, AdjustUserQuota) hold the debit in the row in
// both modes, so they pass hydrateOnMiss=false through
// syncRowCommittedUserQuota and never reach the rebuild.
//
// The batch case has one window it cannot close: the accumulator may flush
// between addNewRecord and this call, so the row already holds the debit when
// the hash is reconstructed, and the re-apply then leaves the cache one debit
// below the row. The accumulator cannot tell the two apart at this point,
// because the cache write is scheduled before addNewRecord. The resulting drift
// refuses spends rather than authorizing them, and it heals when the hash
// expires and is reseeded from the row.
func applyUserQuotaDebit(userID int, amount int64, hydrateOnMiss bool) (cacheQuotaResult, error) {
	hydrated := false
	for attempt := 0; attempt < quotaLedgerDeltaAttempts; attempt++ {
		ledger, result, err := verifiedUserQuotaLedger(userID)
		if ledger == nil {
			if err != nil || result == cacheQuotaUnverified {
				return result, err
			}
			if !common.BatchUpdateEnabled || !hydrateOnMiss {
				// The row holds the debit; the cache carries nothing until the
				// next read republishes it. Applying it here would count it twice.
				return cacheQuotaOK, nil
			}
			if hydrated {
				return cacheQuotaMiss, errQuotaLedgerHashGone
			}
			hydrated = true
			if _, hydrateErr := GetUserCache(userID); hydrateErr != nil {
				return cacheQuotaMiss, fmt.Errorf("%w: %w", errQuotaLedgerHashGone, hydrateErr)
			}
			continue
		}
		nextSpent := ledger.spent + amount
		expiresAt := nextLedgerExpiry(ledger.expiresAt, userCacheTTLSeconds())
		nextMAC, err := (UserBase{
			Id: userID, QuotaCredited: ledger.credited, QuotaSpent: nextSpent,
			QuotaLedgerExp: expiresAt,
		}).quotaLedgerMAC()
		if err != nil {
			return cacheQuotaMiss, err
		}
		raw, evalErr := evalLedgerScript(userQuotaDeltaScript, getUserCacheKey(userID), userQuotaLedgerArgs{
			Amount: ledgerDecimal(amount), Id: userID, Schema: ledger.schema, AuthVersion: ledger.authVersion,
			Credited: ledgerDecimal(ledger.credited), Spent: ledgerDecimal(ledger.spent),
			NextSpent: ledgerDecimal(nextSpent), NextExpiry: ledgerDecimal(expiresAt),
			MAC: ledger.mac, NextMAC: nextMAC,
		})
		if evalErr != nil {
			return cacheQuotaMiss, evalErr
		}
		switch raw {
		case 1:
			return cacheQuotaOK, nil
		case -2:
			return cacheQuotaUnverified, ledgerRefusalError(raw)
		}
	}
	return cacheQuotaMiss, errQuotaLedgerContended
}

// cacheReleaseUserQuota returns quota a reservation took but could not persist.
// It is not a credit: it only moves the signed counter back and re-signs, so the
// signed total stays where it was and a release can never widen a wallet.
func cacheReleaseUserQuota(userID int, amount int64) (cacheQuotaResult, error) {
	if amount <= 0 || !common.RedisEnabled {
		return cacheQuotaMiss, nil
	}
	stripe := quotaLedgerStripe(userID)
	stripe.Lock()
	defer stripe.Unlock()
	for range quotaLedgerRetryAttempts {
		ledger, result, err := verifiedUserQuotaLedger(userID)
		if ledger == nil {
			return result, err
		}
		nextSpent := ledger.spent - amount
		expiresAt := nextLedgerExpiry(ledger.expiresAt, userCacheTTLSeconds())
		nextMAC, err := (UserBase{
			Id: userID, QuotaCredited: ledger.credited, QuotaSpent: nextSpent,
			QuotaLedgerExp: expiresAt,
		}).quotaLedgerMAC()
		if err != nil {
			return cacheQuotaMiss, err
		}
		raw, evalErr := evalLedgerScript(userQuotaReleaseScript, getUserCacheKey(userID), userQuotaLedgerArgs{
			Amount: ledgerDecimal(amount), Id: userID, Schema: ledger.schema, AuthVersion: ledger.authVersion,
			Credited: ledgerDecimal(ledger.credited), Spent: ledgerDecimal(ledger.spent),
			NextSpent: ledgerDecimal(nextSpent), NextExpiry: ledgerDecimal(expiresAt),
			MAC: ledger.mac, NextMAC: nextMAC,
		})
		if evalErr != nil {
			return cacheQuotaMiss, evalErr
		}
		switch raw {
		case 1:
			return cacheQuotaOK, nil
		case -2:
			return cacheQuotaUnverified, ledgerRefusalError(raw)
		case -3:
			return cacheQuotaInsufficient, errQuotaLedgerBoundsRefused
		}
	}
	return cacheQuotaMiss, errQuotaLedgerContended
}

// cacheCreditUserQuota raises the signed total and re-signs the ledger. It
// passes the counter it signs, so a concurrent spend makes the attempt stale
// and the caller retries instead of publishing a signature that describes
// another hash.
func cacheCreditUserQuota(userID int, delta int64) (cacheQuotaResult, error) {
	if delta <= 0 || !common.RedisEnabled {
		return cacheQuotaMiss, nil
	}
	stripe := quotaLedgerStripe(userID)
	stripe.Lock()
	defer stripe.Unlock()
	return creditUserQuotaLocked(userID, delta)
}

// creditUserQuotaLocked is cacheCreditUserQuota with the stripe already held, so
// the row-first sync path can move the ledger without taking it twice.
func creditUserQuotaLocked(userID int, delta int64) (cacheQuotaResult, error) {
	for range quotaLedgerRetryAttempts {
		ledger, result, err := verifiedUserQuotaLedger(userID)
		if ledger == nil {
			return result, err
		}
		expiresAt := nextLedgerExpiry(ledger.expiresAt, userCacheTTLSeconds())
		nextMAC, err := (UserBase{
			Id: userID, QuotaCredited: ledger.credited + delta, QuotaSpent: ledger.spent,
			QuotaLedgerExp: expiresAt,
		}).quotaLedgerMAC()
		if err != nil {
			return cacheQuotaMiss, err
		}
		raw, evalErr := evalLedgerScript(userQuotaCreditScript, getUserCacheKey(userID), userQuotaLedgerArgs{
			Amount: ledgerDecimal(delta), Id: userID, Schema: ledger.schema, AuthVersion: ledger.authVersion,
			Credited: ledgerDecimal(ledger.credited), Spent: ledgerDecimal(ledger.spent),
			NextCredited: ledgerDecimal(ledger.credited + delta), NextSpent: ledgerDecimal(ledger.spent),
			NextExpiry: ledgerDecimal(expiresAt), MAC: ledger.mac, NextMAC: nextMAC,
		})
		if evalErr != nil {
			return cacheQuotaMiss, evalErr
		}
		switch raw {
		case 1:
			return cacheQuotaOK, nil
		case -2:
			return cacheQuotaUnverified, ledgerRefusalError(raw)
		}
	}
	return cacheQuotaMiss, errQuotaLedgerContended
}

// seedUserQuotaLedger publishes a ledger for a user hash that has none, using
// the balance the wallet holds as the credited total. A hash that already
// carries a signed ledger is left alone, so a cache fill never resets live
// spend.
//
// The balance it signs is not the raw row: under batch accumulation the row lags
// every spend the accumulator still owes it, and signing that row would publish
// a ledger authorizing quota already spent. The balance is therefore read as one
// instant — the row with the flush held off, plus the delta the accumulator
// still owes that row — and signed as the credited total with nothing spent.
//
// A negative balance is a wallet in debt and is carried as a negative credited
// total, so the seed reproduces the snapshot exactly and a later committed
// delta still lands on the right balance.
func seedUserQuotaLedger(userID int, quota int, authVersion int64) error {
	if !common.RedisEnabled {
		return nil
	}
	live, err := quotaBalanceHeldByAccumulator(userID, BatchUpdateTypeUserQuota, func() (int, error) {
		if !common.BatchUpdateEnabled {
			return quota, nil
		}
		return readUserQuotaRow(userID)
	})
	if err != nil {
		return err
	}
	expiresAt := nextLedgerExpiry(0, userCacheTTLSeconds())
	mac, err := (UserBase{
		Id: userID, QuotaCredited: int64(live), QuotaLedgerExp: expiresAt,
	}).quotaLedgerMAC()
	if err != nil {
		return err
	}
	_, err = evalLedgerScript(userQuotaLedgerSeedScript, getUserCacheKey(userID), userQuotaLedgerArgs{
		Id: userID, Schema: userCacheSchemaVersion, AuthVersion: authVersion,
		Credited: ledgerDecimal(int64(live)), Spent: ledgerDecimal(0),
		NextExpiry: ledgerDecimal(expiresAt), NextMAC: mac,
	})
	return err
}

// readUserQuotaRow reads the wallet balance the database holds.
func readUserQuotaRow(userID int) (int, error) {
	var balance int
	err := DB.Model(&User{}).Where("id = ?", userID).Select("quota").Find(&balance).Error
	return balance, err
}

// discardUnverifiedUserQuotaCache drops a hash whose counters contradict their
// signature. The next read republishes the balance from the database, the only
// source a forged counter cannot reach, and the reservation below bypasses the
// hash entirely so the same request never trusts it.
func discardUnverifiedUserQuotaCache(id int, reason string) {
	common.SysError(common.LogText("user quota cache for user %d %s; discarding it and reserving from the database", id, reason))
	if err := invalidateUserCache(id); err != nil {
		common.SysError(common.LogText("failed to discard the unverified user quota cache for user %d: %s", id, err.Error()))
	}
}

// reserveUserQuotaCached reports whether the reservation succeeded and whether
// the answer came from the database. A hash whose ledger a writer contradicted is
// discarded and answered from the database, never from zero: a zero balance would
// refuse a spend the account can pay for. A hash that carries no signed ledger at
// all is refused instead, because the row is not an answer for it.
func reserveUserQuotaCached(id int, quota int) (reserved bool, fromDB bool, err error) {
	// One writer per subject in this process. Without it, two goroutines holding
	// the same verified state race for the same CAS and the loser is answered as
	// contended, which the caller cannot retry away; with it, a write that is
	// going to land gets the first attempt, and the budget only absorbs a peer
	// replica (quotaLedgerRetryAttempts).
	stripe := quotaLedgerStripe(id)
	stripe.Lock()
	defer stripe.Unlock()
	hydrated := false
	contended := 0
	for range quotaLedgerRetryAttempts {
		result, reserveErr := cacheTryReserveUserQuota(id, int64(quota))
		switch {
		case errors.Is(reserveErr, ErrPreLedgerHashCarriesNoSignature):
			// A hash with no signed ledger cannot be spent from and must not be
			// answered from the row: under batch accumulation that row predates the
			// debit the accumulator still owes it. The hash is left in place for its
			// own TTL to rebuild, and the reservation is refused.
			return false, false, reserveErr
		case errors.Is(reserveErr, ErrQuotaLedgerUnverified) || result == cacheQuotaUnverified:
			discardUnverifiedUserQuotaCache(id, ledgerRefusalReason(reserveErr))
			reserved, err = reserveUserQuotaFromRow(id, quota)
			return reserved, true, err
		case errors.Is(reserveErr, errQuotaLedgerContended):
			// A transient: the wallet was never consulted, so answering it as
			// insufficient would report an empty balance that is not empty.
			contended++
			continue
		case reserveErr != nil:
			return false, false, reserveErr
		case result == cacheQuotaOK:
			return true, false, nil
		case result == cacheQuotaInsufficient:
			return false, false, nil
		}
		// The hash is absent or unusable, so the row has to answer. Republishing
		// from a row the accumulator has not written would sign a balance the wallet
		// does not hold, so try one hydrate while the hash can still be rebuilt; a
		// reservation that falls through to the row has the owed delta folded in.
		if hydrated {
			break
		}
		hydrated = true
		if _, hydrateErr := GetUserCache(id); hydrateErr != nil {
			return false, false, hydrateErr
		}
	}
	if contended > 0 {
		return false, false, errQuotaLedgerContended
	}
	// The hash could not be published: a fence blocks it, or the balance never
	// arrived. The row answers, with the accumulator's owed delta folded in, so a
	// spend the flush has not written yet still counts against this reservation.
	reserved, err = reserveUserQuotaFromRow(id, quota)
	return reserved, true, err
}
