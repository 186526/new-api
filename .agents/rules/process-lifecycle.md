# Process Lifecycle Rules

Role split and graceful shutdown for the Go binary. Touched by `common/constants.go`, `common/init.go`, `router/api-router.go`, `router/main.go`, `router/relay-router.go`, `main.go`, `middleware/draining.go`, `model/utils.go`, and `service/billing_session.go`.

## Role split

- `SERVER_ROLE` is `all` (default), `admin`, or `proxy`. `REGION` names the region a proxy serves.
- The admin registers every route except the relay routes. A proxy registers the public `/api` routes and the relay routes, and answers everything else with the relay 404.
- Relay-only background work (quota data, perf metrics) runs on a proxy. Management loops run on the admin: channel refresh, Command Code, Antigravity, Mistral, subscription reset, credential refresh, auth cleanup.
- A proxy without `REGION`, or an unknown role, stops at startup.

## Shutdown sequence

On SIGTERM:

- The process marks itself draining and `/healthz` answers 503 so the pod leaves the Service endpoints.
- New relay requests are refused with 503 while requests already in flight keep running.
- The listener closes after `SHUTDOWN_DRAIN_DELAY_SECONDS` (default 10), with `SHUTDOWN_TIMEOUT_SECONDS` (default 120) to finish them.
- The deployment probes `/healthz` for readiness and sets a 300-second grace period.

After `Shutdown` returns, `main.go` first calls `model.WaitDetachedQuotaWork` and only then `model.FlushBatchUpdates` when `BATCH_UPDATE_ENABLED` is on. The order MUST NOT be reversed. The instance reporter then cancels and joins its loop before removing its own row, with one 5-second budget for the join and unregister.

System Info uses `POD_UID` as the instance key and displays `POD_NAME` and `POD_HOST_NODE_NAME` from the Downward API. This does not change the global `NodeName`. Unregister matches the process ID as well as the instance key. Admin/all deletes expired temporary rows every 30 seconds; their default lifetime is 180 seconds (`SYSTEM_INSTANCE_AUTO_EXPIRE_SECONDS`). Manual bulk cleanup calls `DELETE /api/system-info/expired-instances` and only deletes rows whose positive expiry has elapsed. The dashboard does not fall back when an older backend lacks this route. The current server keeps `DELETE /api/system-info/stale-instances` as a compatibility alias with the same restricted behavior, but older backends used the last heartbeat for that route. Rows without an expiry can still be reviewed and deleted individually once stale. `SYSTEM_INSTANCE_REPORTER_ENABLED=false` stops this server's heartbeat but does not stop cleanup or scheduled tasks. Upgrade the migration-running admin before proxies use the new instance columns.

## Why the refund wait comes first

- The wait covers goroutines that queue a delta after the request that started them has returned. This is how `BillingSession.Refund` credits a failed request: it marks the session refunded and returns, and its goroutine calls `IncreaseUserQuota`/`IncreaseTokenQuota` a scheduling delay later.
- `Refund` registers that goroutine through `model.GoDetachedQuotaWork`, so a shutdown that flushed first would drop the queued token-quota refund and the matching usage counters — a failed request would still spend the user's token budget.
- On the deployed proxy the wallet is not on this path: it runs `REGION_LEASE_ENABLED=true` (`deploys/31-new-api-proxy.yaml:91`), and while `RegionEnabled()` is true `IncreaseUserQuota`, `DecreaseUserQuota`, and `TryReserveUserQuota` enter the region lease before they can reach `addNewRecord`. The wallet exposure at shutdown is therefore the region-lease refund race, which this wait covers (the whole `Refund` closure is tracked) and the flush does not.
- The wait is bounded by `SHUTDOWN_REFUND_WAIT_SECONDS` (default 10, an inner bound inside the deployment's 240 s drain budget). On expiry it logs the pending count and the flush still runs.

## Flush contents and logging

- The flush writes the quota deltas queued before it on the routes the server waits for.
- It logs one line per accumulator that held data: `batch update flush wrote <accepted> of <drained> entries of <name>, total delta <delta>`, and one line when there was nothing to write.
- The accepted count comes from the write itself: `updateChannelUsedQuota` and `updateUserQuotaUsedQuotaAndRequestCount` return `gorm.ErrRecordNotFound` when `RowsAffected != 1` (a deleted channel or user), and `increaseTokenQuota` already did. A drained delta no row accepted therefore shows as accepted fewer than drained rather than as written.
- The reported total saturates at the int64 extremes instead of wrapping, because `addNewRecord` saturates one id at the int extremes and two such ids would otherwise sum to a small negative number.
- It drains this process's accumulator only. Two replicas keep separate maps, so flushing one replica writes its own deltas and leaves the peer's to that peer's ticker. Because all three write paths are relative SQL increments, a flush and a peer's ticker never overwrite each other.
- The periodic ticker and the shutdown flush share `batchUpdateFlushLock`, held across both the drain and the write, so the flush cannot return while the ticker is still writing a batch it already drained.

## Outside the guarantee

Two cases sit outside the flush guarantee, and in both a delta queued after the flush is lost:

- A `Shutdown` timeout leaves a handler free to queue one.
- A hijacked WebSocket relay (`RelayFormatOpenAIRealtime` and the responses WebSocket route) is neither closed nor awaited by `net/http` and settles its quota at session end from that hijacked goroutine. Such a session can also call `Refund` after the wait returned, which the wait does not cover because it only awaits what was already running.

An ordinary failed request, the case that used to leave a debit written and its credit dropped, is no longer in that set.

## Error log persistence

`ERROR_LOG_ENABLED` decides whether a failed relay attempt also writes a row to the `logs` table. It is off by default, so a deployment that never sets it keeps server logs only.

- `common/init.go:225` reads the variable into `constant.ErrorLogEnabled` with `GetEnvOrDefaultBool("ERROR_LOG_ENABLED", false)`. The deployed admin and proxy manifests set it to `"true"`.
- `constant.ErrorLogEnabled` has one read site: the branch at `service/relay_error.go:126`, `constant.ErrorLogEnabled && types.IsRecordErrorLog(err)`. That branch calls `model.RecordErrorLog`, which stores `Type: LogTypeError` (`model/log.go:89`, value 5) with `request_path`, `error_type`, `error_code`, and `status_code` in `other`.
- A 502 from an upstream that answers with an unreadable body stores `error_type="openai_error"`, `error_code="bad_response_status_code"`, `status_code=502`, and `request_path` equal to the client's path; `content` holds the masked message prefixed with `status_code=502, `.
- `types.IsRecordErrorLog` returns true unless the error carries `ErrOptionWithNoRecordErrorLog()`, so an error the relay raises to skip the log is skipped even with the flag on.
- The flag does NOT gate the stderr line at `service/relay_error.go:114`. `logger.LogError` writes `[ERR] channel error (channel #<id>, status code: <code>): ...` to `gin.DefaultErrorWriter` unconditionally, so `kubectl logs` shows every error that reaches `ProcessChannelError` whether or not the flag is set. A `[ERR] channel error` line therefore proves only that the request failed.
- Two server-log lines and the table row separate the states after that. `model.RecordErrorLog` writes `record error log:` at `model/log.go:281` before it calls `createLog` at `model/log.go:319`, so that line proves the flag is on and the insert was attempted, not that it succeeded. An insert failure writes `failed to record log:` at `model/log.go:321` immediately after. Only a row in the `logs` table proves the error was persisted, and the two lines together tell a failed insert from a disabled flag.
- `service/relay_error.go:123` returns before the write when `webSearchGroupPolicyContract` matches the path — `/v1/tools/search`, `/v1/tools/fetch`, `/v1/alpha/search`, `/moonshot.service/v1/search`, and `/moonshot.service/v1/fetch` — because those routes write one final usage observation instead. A `getChannel` failure at `controller/relay.go:191` logs `channelErr.Error()` alone and never calls `ProcessChannelError`, so it produces neither the `channel #` form of the stderr line nor a row.

## Mistral balance loop

`main` starts the loop with `go controller.StartMistralBalanceRefresh(controller.MistralBalanceRefreshInterval)` under `common.RunsAdmin()`, and does not wait for it at shutdown: the same shape as the Command Code and Antigravity loops, with no context and no join. A tick still running when the process exits is dropped, which costs at most that tick's balance writes; the next process refreshes every Mistral channel as soon as it starts.

- `StartMistralBalanceRefresh` refreshes once before starting its ticker, so a restarted pod does not publish an old balance until the first tick, and a non-positive interval returns without starting anything.
- `refreshMistralChannelBalances` reads every `type=42` channel from `model.GetAllChannels(0, 0, true, false)` and sleeps `common.RequestInterval` between channels. Neither that sleep nor an in-flight request observes a shutdown, so the process can exit in the middle of a tick.
- The loop writes each channel balance directly through `updateChannelMistralBalance`, not through the batch accumulator the shutdown flush drains, so dropping a tick loses no queued delta.
- The interval is `5 * time.Minute` and `mistralQuotaTimeout` is `30 * time.Second`, so the worst lag is 330 seconds, inside the 600-second `NewAPIUpstreamQuotaStale` threshold in the parent repository's `monitoring/new-api-alerts.yml`.
