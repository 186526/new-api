package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/186526/new-api/common"
)

// Each signed ledger is verified in Go. Compare both versions before either
// script changes a counter. A receipt covers a lost SQL commit acknowledgement.
// The regional script receives the issuing region, even on an admin replica.
const batchLedgerScript = `
local receipt = redis.call("GET", KEYS[5])
if receipt then
 if receipt == ARGV[4] then return 1 end
 return -4
end
local function unchanged(key, raw)
 local args = cjson.decode(raw)
 local current = redis.call("HMGET",key,"QuotaLedgerMAC","QuotaLedgerExp","Id")
 return current[1]==args.mac and tonumber(current[2])<tonumber(args.nextExpiry) and tonumber(current[3])==args.id
end
if ARGV[2]~="" and not unchanged(KEYS[2],ARGV[2]) then return -1 end
if ARGV[1]~="" and ARGV[3]=="" and not unchanged(KEYS[1],ARGV[1]) then return -1 end
local function wallet(KEYS,ARGV)
%s
end
local function token(KEYS,ARGV)
%s
end
local result = wallet({KEYS[1],KEYS[3],KEYS[4]},{ARGV[1],ARGV[3]})
if result~=1 then return result end
if token({KEYS[2]},{ARGV[2]})~=1 then return -4 end
redis.call("SET",KEYS[5],ARGV[4],"EX",172800)
return 1
`

type batchLedgerUpdate struct {
	key    string
	data   string
	script string
}

func (operation BatchOperation) walletUpdate(delta int, reserve bool) (batchLedgerUpdate, error) {
	if delta == 0 {
		return batchLedgerUpdate{script: "return 1"}, nil
	}
	if operation.Region != "" {
		return batchLedgerUpdate{regionSubjectKey(operation.Region, RegionSubjectUser, strconv.Itoa(operation.UserID)), strconv.Itoa(delta), regionSpendScript}, nil
	}
	ledger, _, err := verifiedUserQuotaLedger(operation.UserID)
	if ledger == nil && err == nil {
		if _, err = GetUserCache(operation.UserID); err != nil {
			return batchLedgerUpdate{}, err
		}
		ledger, _, err = verifiedUserQuotaLedger(operation.UserID)
	}
	if err != nil {
		return batchLedgerUpdate{}, err
	}
	if ledger == nil {
		return batchLedgerUpdate{}, errQuotaLedgerHashGone
	}
	expiry := nextLedgerExpiry(ledger.expiresAt, userCacheTTLSeconds())
	spent, credited := ledger.spent, ledger.credited
	script := userQuotaDeltaScript
	amount := int64(delta)
	if delta < 0 {
		amount = -amount
		credited += amount
		script = userQuotaCreditScript
	} else {
		spent += amount
		if reserve {
			if spent > credited {
				return batchLedgerUpdate{}, ErrQuotaWalletInsufficient
			}
			script = userQuotaReserveScript
		}
	}
	mac, err := (UserBase{Id: operation.UserID, QuotaCredited: credited, QuotaSpent: spent, QuotaLedgerExp: expiry}).quotaLedgerMAC()
	if err != nil {
		return batchLedgerUpdate{}, err
	}
	data, err := common.Marshal(userQuotaLedgerArgs{Amount: ledgerDecimal(amount), Id: operation.UserID, Schema: ledger.schema, AuthVersion: ledger.authVersion,
		Credited: ledgerDecimal(ledger.credited), Spent: ledgerDecimal(ledger.spent), NextCredited: ledgerDecimal(credited), NextSpent: ledgerDecimal(spent), NextExpiry: ledgerDecimal(expiry), MAC: ledger.mac, NextMAC: mac})
	return batchLedgerUpdate{getUserCacheKey(operation.UserID), string(data), script}, err
}

func (operation BatchOperation) tokenUpdate(token *Token, delta int, reserve bool) (batchLedgerUpdate, error) {
	// Deleted keys retain their SQL usage history but must never be reseeded for authentication.
	if delta == 0 || token.DeletedAt.Valid {
		return batchLedgerUpdate{script: "return 1"}, nil
	}
	ledger, _, err := verifiedTokenQuotaLedger(token.Id, token.Key)
	if ledger == nil && err == nil {
		if _, err = cacheInitToken(*token); err != nil {
			return batchLedgerUpdate{}, err
		}
		ledger, _, err = verifiedTokenQuotaLedger(token.Id, token.Key)
	}
	if err != nil {
		return batchLedgerUpdate{}, err
	}
	if ledger == nil {
		return batchLedgerUpdate{}, errQuotaLedgerHashGone
	}
	expiry := nextLedgerExpiry(ledger.expiresAt, tokenCacheTTLSeconds())
	used := ledger.used + int64(delta)
	if reserve && !token.UnlimitedQuota && used > ledger.granted {
		return batchLedgerUpdate{}, ErrQuotaTokenInsufficient
	}
	mac, err := tokenQuotaLedgerMAC(token.Key, token.Id, ledger.granted, used, expiry)
	if err != nil {
		return batchLedgerUpdate{}, err
	}
	script := tokenQuotaDeltaScript
	amount := int64(delta)
	if delta < 0 {
		amount = -amount
		script = tokenQuotaReleaseScript
	}
	data, err := common.Marshal(tokenQuotaLedgerArgs{Amount: ledgerDecimal(amount), Id: token.Id,
		Granted: ledgerDecimal(ledger.granted), Used: ledgerDecimal(ledger.used), NextUsed: ledgerDecimal(used), NextExpiry: ledgerDecimal(expiry), AccessedTime: common.GetTimestamp(), MAC: ledger.mac, NextMAC: mac})
	return batchLedgerUpdate{getTokenCacheKey(token.Key), string(data), script}, err
}

func (operation BatchOperation) receipt(delta int, reserve bool) (string, string) {
	key := "batch:receipt:" + operation.ID + ":" + strconv.FormatBool(reserve)
	value := common.GenerateHMAC(key + ":" + strconv.Itoa(operation.UserID) + ":" + strconv.Itoa(operation.TokenID) + ":" + strconv.Itoa(delta) + ":" + operation.Region)
	return key, value
}

func (operation BatchOperation) applyLedger(ctx context.Context, delta int, reserve bool) error {
	if common.RDB == nil || !common.RedisEnabled {
		return errors.New("batch ledger unavailable")
	}
	query := DB.WithContext(ctx)
	if !reserve {
		query = query.Unscoped()
	}
	var token Token
	if err := query.Where("id = ? AND user_id = ?", operation.TokenID, operation.UserID).Take(&token).Error; err != nil {
		return err
	}
	member := ""
	if operation.Region != "" {
		subject := strconv.Itoa(operation.UserID)
		member = regionMember(RegionSubjectUser, subject)
		if reserve {
			available, err := regionLeaseAvailable(RegionSubjectUser, subject)
			if err != nil {
				return err
			}
			if available < delta {
				if err = requestRegionLease(RegionSubjectUser, subject); err != nil {
					return err
				}
			}
		}
	}
	key, value := operation.receipt(delta, reserve)
	for range quotaLedgerRetryAttempts {
		tokenUpdate, err := operation.tokenUpdate(&token, delta, reserve)
		if err != nil {
			return err
		}
		wallet, err := operation.walletUpdate(operation.walletDelta(delta), reserve)
		if err != nil {
			return err
		}
		keys := []string{wallet.key, tokenUpdate.key, regionDirtyKey(operation.Region), regionActiveKey(operation.Region), key}
		script := fmt.Sprintf(batchLedgerScript, wallet.script, tokenUpdate.script)
		result, err := common.RDB.Eval(ctx, script, keys, wallet.data, tokenUpdate.data, member, value).Int()
		if err != nil {
			return err
		}
		switch result {
		case 1:
			return nil
		case 0:
			return ErrQuotaWalletInsufficient
		case -1:
			if operation.Region != "" {
				return ErrRegionLeaseUnavailable
			}
		default:
			return ErrQuotaLedgerUnverified
		}
	}
	return errQuotaLedgerContended
}
