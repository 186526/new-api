package model

import (
	"context"
	"crypto/hmac"
	"fmt"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// quotaLedgerMinWindowSeconds is the shortest life a signed ledger gets, in
// seconds.
const quotaLedgerMinWindowSeconds = 15

// quotaLedgerWindowMillis is the life a write signs, independent of the hash
// TTL. Every write renews it, so it only has to outlive the gap between the
// read that verified the hash and the script that writes it, plus one hash TTL
// for the read that follows; a window tied to a test-sized TTL would close
// inside that gap.
func quotaLedgerWindowMillis(ttlSeconds int) int64 {
	window := max(ttlSeconds, quotaLedgerMinWindowSeconds)
	return int64(window) * 1000
}

// nextLedgerExpiry returns the expiry a write should sign: a window from now
// that is strictly later than the one the hash already carries. Every write
// renews it, so a copy taken earlier always carries a smaller expiry.
func nextLedgerExpiry(previous int64, ttlSeconds int) int64 {
	expiresAt := time.Now().UnixMilli() + quotaLedgerWindowMillis(ttlSeconds)
	if expiresAt <= previous {
		return previous + 1
	}
	return expiresAt
}

// tokenQuotaLedgerMAC signs the fields a token reservation must trust. The
// token cache key is part of the MAC, so a signature cannot be replayed onto
// another token, and the expiry is signed so a copy taken earlier presents one
// the live hash has already passed. The live used counter is signed, not a
// baseline, so no earlier value of it verifies.
func tokenQuotaLedgerMAC(key string, id int, granted, used, expiresAt int64) (string, error) {
	return authCacheMAC(getTokenCacheKey(key), struct {
		Id           int
		QuotaGranted int64
		UsedQuota    int64
		ExpiresAt    int64
	}{id, granted, used, expiresAt})
}

// userQuotaLedgerArgs is the state a user ledger write carries into its script.
// The numbers travel as already-formatted decimal strings, so the script can
// compare them exactly and write them back unchanged; Lua would hold them as
// doubles and lose the last digit near the wallet ceiling.
type userQuotaLedgerArgs struct {
	Amount       string `json:"amount"`
	Id           int    `json:"id"`
	Schema       int    `json:"schema"`
	AuthVersion  int64  `json:"authVersion"`
	Credited     string `json:"credited"`
	Spent        string `json:"spent"`
	NextCredited string `json:"nextCredited"`
	NextSpent    string `json:"nextSpent"`
	NextExpiry   string `json:"nextExpiry"`
	MAC          string `json:"mac"`
	NextMAC      string `json:"nextMAC"`
}

// tokenQuotaLedgerArgs is the state a token ledger write carries into its
// script.
type tokenQuotaLedgerArgs struct {
	Amount       string `json:"amount"`
	Id           int    `json:"id"`
	Granted      string `json:"granted"`
	Used         string `json:"used"`
	NextUsed     string `json:"nextUsed"`
	NextExpiry   string `json:"nextExpiry"`
	AccessedTime int64  `json:"accessedTime"`
	MAC          string `json:"mac"`
	NextMAC      string `json:"nextMAC"`
}

func evalLedgerScript(script string, key string, args any) (int, error) {
	encodedArgs, err := common.Marshal(args)
	if err != nil {
		return 0, err
	}
	return common.RDB.Eval(context.Background(), script, []string{key}, string(encodedArgs)).Int()
}

// ledgerDecimal formats a counter for a script argument. The scripts compare
// these strings character by character instead of converting them to numbers,
// because a Lua number is a double and a wallet counter can sit at 2^53-1,
// where one unit of difference disappears.
func ledgerDecimal(value int64) string {
	return strconv.FormatInt(value, 10)
}

type userQuotaLedger struct {
	id          int
	authVersion int64
	schema      int
	credited    int64
	spent       int64
	// expiresAt and mac are the signed expiry and signature the hash carried as
	// read. A write passes the mac and both counters back so the script proves
	// the caller verified this exact ledger, and signs the next expiry strictly
	// later.
	expiresAt int64
	mac       string
}

type tokenQuotaLedger struct {
	id        int
	granted   int64
	used      int64
	expiresAt int64
	mac       string
}

// quotaResultFromLua maps a script result to a cache result. region_pool.go's
// scripts report 1, 0 or -1; the quota ledger scripts report their own codes and
// are decoded at each call site so a retry can be told apart from a refusal.
func quotaResultFromLua(result int, err error) (cacheQuotaResult, error) {
	if err != nil {
		return cacheQuotaMiss, err
	}
	switch result {
	case 1:
		return cacheQuotaOK, nil
	case 0:
		return cacheQuotaInsufficient, nil
	default:
		return cacheQuotaMiss, nil
	}
}

// ledgerRefusalError explains a script result that reported the counters
// contradicting their signature. It is nil for every other result.
func ledgerRefusalError(result int) error {
	if result == -2 {
		return fmt.Errorf("%w: the quota counter contradicts its own signature", ErrQuotaLedgerUnverified)
	}
	return nil
}

// ledgerRefusalReason keeps the discard log informative when a script reported
// the refusal without an error of its own.
func ledgerRefusalReason(err error) string {
	if err == nil {
		return "does not match its quota ledger signature"
	}
	return err.Error()
}

// parseLedgerInt reads one integer field of a hash. The error it returns says
// what is wrong with the field and carries no sentinel, so each caller decides
// which refusal it answers with: an unverifiable ledger is discarded and
// answered from the row, while a hash whose layout is already known to be
// unspendable is refused outright (see requireSignedLayoutInt and
// requireSignedTokenLayoutInt).
func parseLedgerInt(fields map[string]string, name string) (int64, error) {
	raw, ok := fields[name]
	if !ok || raw == "" {
		return 0, fmt.Errorf("the hash carries no %s", name)
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s is not an integer", name)
	}
	return value, nil
}

// verifiedUserQuotaLedger reads the user hash and checks that its authority
// fields are covered by their signature. A user with no cached hash is a miss;
// a hash that cannot be verified is reported as such and never as a balance.
func verifiedUserQuotaLedger(userID int) (*userQuotaLedger, cacheQuotaResult, error) {
	if !common.RedisEnabled {
		return nil, cacheQuotaMiss, nil
	}
	fields, err := common.RDB.HGetAll(context.Background(), getUserCacheKey(userID)).Result()
	if err != nil {
		return nil, cacheQuotaMiss, err
	}
	if len(fields) == 0 {
		return nil, cacheQuotaMiss, nil
	}
	// The layout is decided by the ledger signature, not by the schema number and
	// not by the presence of the ledger fields. Every metadata write stamps
	// writeUserCache's schema on the hash while adding no ledger, so a live
	// pre-ledger hash reaches the current number the first time the user saves
	// anything; and cacheMAC zeroes the ledger fields before signing while the
	// decoder fills every field by name, so a writer holding only Redis access can
	// add a marker that no signature covers. Either test would let one unsigned
	// write spend from a hash whose balance was never signed.
	//
	// It is asked before any field is parsed, because every other answer has to
	// stay away from the database row: the reservation discards an *unverified
	// ledger* and answers it from the row, and under batch accumulation that row
	// predates the debit the accumulator still owes it. A hash whose own parse
	// failed used to take that route, so deleting one field handed the spend back.
	if !userLedgerFieldsCarryASignature(fields, userID) {
		// Typed apart from ErrQuotaLedgerUnverified on purpose: the reservation
		// below answers an unverified *ledger* from the database row, and that
		// answer is the pre-debit balance this check exists to keep unspendable.
		// A hash with no signed ledger is refused instead, and left in place so its
		// own TTL rebuilds it from the database.
		return nil, cacheQuotaUnverified, ErrPreLedgerHashCarriesNoSignature
	}
	// The signature covers the counters and the expiry only, so the fields it
	// leaves out can be deleted by a writer holding Redis access without breaking
	// it. They are read through requireSignedLayoutInt, which keeps that damage on
	// the refusal above instead of on the row.
	id, err := requireSignedLayoutInt(fields, "Id")
	if err != nil {
		return nil, cacheQuotaUnverified, err
	}
	if int(id) != userID {
		return nil, cacheQuotaUnverified, fmt.Errorf("%w: the hash belongs to user %d", ErrPreLedgerHashCarriesNoSignature, id)
	}
	schema, err := requireSignedLayoutInt(fields, "CacheSchema")
	if err != nil {
		return nil, cacheQuotaUnverified, err
	}
	authVersion, err := requireSignedLayoutInt(fields, "AuthVersion")
	if err != nil {
		return nil, cacheQuotaUnverified, err
	}
	if authVersion <= 0 {
		return nil, cacheQuotaUnverified, fmt.Errorf("%w: the hash carries no authentication version", ErrPreLedgerHashCarriesNoSignature)
	}
	credited, err := requireSignedLayoutInt(fields, "QuotaCredited")
	if err != nil {
		return nil, cacheQuotaUnverified, err
	}
	spent, err := requireSignedLayoutInt(fields, "QuotaSpent")
	if err != nil {
		return nil, cacheQuotaUnverified, err
	}
	expiresAt, err := requireSignedLayoutInt(fields, "QuotaLedgerExp")
	if err != nil {
		return nil, cacheQuotaUnverified, err
	}
	signed := UserBase{
		Id: userID, QuotaCredited: credited, QuotaSpent: spent,
		QuotaLedgerMAC: fields["QuotaLedgerMAC"], QuotaLedgerExp: expiresAt,
	}
	if _, err := signed.verifiedQuotaLedger(); err != nil {
		return nil, cacheQuotaUnverified, err
	}
	return &userQuotaLedger{
		id: userID, authVersion: authVersion, schema: int(schema),
		credited: credited, spent: spent,
		expiresAt: expiresAt, mac: signed.QuotaLedgerMAC,
	}, cacheQuotaOK, nil
}

// userLedgerFieldsCarryASignature reports whether the raw hash fields hold a
// ledger this build signed, without regarding the window. It answers the one
// question the reservation guard asks — is this the signed layout — so a field
// that does not parse counts as no signature rather than as an unverified
// ledger. The read path makes the same decision through carriesSignedLedger,
// and the window is left to verifiedQuotaLedger, which answers with the balance
// when it holds and reports the expiry when it does not.
func userLedgerFieldsCarryASignature(fields map[string]string, userID int) bool {
	credited, creditedErr := parseLedgerInt(fields, "QuotaCredited")
	spent, spentErr := parseLedgerInt(fields, "QuotaSpent")
	expiresAt, expiresErr := parseLedgerInt(fields, "QuotaLedgerExp")
	if creditedErr != nil || spentErr != nil || expiresErr != nil {
		return false
	}
	return UserBase{
		Id: userID, QuotaCredited: credited, QuotaSpent: spent,
		QuotaLedgerMAC: fields["QuotaLedgerMAC"], QuotaLedgerExp: expiresAt,
	}.carriesSignedLedger()
}

// requireSignedLayoutInt reads a field of a hash whose ledger signature already
// held. The signature covers the counters and the expiry, not Id, CacheSchema or
// AuthVersion, so a writer holding Redis access can delete or zero one of those
// and leave a verifiable ledger behind. Such a hash is not this build's layout
// any more, and the answer has to stay away from the database row for the same
// reason the pre-ledger refusal exists: under batch accumulation that row
// predates the debit the accumulator still owes it. The error is therefore
// ErrPreLedgerHashCarriesNoSignature, not ErrQuotaLedgerUnverified, whose
// callers discard the hash and reserve from the row.
func requireSignedLayoutInt(fields map[string]string, name string) (int64, error) {
	value, err := parseLedgerInt(fields, name)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrPreLedgerHashCarriesNoSignature, err)
	}
	return value, nil
}

func verifiedTokenQuotaLedger(id int, key string) (*tokenQuotaLedger, cacheQuotaResult, error) {
	if !common.RedisEnabled {
		return nil, cacheQuotaMiss, nil
	}
	fields, err := common.RDB.HGetAll(context.Background(), getTokenCacheKey(key)).Result()
	if err != nil {
		return nil, cacheQuotaMiss, err
	}
	if len(fields) == 0 {
		return nil, cacheQuotaMiss, nil
	}
	// Same question and same order as the user twin: the layout is decided by the
	// ledger signature, not by a non-empty marker, and it is asked before any
	// field is parsed so that damage to a signed field cannot take the
	// ErrQuotaLedgerUnverified route that discards the hash and reserves from the
	// database row. Under batch accumulation that row predates the debit the
	// accumulator still owes it, so a deleted field there handed the spend back.
	if !tokenQuotaLedgerFieldsCarryASignature(fields, id, key) {
		// A hash that still carries a QuotaLedgerMAC but fails the signature is
		// damaged: a field the signature covers was deleted or changed behind it.
		// Reported apart from the unsigned hash, because a rebuild would sign the
		// counters it finds and one of them is what was deleted; the read path keeps
		// answering such a hash from its mirror for the rest of its TTL. The
		// reservation treats both the same and refuses, never from the row.
		//
		// An unsigned hash is left in place too, but the next read republishes it:
		// the seed signs the counter the hash still holds, so a debit that lives
		// only in the ledger survives the repair.
		if fields["QuotaLedgerMAC"] != "" {
			return nil, cacheQuotaUnverified, ErrDamagedTokenQuotaLedger
		}
		return nil, cacheQuotaUnverified, ErrPreLedgerTokenHashCarriesNoSignature
	}
	cachedID, err := requireSignedTokenLayoutInt(fields, "Id")
	if err != nil {
		return nil, cacheQuotaUnverified, err
	}
	if int(cachedID) != id {
		return nil, cacheQuotaUnverified, fmt.Errorf("%w: the hash belongs to token %d", ErrPreLedgerTokenHashCarriesNoSignature, cachedID)
	}
	granted, err := requireSignedTokenLayoutInt(fields, "QuotaGranted")
	if err != nil {
		return nil, cacheQuotaUnverified, err
	}
	used, err := requireSignedTokenLayoutInt(fields, "UsedQuota")
	if err != nil {
		return nil, cacheQuotaUnverified, err
	}
	expiresAt, err := requireSignedTokenLayoutInt(fields, "QuotaLedgerExp")
	if err != nil {
		return nil, cacheQuotaUnverified, err
	}
	expectedMAC, err := tokenQuotaLedgerMAC(key, id, granted, used, expiresAt)
	if err != nil {
		return nil, cacheQuotaMiss, err
	}
	// The signature matched above, so the only way it fails here is the clock: a
	// genuine ledger whose window has closed. That stays an unverified *ledger*,
	// which the reservation answers from the row plus the accumulator's owed
	// delta, exactly as it did before the pre-parse refusal existed.
	if !validAuthCacheMAC(expectedMAC, fields["QuotaLedgerMAC"], expiresAt) {
		return nil, cacheQuotaUnverified, fmt.Errorf("%w: the token ledger signature does not match", ErrQuotaLedgerUnverified)
	}
	if granted < 0 {
		return nil, cacheQuotaUnverified, fmt.Errorf("%w: the token ledger counters contradict each other", ErrQuotaLedgerUnverified)
	}
	// used may be negative: IncreaseTokenQuota refunds a charge by lowering
	// used_quota, and a refund of a charge that never reached the row leaves the
	// counter below zero on a token that is still funded. granted cap and the
	// reserve script derive the remainder the same way either sign.
	return &tokenQuotaLedger{
		id: id, granted: granted, used: used,
		expiresAt: expiresAt, mac: fields["QuotaLedgerMAC"],
	}, cacheQuotaOK, nil
}

// tokenQuotaLedgerFieldsCarryASignature reports whether the raw token hash holds a
// ledger this build signed, without regarding the window. It is the token twin of
// userLedgerFieldsCarryASignature and answers the one question the reservation
// guard asks: is this the signed layout? A field that does not parse, or a MAC
// that does not match the counters, counts as no signature rather than as an
// unverified ledger, because the two are indistinguishable to a writer holding
// only Redis access and only the signed layout may be spent from. The clock is
// deliberately not consulted: an expired ledger is still this layout, and
// answering it as pre-ledger would send the caller away from the row-plus-
// accumulator answer it is entitled to.
func tokenQuotaLedgerFieldsCarryASignature(fields map[string]string, id int, key string) bool {
	if fields["QuotaLedgerMAC"] == "" {
		return false
	}
	granted, grantedErr := parseLedgerInt(fields, "QuotaGranted")
	used, usedErr := parseLedgerInt(fields, "UsedQuota")
	expiresAt, expiresErr := parseLedgerInt(fields, "QuotaLedgerExp")
	if grantedErr != nil || usedErr != nil || expiresErr != nil {
		return false
	}
	expected, err := tokenQuotaLedgerMAC(key, id, granted, used, expiresAt)
	if err != nil {
		return false
	}
	return hmac.Equal([]byte(expected), []byte(fields["QuotaLedgerMAC"]))
}

// requireSignedTokenLayoutInt reads a field of a token hash whose ledger signature
// already held. Only `Id` can reach it in a state it rejects: the signature covers
// every other field the reservation reads, so a damaged `QuotaGranted`,
// `UsedQuota` or `QuotaLedgerExp` fails `tokenQuotaLedgerFieldsCarryASignature`
// first and never gets here. `Id` is different because
// `tokenQuotaLedgerFieldsCarryASignature` rebuilds the MAC from the caller's id,
// so the stored `Id` is not compared there at all: deleting or zeroing it leaves
// a hash whose signature still matches the counters, and this read is the only
// check left. The answer still has to stay away from the database row, which
// under batch accumulation predates the debit the accumulator still owes it, so
// the error is ErrPreLedgerTokenHashCarriesNoSignature, not
// ErrQuotaLedgerUnverified, whose callers discard the hash and reserve from the
// row.
func requireSignedTokenLayoutInt(fields map[string]string, name string) (int64, error) {
	value, err := parseLedgerInt(fields, name)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrPreLedgerTokenHashCarriesNoSignature, err)
	}
	return value, nil
}
