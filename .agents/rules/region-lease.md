# Region Quota Leases

Per-region wallet quota leases and the processes that grant, report and fold spend. Code: `model/region_pool.go`, `model/quota_reserve.go`, `model/user.go`, `model/user_cache.go`, `model/main.go`, `service/region_pool.go`, `controller/region_pool.go`, `pkg/metrics/region_pool.go`.

## Enablement and lease accounting

- `REGION_LEASE_ENABLED` enables leases; `REGION` alone only labels the instance.
- Token quota is a per-token cap, not money, so it stays on shared Redis accounting.
- Region mode turns the trust bypass off. Spending never falls back to the database row: `reserveRegionQuota` draws only from the lease.
- Reading a balance is separate from spending it. `GetUserQuota` answers the shared wallet (signed ledger, then the row); it must not answer from a lease. A lease that has not been granted yet reads as zero, and a zero balance refuses the request before `spendRegionLease` can ask the admin for one, so answering from the lease deadlocks the only path that would fill it.
- `GetUserSpendableQuota` is the one read that returns the lease remainder in region mode. It gates only a path that admits the request and charges it at settlement (Midjourney) and describes a refusal; everything that pre-consumes gates on `GetUserQuota`.
- Local lease only: `Available = Granted − Reported − localSpent`, with `Σ outstanding ≤ central balance`. A dry spend asks the admin for another chunk.
- `outstanding` is derived, not accumulated. `reconcileRegionOutstanding` rewrites `pool:<type>:<id>:outstanding` as `Σ (Granted − Reported)` over the regions `pool:regions` names, and `GrantRegionLease` calls it before every grant; the grant script then spends from that total. It used to be a counter only grants raised, so each reported batch narrowed the free room twice: `ReportRegionBatch` moved `Reported` and the wallet, and nothing lowered the total. Once reported spend passed the wallet the room stayed negative and the admin refused every top-up — the user was refused for lack of quota while the wallet row still held quota. Do not make it a hand-kept counter again; a stale total blocks one grant and the next one repairs it.
- A wallet refusal describes the balance it was refused against: `insufficientWalletError` reports `GetUserSpendableQuota` (the lease remainder), not the wallet row.
- Spend reports `TotalSpent − LastReported`. A batch is keyed by `(region, subject type, subject id, seq)` in `region_quota_events`; folding it stamps `applied_at` instead of deleting the row, so a region that re-delivers a batch whose acknowledgement it never saw is a no-op rather than a second charge. The row is the deduplication record and must stay.
- A grant writes the whole lease hash when it is absent. `region:<region>:<type>:<id>` must carry `Available`, `TotalSpent`, `LastReported`, `Granted` and `Epoch`; a hash missing `TotalSpent` makes the report script answer "nothing to report" and freezes that subject's reporting. `Granted` mirrors the pool key's cumulative grant, because a claw-back subtracts `LastReported` from it; two out-of-order grants may reach the script, so it keeps the larger total.
- `region:<region>:active` marks subjects that spent; `region:<region>:dirty` those needing a top-up.

## Shared-Redis ledger signature

The non-region path signs `Id`, `QuotaCredited`, `QuotaSpent` and the expiry. `AuthVersion` and `CacheSchema` stay outside the MAC: `IncrementUserAuthVersionWithTx` (password, 2FA, passkey) and `writeUserCache` (every metadata write) change them without touching the ledger, so signing either breaks a live ledger and sends the next reservation to the pre-debit row. The metadata MAC still covers the version and scripts compare both with the caller's state, so neither is forgeable.

- Layout comes from the signature alone (`carriesSignedLedger` on read, `userLedgerFieldsCarryASignature` on reservation), never `CacheSchema` or a non-empty `QuotaLedgerMAC`, which a Redis-only writer can set. The reservation checks before parsing; later fields pass `requireSignedLayoutInt`.
- A hash missing `Id`, `CacheSchema`, `AuthVersion`, `QuotaCredited`, `QuotaSpent` or `QuotaLedgerExp`, or with zeroed `Id`/`AuthVersion`, is refused rather than parsed into a miss, since `ErrQuotaLedgerUnverified` would reserve from the pre-debit row (`TestReserveRefusesASignedLedgerWithADeletedField`). A zeroed `CacheSchema` is not refused; that hash still spends from the signed ledger, never the row.
- No signed ledger: `ErrPreLedgerHashCarriesNoSignature`; only the read path rebuilds it, signing the accumulator's balance.

## Token ledger mirror

`tokenQuotaLedgerMAC` signs `Id`, `QuotaGranted`, `UsedQuota` and the expiry — every field a token reservation reads. The stored `Id` is the one unsigned layout field: `tokenQuotaLedgerFieldsCarryASignature` rebuilds the MAC from the caller's `id`, so `HSET Id 0` passes layout and only `cachedId != id` rejects it. The `CacheSchema` caveat is user-side only.

- Same rule before any parse, then `requireSignedTokenLayoutInt`; `reserveTokenQuotaCached` and `TryReserveTokenQuota` refuse damaged or unsigned hashes with `ErrPreLedgerTokenHashCarriesNoSignature` instead of reading the row (`TestTokenReserveRefusesASignedLedgerWithADeletedField`, `TestTokenReserveRefusesAHashWithNoSignedLedger`).
- `UsedQuota` may be negative: `IncreaseTokenQuota` refunds by lowering `used_quota`, so a refund never reaching the row leaves remain 100 with used −5, and the seed signs that counter (`TestTokenWithANegativeUsedCounterIsSpendableAfterARepublish`, `TestTokenReleaseBelowAZeroCounterStillCompensates`).
- Both write scripts accept that sign; header-only acceptance made a token holding 100 refuse a reservation of 1 and accept 5. `tokenQuotaReserveScript` refuses only an unparseable counter or a spend past `QuotaGranted`; `tokenQuotaReleaseScript` only an unparseable counter, so a compensation release returns `cacheQuotaOK`, not `-3`.

## Token read path and repair

- No `QuotaLedgerMAC`: `cacheGetTokenByKey` reports stale, `GetTokenByKey` reloads the row, `cacheInitToken` republishes, and the read answers from the republished ledger, not the pre-debit counters (`TestTokenReadRepairsASignedLedgerWithADeletedSignature`).
- MAC present but a covered field lost: `ErrDamagedTokenQuotaLedger` (wrapping `ErrPreLedgerTokenHashCarriesNoSignature`), not republished; the seed signs only MAC-less hashes, so the mirror answer stands until the TTL ends.
- Bounded by `granted := remain + used` in `cacheInitToken` plus the seed's `HGET UsedQuota == args.seed.used`, so a writer's worst case equals deleting the key: `HDEL QuotaLedgerMAC` signs `granted` 100 and answers 40; with `HSET UsedQuota 0` signs 100 and answers 100; `HSET RemainQuota 1000000` still signs 100; `DEL` matches.
- A landing repair renews the hash to its signature's window; a declining one leaves the TTL (`TestARepairedTokenHashOutlivesTheRowCatchingUp`, `TestDamageTokenHashKeepsItsOwnTTLSoTheRowCanCatchUp`).
- A genuine signature past its window answers from the row plus the accumulator's owed delta; `expireSignedTokenLedger` builds that state.
- `cacheInitToken` fills a fresh `UsedQuota` from `args.seed.used`, the snapshot raised by the delta the accumulator owes, not the snapshot value; the row value made the seed decline and publish an unsigned hash, refused until its TTL, then seeded from the flushed row.

## Region pool processes

- Proxy reports every 15 seconds, persisting the batch first; admin tops up leases every 60 seconds and folds reported spend into the central balance every 30 seconds.
- The report endpoint answers 204 No Content; the reporter accepts any 2xx. A success check that only accepted 200 treated every report as failed, left the batch pending, and re-sent it forever.
- `/api/internal/region/lease` and `/api/internal/region/report` require `X-Region-Token` (`REGION_INTERNAL_TOKEN`) and register only with `REGION` set.
- `newapi_region_pool_*` exports available, outstanding, unreported, exhausted, grants, reports and report lag.
