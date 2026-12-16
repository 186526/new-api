package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
)

func cacheTryReserveTokenQuota(id int, key string, amount int64) (cacheQuotaResult, error) {
	for range quotaLedgerRetryAttempts {
		ledger, result, err := verifiedTokenQuotaLedger(id, key)
		if ledger == nil {
			return result, err
		}
		expiresAt := nextLedgerExpiry(ledger.expiresAt, tokenCacheTTLSeconds())
		nextUsed := ledger.used + amount
		nextMAC, err := tokenQuotaLedgerMAC(key, id, ledger.granted, nextUsed, expiresAt)
		if err != nil {
			return cacheQuotaMiss, err
		}
		raw, evalErr := evalLedgerScript(tokenQuotaReserveScript, getTokenCacheKey(key), tokenQuotaLedgerArgs{
			Amount: ledgerDecimal(amount), Id: id,
			Granted: ledgerDecimal(ledger.granted), Used: ledgerDecimal(ledger.used),
			NextUsed: ledgerDecimal(nextUsed), NextExpiry: ledgerDecimal(expiresAt),
			AccessedTime: common.GetTimestamp(), MAC: ledger.mac, NextMAC: nextMAC,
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

// cacheApplyTokenQuotaDelta mirrors cacheApplyUserQuotaDelta on the token
// ledger: the delta is already committed, so a spend that does not land is
// retried under the token's stripe and never dropped.
func cacheApplyTokenQuotaDelta(id int, key string, delta int64) (cacheQuotaResult, error) {
	if delta == 0 || !common.RedisEnabled {
		return cacheQuotaMiss, nil
	}
	if delta > 0 {
		return cacheReleaseTokenQuota(id, key, delta)
	}
	stripe := quotaLedgerStripe(id)
	stripe.Lock()
	defer stripe.Unlock()
	return applyTokenQuotaDebit(id, key, -delta, true)
}

// applyTokenQuotaDebit mirrors applyUserQuotaDebit on the token hash: an absent
// hash is only republished when the caller queued the debit in the accumulator
// instead of writing the row. A row-first caller passes hydrateOnMiss=false,
// because the row already holds the debit and rebuilding the ledger from it
// would subtract the same amount again.
func applyTokenQuotaDebit(id int, key string, amount int64, hydrateOnMiss bool) (cacheQuotaResult, error) {
	hydrated := false
	for attempt := 0; attempt < quotaLedgerDeltaAttempts; attempt++ {
		ledger, result, err := verifiedTokenQuotaLedger(id, key)
		if ledger == nil {
			if err != nil || result == cacheQuotaUnverified {
				return result, err
			}
			if !common.BatchUpdateEnabled || !hydrateOnMiss {
				return cacheQuotaOK, nil
			}
			if hydrated {
				return cacheQuotaMiss, errQuotaLedgerHashGone
			}
			hydrated = true
			if _, hydrateErr := GetTokenByKey(key, true); hydrateErr != nil {
				return cacheQuotaMiss, fmt.Errorf("%w: %w", errQuotaLedgerHashGone, hydrateErr)
			}
			continue
		}
		nextUsed := ledger.used + amount
		expiresAt := nextLedgerExpiry(ledger.expiresAt, tokenCacheTTLSeconds())
		nextMAC, err := tokenQuotaLedgerMAC(key, id, ledger.granted, nextUsed, expiresAt)
		if err != nil {
			return cacheQuotaMiss, err
		}
		raw, evalErr := evalLedgerScript(tokenQuotaDeltaScript, getTokenCacheKey(key), tokenQuotaLedgerArgs{
			Amount: ledgerDecimal(amount), Id: id,
			Granted: ledgerDecimal(ledger.granted), Used: ledgerDecimal(ledger.used),
			NextUsed: ledgerDecimal(nextUsed), NextExpiry: ledgerDecimal(expiresAt),
			AccessedTime: common.GetTimestamp(), MAC: ledger.mac, NextMAC: nextMAC,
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

// cacheReleaseTokenQuota returns quota a commit recorded as unspent. It moves
// the used counter back and re-signs; the granted total never changes.
func cacheReleaseTokenQuota(id int, key string, amount int64) (cacheQuotaResult, error) {
	if amount <= 0 || !common.RedisEnabled {
		return cacheQuotaMiss, nil
	}
	stripe := quotaLedgerStripe(id)
	stripe.Lock()
	defer stripe.Unlock()
	for range quotaLedgerRetryAttempts {
		ledger, result, err := verifiedTokenQuotaLedger(id, key)
		if ledger == nil {
			return result, err
		}
		nextUsed := ledger.used - amount
		expiresAt := nextLedgerExpiry(ledger.expiresAt, tokenCacheTTLSeconds())
		nextMAC, err := tokenQuotaLedgerMAC(key, id, ledger.granted, nextUsed, expiresAt)
		if err != nil {
			return cacheQuotaMiss, err
		}
		raw, evalErr := evalLedgerScript(tokenQuotaReleaseScript, getTokenCacheKey(key), tokenQuotaLedgerArgs{
			Amount: ledgerDecimal(amount), Id: id,
			Granted: ledgerDecimal(ledger.granted), Used: ledgerDecimal(ledger.used),
			NextUsed: ledgerDecimal(nextUsed), NextExpiry: ledgerDecimal(expiresAt),
			AccessedTime: common.GetTimestamp(), MAC: ledger.mac, NextMAC: nextMAC,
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

// tokenQuotaLedgerSeedArgs builds the arguments that let cacheInitToken publish
// a token ledger in the same script that writes the snapshot. granted is the
// snapshot total and used the counter the seed signs; the script only runs while
// the hash still holds that counter, so an unflushed batch spend is neither lost
// nor signed under a value nobody verified.
//
// used may be negative: IncreaseTokenQuota refunds a charge by lowering
// used_quota, and refunding one that never reached the row leaves the counter
// below zero on a token that is still funded. Refusing the row there published a
// hash with no ledger at all, which every reservation then refused, so the token
// stayed unspendable for its whole TTL and came back the same way. granted stays
// non-negative, because nothing credits a token beyond what its row holds.
func tokenQuotaLedgerSeedArgs(key string, id int, granted, used int64, ttlSeconds int) (string, int64, error) {
	if granted < 0 {
		return "", 0, fmt.Errorf("token %d holds a negative granted quota", id)
	}
	expiresAt := nextLedgerExpiry(0, ttlSeconds)
	mac, err := tokenQuotaLedgerMAC(key, id, granted, used, expiresAt)
	if err != nil {
		return "", 0, err
	}
	return mac, expiresAt, nil
}

func discardUnverifiedTokenQuotaCache(id int, key string, reason string) {
	common.SysError(common.LogText("token quota cache for token %d %s; discarding it and reserving from the database", id, reason))
	if err := invalidateTokenCacheForMutation(key); err != nil {
		common.SysError(common.LogText("failed to discard the unverified token quota cache for token %d: %s", id, err.Error()))
	}
}

// reserveTokenQuotaCached is the token twin of reserveUserQuotaCached. A hash
// whose ledger a writer contradicted is discarded and answered from the database,
// with the accumulator's owed delta folded in, never from zero. A hash that carries
// no signed ledger at all, or whose signed field was deleted, is refused instead,
// because the row is not an answer for it.
func reserveTokenQuotaCached(id int, key string, quota int) (reserved bool, fromDB bool, err error) {
	stripe := quotaLedgerStripe(id)
	stripe.Lock()
	defer stripe.Unlock()
	hydrated := false
	contended := 0
	for range quotaLedgerRetryAttempts {
		result, reserveErr := cacheTryReserveTokenQuota(id, key, int64(quota))
		switch {
		case errors.Is(reserveErr, ErrPreLedgerTokenHashCarriesNoSignature):
			// See the user twin: a hash with no signed ledger cannot be spent from
			// and must not be answered from the row, which under batch accumulation
			// predates the debit the accumulator still owes it. The hash is left in
			// place for its own TTL to rebuild, and the reservation is refused.
			return false, false, reserveErr
		case errors.Is(reserveErr, ErrQuotaLedgerUnverified) || result == cacheQuotaUnverified:
			discardUnverifiedTokenQuotaCache(id, key, ledgerRefusalReason(reserveErr))
			reserved, err = reserveTokenQuotaFromRow(id, quota)
			return reserved, true, err
		case errors.Is(reserveErr, errQuotaLedgerContended):
			contended++
			continue
		case reserveErr != nil:
			return false, false, reserveErr
		case result == cacheQuotaOK:
			return true, false, nil
		case result == cacheQuotaInsufficient:
			return false, false, nil
		}
		// See the user twin: the ledger could not be published, so the row
		// answers, with the accumulator's owed delta folded in.
		if hydrated {
			break
		}
		hydrated = true
		if _, hydrateErr := GetTokenByKey(key, true); hydrateErr != nil {
			return false, false, hydrateErr
		}
	}
	if contended > 0 {
		return false, false, errQuotaLedgerContended
	}
	reserved, err = reserveTokenQuotaFromRow(id, quota)
	return reserved, true, err
}
