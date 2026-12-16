package model

// The cached quota counters sit in a hash whose metadata MAC covers neither of
// them: they move on every spend, and signing them there would invalidate the
// whole hash on the first reservation. The spend authority is therefore a
// separate ledger with its own signature:
//
//	QuotaCredited  every quota credited into the hash since it was published
//	QuotaSpent     every quota reserved out of it
//
// The spendable balance is QuotaCredited - QuotaSpent, and Quota only mirrors
// it. The ledger MAC binds the user, both counters and the expiry. The
// authentication version and the schema number sit outside it: both move on
// writes that never touch the ledger (a password, 2FA or passkey change raises
// the version, and every metadata write stamps its own schema), so signing them
// would break a live ledger on the first such write, and the reservation would
// then have no signed ledger to spend from. The metadata MAC still covers the
// version, and the scripts below still compare both fields against the state the
// caller read.
//
// Signing the live counter is what makes a rollback impossible: every write
// signs the exact value it leaves behind, so no earlier value of QuotaSpent
// carries a signature that still matches. A writer holding only Redis access
// may move the counter to any number, and every number but the current one
// fails the MAC. There is no baseline field to sit above: a baseline that only
// advanced when the balance was exhausted let a partial spend be rolled back to
// it, and it also refused the refund of an exhausting reservation that failed
// to persist, because the reservation itself had just moved the baseline past
// the refund.
//
// Each write also proves the state it signs: it passes both the signature it
// verified and the counter it is about to write, and the script refuses any
// state that no longer matches either. A committed delta that lands between the
// read and the write therefore makes the script refuse and the caller retry,
// instead of publishing a signature that describes another hash.
//
// The counters are decimal strings and the scripts never do arithmetic on
// them: Lua numbers are doubles, and a sum near the wallet ceiling (2^53-1)
// silently loses its last digit. Go passes every limit already formatted, the
// scripts compare magnitudes digit by digit, and every increment runs through
// HINCRBY, which adds inside Redis's own int64 domain. A cap is enforced by
// applying the increment, comparing the exact counter Redis reported, and
// rolling it back when it does not fit, so the comparison and the write still
// happen in one script. A write also refuses to sign a counter other than the
// one Go signed, which catches an int64 overflow on the Go side as well. The
// mirror is then rewritten from the exact counters instead of incremented, so
// it can never keep an offset a forger gave it.
const quotaLedgerLuaHelpers = `
local function magnitude(raw)
  if raw == nil then return nil end
  local sign, digits = string.match(raw, '^(%-?)(%d+)$')
  if sign == nil or #digits > 19 then return nil end
  if #digits > 1 and string.sub(digits, 1, 1) == '0' then return nil end
  return sign, digits
end
local function compareMagnitude(left, right)
  if #left ~= #right then return #left < #right and -1 or 1 end
  if left == right then return 0 end
  return left < right and -1 or 1
end
local function positiveMagnitude(raw)
  local sign, digits = magnitude(raw)
  if sign == nil or sign == '-' or digits == '0' then return nil end
  return digits
end
local function rollback(key, field, amount)
  redis.call('HINCRBY', key, field, '-' .. amount)
end
local function unsubtract(key, field, amount)
  redis.call('HINCRBY', key, field, amount)
end
-- subtractSigned derives a mirror from a counter whose sign is already known
-- good. A negative counter adds to the mirror instead of subtracting from it,
-- because HINCRBY has no "--5".
local function subtractSigned(key, field, raw)
  local sign, digits = magnitude(raw)
  if sign == nil or digits == '0' then return end
  if sign == '-' then
    redis.call('HINCRBY', key, field, digits)
  else
    redis.call('HINCRBY', key, field, '-' .. digits)
  end
end
local function mirrorFrom(key, mirror, total, used)
  redis.call('HSET', key, mirror, redis.call('HGET', key, total))
  -- HINCRBY has no "-0", and subtracting zero adds nothing, so a zero counter
  -- is left alone instead of subtracted.
  subtractSigned(key, mirror, redis.call('HGET', key, used) or '0')
end
`

const userQuotaLedgerScriptHeader = quotaLedgerLuaHelpers + `
local args = cjson.decode(ARGV[1])
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= args.id
  or tonumber(redis.call('HGET', KEYS[1], 'CacheSchema') or '0') ~= args.schema
  or tonumber(redis.call('HGET', KEYS[1], 'AuthVersion') or '0') ~= args.authVersion then
  return -1
end
local credited = redis.call('HGET', KEYS[1], 'QuotaCredited')
local spent = redis.call('HGET', KEYS[1], 'QuotaSpent')
local expiry = redis.call('HGET', KEYS[1], 'QuotaLedgerExp')
local creditedSign, creditedDigits = magnitude(credited)
local spentSign, spentDigits = magnitude(spent)
local expirySign, expiryDigits = magnitude(expiry)
-- credited may be negative and spent may exceed it: a wallet holds a debt, and
-- the difference is the balance either way. Neither counter may be negative, so
-- no write can hand out quota by un-spending below zero.
if creditedSign == nil or spentSign == nil or expirySign == nil
  or spentSign == '-' or expirySign == '-' then
  return -2
end
-- The caller verified this exact state and signed the counter it is about to
-- write. Both halves are compared, so a spend that landed since the read is a
-- refusal rather than a write that signs a state nobody checked.
if (redis.call('HGET', KEYS[1], 'QuotaLedgerMAC') or '') ~= args.mac
  or credited ~= args.credited or spent ~= args.spent then
  return -1
end
local amountDigits = positiveMagnitude(args.amount)
if amountDigits == nil then
  return -1
end
local function advancesExpiry()
  return compareMagnitude(args.nextExpiry, expiryDigits) > 0
end
local function rebalance()
  mirrorFrom(KEYS[1], 'Quota', 'QuotaCredited', 'QuotaSpent')
end
-- sign publishes the state the caller signed: the counter has to be exactly the
-- value the caller's next MAC covers, or the write is undone and reported
-- stale. An int64 overflow on the Go side shows up here as a mismatch. undo is
-- the HINCRBY amount that reverses the write just made.
local function sign(field, undo)
  if redis.call('HGET', KEYS[1], field) ~= args.nextSpent then
    redis.call('HINCRBY', KEYS[1], field, undo)
    return false
  end
  rebalance()
  redis.call('HSET', KEYS[1], 'QuotaLedgerMAC', args.nextMAC, 'QuotaLedgerExp', args.nextExpiry)
  -- The hash must not outlive the signature that makes its counters spendable.
  -- Every write renews both, so a live hash always carries a live ledger; a
  -- key whose signature has expired is gone, and the next read rebuilds it from
  -- a row the accumulator has already flushed (the window is a multiple of the
  -- batch interval).
  redis.call('PEXPIREAT', KEYS[1], args.nextExpiry)
  return true
end
`

const userQuotaReserveScript = userQuotaLedgerScriptHeader + `
if not advancesExpiry() then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'QuotaSpent', amountDigits)
local after = redis.call('HGET', KEYS[1], 'QuotaSpent')
local afterSign, afterDigits = magnitude(after)
-- spent + amount <= credited, read back from the counter Redis actually holds.
-- A negative credited is a wallet in debt: it can pay for nothing.
if afterSign == nil or afterSign == '-' or creditedSign == '-'
  or compareMagnitude(afterDigits, creditedDigits) > 0 then
  rollback(KEYS[1], 'QuotaSpent', amountDigits)
  return 0
end
if not sign('QuotaSpent', '-' .. amountDigits) then
  return -1
end
return 1`

// userQuotaDeltaScript applies a committed spend to the counter. It does not
// bound the spend by the signed total: the database already committed this
// delta, and refusing it would leave the cached balance above the committed
// one. A debit balance is representable, so spent may pass credited.
const userQuotaDeltaScript = userQuotaLedgerScriptHeader + `
if not advancesExpiry() then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'QuotaSpent', amountDigits)
if not sign('QuotaSpent', '-' .. amountDigits) then
  return -1
end
return 1`

// userQuotaReleaseScript returns a reservation this process took but could not
// persist. It moves the counter back and re-signs; it is not a credit, so the
// signed total is untouched and a release can never widen what the wallet may
// spend.
const userQuotaReleaseScript = userQuotaLedgerScriptHeader + `
if not advancesExpiry() then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'QuotaSpent', '-' .. amountDigits)
local after = redis.call('HGET', KEYS[1], 'QuotaSpent')
local afterSign, _ = magnitude(after)
if afterSign == nil or afterSign == '-' then
  unsubtract(KEYS[1], 'QuotaSpent', amountDigits)
  return -3
end
if not sign('QuotaSpent', amountDigits) then
  return -1
end
return 1`

// userQuotaCreditScript credits quota and re-signs the ledger. It applies only
// while the hash still carries the counter the caller verified, so a concurrent
// spend makes the attempt stale and the caller retries instead of publishing a
// signature that describes another ledger.
const userQuotaCreditScript = userQuotaLedgerScriptHeader + `
if not advancesExpiry() then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'QuotaCredited', amountDigits)
-- The caller signed the total it computed; the increment has to reproduce it
-- exactly, or the signature written below would describe another ledger.
if redis.call('HGET', KEYS[1], 'QuotaCredited') ~= args.nextCredited then
  rollback(KEYS[1], 'QuotaCredited', amountDigits)
  return -1
end
rebalance()
redis.call('HSET', KEYS[1], 'QuotaLedgerMAC', args.nextMAC, 'QuotaLedgerExp', args.nextExpiry)
return 1`

// userQuotaLedgerSeedScript publishes a ledger for a hash that has none. Only a
// database snapshot may seed one, so the credited total comes from the snapshot
// and the script refuses to run when the hash is already signed. The total is
// written as the exact decimal Go formatted, because Lua would round it to a
// double.
const userQuotaLedgerSeedScript = quotaLedgerLuaHelpers + userQuotaLedgerSeedTail

// userQuotaLedgerSeedTail is the seed's own statements, kept apart from the
// helpers every ledger script shares so a test can hold the shape this build
// writes to what real Redis accepts.
const userQuotaLedgerSeedTail = `
if redis.call('HEXISTS', KEYS[1], 'QuotaLedgerMAC') == 1 then
  return 0
end
local args = cjson.decode(ARGV[1])
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= args.id
  or tonumber(redis.call('HGET', KEYS[1], 'CacheSchema') or '0') ~= args.schema
  or tonumber(redis.call('HGET', KEYS[1], 'AuthVersion') or '0') ~= args.authVersion then
  return -1
end
if magnitude(args.credited) == nil or magnitude(args.spent) == nil
  or magnitude(args.nextExpiry) == nil then
  return -1
end
-- credited and spent reproduce the balance the wallet holds, which is the row
-- once the debit the accumulator still owes it is taken into account. The
-- mirror Quota is derived from them rather than written from the row, because
-- the row lags under batch accumulation. It runs through mirrorFrom, so a zero
-- spent counter is skipped instead of subtracted: HINCRBY has no "-0", and a
-- real Redis answers "ERR value is not an integer or out of range" for it after
-- the HSET above has already landed. miniredis accepts "-0", so only a runtime
-- that checks the increment rejects the concatenated form.
redis.call('HSET', KEYS[1], 'QuotaCredited', args.credited, 'QuotaSpent', args.spent,
  'QuotaLedgerExp', args.nextExpiry, 'QuotaLedgerMAC', args.nextMAC)
mirrorFrom(KEYS[1], 'Quota', 'QuotaCredited', 'QuotaSpent')
return 1`

// The token ledger mirrors the user one on the token hash: QuotaGranted and the
// live UsedQuota are signed, and RemainQuota only mirrors
// QuotaGranted - UsedQuota. The token key is part of the MAC, so a signature
// cannot be replayed onto another token.
const tokenQuotaLedgerScriptHeader = quotaLedgerLuaHelpers + `
local args = cjson.decode(ARGV[1])
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= args.id then
  return -1
end
local granted = redis.call('HGET', KEYS[1], 'QuotaGranted')
local used = redis.call('HGET', KEYS[1], 'UsedQuota')
local expiry = redis.call('HGET', KEYS[1], 'QuotaLedgerExp')
local grantedSign, grantedDigits = magnitude(granted)
local usedSign, usedDigits = magnitude(used)
local expirySign, expiryDigits = magnitude(expiry)
-- granted may not be negative, because nothing credits a token beyond what its
-- row holds. used may be: IncreaseTokenQuota refunds a charge by lowering
-- used_quota, and refunding one that never reached the row leaves a negative
-- counter on a token that is still funded (remain 100 with used -5 means the
-- token holds 100). The remainder is granted - used either way, so the mirror
-- is derived from the sign rather than by subtracting a possibly negative
-- string.
if grantedSign == nil or usedSign == nil or expirySign == nil
  or grantedSign == '-' or expirySign == '-' then
  return -2
end
-- As on the user side, the caller signed the counter it is about to write, and
-- a spend that landed since the read is a refusal.
if (redis.call('HGET', KEYS[1], 'QuotaLedgerMAC') or '') ~= args.mac
  or granted ~= args.granted or used ~= args.used then
  return -1
end
local amountDigits = positiveMagnitude(args.amount)
if amountDigits == nil then
  return -1
end
local function advancesExpiry()
  return compareMagnitude(args.nextExpiry, expiryDigits) > 0
end
local function rebalance()
  mirrorFrom(KEYS[1], 'RemainQuota', 'QuotaGranted', 'UsedQuota')
end
-- sign publishes the counter the caller signed; a mismatch is undone and
-- reported stale, as on the user side.
local function sign(field, amount)
  if redis.call('HGET', KEYS[1], field) ~= args.nextUsed then
    unsubtract(KEYS[1], field, amount)
    return false
  end
  rebalance()
  redis.call('HSET', KEYS[1], 'AccessedTime', args.accessedTime,
    'QuotaLedgerMAC', args.nextMAC, 'QuotaLedgerExp', args.nextExpiry)
  -- As on the user side, the hash lives exactly as long as the signature that
  -- makes its counters spendable.
  redis.call('PEXPIREAT', KEYS[1], args.nextExpiry)
  return true
end
`

const tokenQuotaReserveScript = tokenQuotaLedgerScriptHeader + `
if not advancesExpiry() then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'UsedQuota', amountDigits)
local after = redis.call('HGET', KEYS[1], 'UsedQuota')
local afterSign, afterDigits = magnitude(after)
-- A negative counter is a token that holds more than its signed total, which
-- the header accepts and the seed signs, so a spend that lands inside that
-- region is not a refusal. Only an unparseable counter and a spend that passes
-- the signed total are; the former is damage, the latter is an empty token.
if afterSign == nil or compareMagnitude(afterDigits, grantedDigits) > 0 then
  rollback(KEYS[1], 'UsedQuota', amountDigits)
  return 0
end
if not sign('UsedQuota', '-' .. amountDigits) then
  return -1
end
return 1`

// tokenQuotaDeltaScript applies a committed spend to the counter. As on the
// user side it does not bound the spend by the signed total: the delta is
// already committed, and a debit remainder is representable.
const tokenQuotaDeltaScript = tokenQuotaLedgerScriptHeader + `
if not advancesExpiry() then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'UsedQuota', amountDigits)
if not sign('UsedQuota', '-' .. amountDigits) then
  return -1
end
return 1`

// tokenQuotaReleaseScript returns quota the commit recorded as unspent. The
// token hash has no credit path: IncreaseTokenQuota moves quota from the used
// counter back to the remainder, so the granted total never changes.
//
// The counter may pass below zero here, and that is the compensation path's
// normal case rather than a fault: a token seeded from a row whose used counter
// was negative releases back into a negative counter. Refusing it reported the
// reserve's own compensation as failed, so a reservation that had already been
// rolled back stayed charged. The mirror follows the sign through subtractSigned.
const tokenQuotaReleaseScript = tokenQuotaLedgerScriptHeader + `
if not advancesExpiry() then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'UsedQuota', '-' .. amountDigits)
local after = redis.call('HGET', KEYS[1], 'UsedQuota')
local afterSign, _ = magnitude(after)
if afterSign == nil then
  unsubtract(KEYS[1], 'UsedQuota', amountDigits)
  return -3
end
if not sign('UsedQuota', amountDigits) then
  return -1
end
return 1`
