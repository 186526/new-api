# AGENTS.md — New API fork conventions

## What this repository is

New API is a self-hosted AI gateway. It exposes OpenAI Chat Completions, OpenAI Responses, Anthropic Messages, Gemini `generateContent`, embeddings, rerank, image, audio and asynchronous task endpoints, plus hosted web search/fetch, the TypeSafe System One contract and a Streamable HTTP MCP endpoint, and forwards each request to an upstream provider. Upstreams are modelled as **channels** (integer type in `constant/channel.go`, adapter package under `relay/channel/`); callers authenticate with an **API key** (`sk-...`, called a token) that belongs to a user, a group and a model allowlist; users hold **quota** in a wallet and every relayed request is pre-charged, settled and refunded through one billing session.

This tree is a self-hosted fork of `QuantumNous/new-api` (remote `upstream`) deployed for `llm.real186526.cn`. Upstream is a read-only reference; only selected features are cherry-picked. The fork-maintenance and release rules at the end of this file are part of the project contract.

Languages: Go backend with English comments; React/TypeScript dashboard. The frontend conventions (`web/AGENTS.md`) and several fork design notes (`docs/*.md`) are written in Chinese; the backend rule files are English. Backend user-facing messages are localized through go-i18n (zh-CN, zh-TW, en); the dashboard has seven locales (en, zh, zh-TW, fr, ja, ru, vi). Keep each subsystem's existing language.

## Repository map

| Path | Responsibility |
| --- | --- |
| `main.go` | process entry: env, DB, Redis, caches, background loops, Gin engine, drain and shutdown |
| `common/` | env parsing, global values, Redis, quota math, body storage, crypto, SSRF, trusted proxies, localized log text |
| `constant/` | channel types, API types, endpoint types, relay modes, cache keys, task platforms |
| `types/`, `dto/` | host-side price data, generic maps and sets, task artifacts, channel constraint filters, and the task/video/plugin DTOs; protocol DTOs and the `*types.NewAPIError` error type live in `relaykit/dto` and `relaykit/types` |
| `model/` | GORM models and persistence: channels, tokens, users, options, logs, quota ledgers, pricing, tasks |
| `controller/` | HTTP handlers; `controller/relay.go` is the relay retry loop, `controller/channel-*.go` the channel admin surface |
| `middleware/` | auth, rate limits, distributor (channel selection), CORS, gzip, redaction, draining |
| `relay/` | relay core: per-format handlers, `relay/channel/*` adapters, billing, stream status, cross-protocol glue |
| `relaykit/` | **separate Go module** (`github.com/QuantumNous/new-api/relaykit`): DTOs and conversion between Chat, Responses, Claude and Gemini |
| `tokenkit/` | **separate Go module** (`github.com/QuantumNous/new-api/tokenkit`): token counting without calling upstreams |
| `service/` | business logic: billing sessions, channel selection, websearch, authz (casbin), task polling, MCP |
| `setting/` | DB-backed option groups registered with `setting/config` (`billing_setting`, `ratio_setting`, `operation_setting`, ...) |
| `router/` | route registration per surface; `router/main.go` composes them |
| `pkg/` | self-contained packages: `metrics`, `perf_metrics`, `jsplugin`, `billingexpr`, `toolcatalog`, `cachex`, `wsmanager`, `ionet` |
| `plugins/tasks/` | embedded JavaScript task plugins (`plugin.js` per provider) loaded by `plugins/embed.go` into `pkg/jsplugin` |
| `web/` | React dashboard; read `web/AGENTS.md` before editing it |
| `electron/` | Electron desktop wrapper around the Go binary |
| `docs/` | design notes, `docs/plugin-api/v1.md` (task plugin contract), `docs/openapi/*.json` |
| `.agents/rules/` | mandatory domain rule files; `.agents/skills/` project skills; `.agents/github/` agent issue/PR bodies |
| `e2e/` | end-to-end test of the task-plugin batch/artifact chain |

## Build and test

Prerequisites: Go 1.26.10 (`go.mod`), Bun 1.4.4 (`packageManager` in `web/package.json`), and Node (`web/.node-version` pins 24.10.0) for the Node-based scripts under `web/scripts/`.

Backend, from the repository root:

```bash
go build ./...                        # package main embeds web/dist, so that tree must exist
go build -tags no_web_assets ./...    # same build without the embedded dashboard
go vet ./...
make test                             # GOWORK=off go test ./... in root, relaykit/ and tokenkit/
go test ./relay/...                   # one package or subtree while iterating
go test -race -count=1 ./<package>/   # after touching a package's test helpers or shared globals
```

`make test` runs three modules. The root `./...` includes package main, which embeds `web/dist`; create `web/dist/index.html` first if the directory is absent (CI does exactly that). There is no `main_test.go` in the root package — Go tests live next to the code they cover, roughly 700 `_test.go` files across the three modules.

Frontend, from `web/`:

```bash
bun install --frozen-lockfile
bun run dev            # Rsbuild dev server; use `make dev-web` or `-- --port 5173` to hold :5173
bun run build          # emits web/dist
bun run typecheck      # bun check -b
bun run lint           # oxlint with .oxlintrc.json, including the project/intl-locale rule
bun run format:check   # oxfmt through scripts/format-with-protected-headers.mjs
bun run test           # vitest run (jsdom), files under src/**/*.test.ts(x)
bun run i18n:sync      # fills missing locale keys and writes src/i18n/locales/_reports/
```

Local stack: `make dev-api` starts `docker-compose.dev.yml` (backend built from `Dockerfile.dev`, Postgres 15, Redis 7); `make dev-web` starts the Rsbuild dev server; `make reset-setup` deletes the setup record so the wizard can be replayed. `docker-compose.yml` runs the published image with Postgres and Redis.

CI (`.github/workflows/ci.yml`) gates every pull request on: backend `go vet` and `go build` for all three modules plus `make test`; frontend `bun install --frozen-lockfile`, `bun check -b`, `bun run format:check`, `bun run test`. `bun run lint` is required locally by `web/AGENTS.md` but is not a CI step. The race detector is not a gate.

Task plugin CLI: `go run . plugin lint plugins/tasks/<key>/plugin.js` and `go run . plugin test plugins/tasks/<key>/plugin.js --fixture <fixture.json>`.

## Runtime architecture

Startup (`main.go`) runs, in order: `godotenv` on `.env` → `common.InitEnv` (flags `--port`, `--log-dir`) → logger → ratio settings → shared HTTP client → `model.InitDB` (migrations and `AutoMigrate` run only when `IsMasterNode`, i.e. `NODE_TYPE != slave`) → casbin authz → options loaded from the DB → optional log DB (`LOG_SQL_DSN`; ClickHouse is accepted for logs only) → Redis → perf metrics → i18n → OAuth providers. It then starts the channel cache and its sync loop, warms pricing, starts `model.SyncOptions` (option reload every `SYNC_FREQUENCY` seconds, default 60), `authz.StartPolicySync`, the metrics server (`METRICS_ADDR`, port 9090 in the manifests), the scheduled system tasks (`controller.RegisterScheduledSystemTasks` + `service.StartSystemTaskRunner`), the balance and quota refreshers listed in the `main.go` row of the fork index below, and finally the Gin engine with `middleware.PanicRecover`, `RequestId`, `Version`, `I18n`, `/healthz`, drain middleware and `router.SetRouter`.

Role split (`SERVER_ROLE`): `all` (default), `admin` (management API and loops, no relay routes) or `proxy` (public `/api` plus relay routes, `REGION` required). `common.RunsAdmin()`/`RunsRelay()` gate route registration and every background loop, so new loops must state which role owns them. See `.agents/rules/process-lifecycle.md`.

Request path: router group → middleware (`RouteTag`, `TokenAuth`, global and per-model rate limits, `Distribute`, which selects a channel by model, group and ability and writes it into the context) → `controller.Relay(relayFormat)` retry loop → `getChannel` → `RequestPreprocessing.ApplyForAttempt` (image compression and old-image eviction from `image_compression_setting`, then the channel's image ceiling) → the format handler in `relay/` (`TextHelper`, `ClaudeHelper`, `ResponsesHelper`, `GeminiHelper`, `ImageHelper`, `AudioHelper`, `RerankHelper`, task and tool helpers) → channel parameter overrides (`relaycommon.ApplyParamOverrideWithRelayInfo`, applied per handler) → the channel adapter's `DoRequest`/`DoResponse` → `service.RelayErrorHandler`, `DecideRelayRetry` and `ShouldDisableChannel` decide retry, channel disable and the error returned to the client. Billing is a `service.BillingSession`: `relay.PrepareRequestBilling` pre-charges, the handler settles on the reported usage, and a failed attempt is refunded; exactly one consume log is written.

Adapters: `relay/channel.Adaptor` (`Init`, `GetRequestURL`, `SetupRequestHeader`, `Convert*Request`, `DoRequest`, `DoResponse`, `GetModelList`, `GetChannelName`) with `relay.GetAdaptor(apiType)` mapping the channel type. Asynchronous platforms implement `TaskAdaptor` and may be served by the JavaScript task plugins, whose host boundary is documented in `docs/plugin-api/v1.md`.

Surfaces: `/v1` (OpenAI-family relay including `/v1/responses` and `/v1/responses/compact`), `/v1beta` (native Gemini), `/v1/models`, `/mj`, `/pg` (dashboard playground), `/systemone` with `/v1/systemone` as alias, `/moonshot.service`, `/mcp`, `/responses` as the versionless alias of `POST /v1/responses`, `/dashboard/billing/*` (legacy), and `/api` for the dashboard and admin. Unmatched paths go to `router.NoRoute`, which serves the SPA, redirects to `FRONTEND_BASE_URL`, or answers the relay 404 depending on role and assets.

Storage: GORM over SQLite (`SQLITE_PATH`), MySQL or PostgreSQL (`SQL_DSN`); logs optionally to a second database (`LOG_SQL_DSN`) including ClickHouse. Redis (`REDIS_CONN_STRING`) is optional and backs caches, rate limits and the signed quota ledgers; `SYNC_FREQUENCY` controls cache and option propagation.

Settings: runtime options live in the database and are registered as groups under `setting/config`; most code reads a group's struct (`operation_setting.GetGeneralSetting()`, `operation_setting.GetMonitorSetting()`, ...) rather than raw keys, though `common.OptionMap[...]` lookups still exist in `model/option.go`, `controller/deployment.go` and a few others. Prices are per-model billing expressions defined in `setting/billing_setting/builtin_billing.go` and compiled by `pkg/billingexpr`; legacy ratio tables still exist for old models.

Assets: the default build embeds `web/dist` (`web_assets_embedded.go`, tag `!no_web_assets`). The deployed backend is built with `-tags no_web_assets` and the dashboard is a separate OpenResty image (`docker/web-nginx.conf`), with one host routing API prefixes to the backend and everything else to the web image.

Shutdown: SIGINT/SIGTERM marks the process draining (`/healthz` answers 503 and new relay requests are refused), waits `SHUTDOWN_DRAIN_DELAY_SECONDS` (10), calls `srv.Shutdown` with `SHUTDOWN_TIMEOUT_SECONDS` (120), then waits for detached quota-refund goroutines (`model.WaitDetachedQuotaWork`, 10 s), then flushes batch quota writes (`model.FlushBatchUpdates` when `BATCH_UPDATE_ENABLED`). This wait-before-flush order must not be reversed.

## Code conventions

Go

- Comments are English, explain why, and cite the file and symbol when pointing elsewhere. Match the style of the package you edit; do not add narration comments.
- User-visible strings are localized: server logs through `common.LogText` (translated by `common/log_text.zh-CN.json`), API errors through `i18n.T(c, key, args)`. Error bodies keep the protocol shape of the route (`middleware.SystemOneErrorShape`, Claude envelopes, OpenAI errors).
- Errors are `*types.NewAPIError` with a code, an HTTP status and options such as skip-retry; adapters return it from `DoResponse`. Channel faults, client faults and local refusals are distinguished by `service.RelayErrorSource`, which drives retry and disable decisions.
- Quota arithmetic goes through `common/quota_math.go` (`QuotaFromFloat`, `QuotaRound`, `QuotaFromDecimal` and their `*Checked` variants). Never use a bare cast on a computed quota. Read `.agents/rules/billing.md` in full before touching any billing path.
- Keep HTTP handling in `controller`, business rules in `service`, persistence in `model`, provider specifics in `relay/channel/<provider>`. Recent history splits oversized files by responsibility; continue that direction rather than growing mixed-purpose files.
- Tests: `testify`, table-driven with `t.Run`; database behaviour is exercised against SQLite in memory and, where relevant, a dialect matrix (`audit_log_test.go`, `channel_priority_test.go`); upstreams are real `httptest` servers; `miniredis` stands in for Redis. Process globals (gin mode, `constant.StreamingTimeout`) are pinned once in a package `TestMain` and never written by parallel tests.

Frontend

`web/AGENTS.md` is authoritative. In short: all user-facing text through i18next (`useTranslation()` in components); convert the interface language with `toIntlLocale()` before any `Intl.*` or `toLocale*` call; no `any`, no nested ternaries, explicit types; search `src/components`, `src/features` and `src/hooks` before adding a component (the `shadcn-ui` skill describes the component system, `components.json` is `base-nova` with Hugeicons); after every TS/TSX change run `bun check -b` and lint the touched files; tests live in the module's `__tests__/` directory and assert user-visible behaviour; every source file keeps its AGPL header, preserved by `bun run format`; option groups that must be consistent are saved in one `PUT /api/option/batch`.

Commits follow the prefixes already in history (`fix:`, `refactor:`, `docs:`, `style:`, `relay:`, `relaykit:`) and describe the cause and the effect. Feature branches are named `feat/m<N>-<slug>` and merged.

## Testing strategy

- Fix a bug by first adding a case that fails for the reported behaviour, then the fix. Billing, image-limit and stream-status changes are pinned with boundary cases next to the boundary (validator, converter, stream writer), not in a new catch-all file.
- Verify API behaviour end to end through `controller.Relay` or the router with a stub upstream (`httptest`), asserting the client-visible body or stream, the number of upstream attempts and the billing outcome — not only that a helper returns a value.
- Frontend behaviour is tested with Vitest and React Testing Library in `__tests__/`; layout tests assert stable contracts (sizes, order, overflow, scroll target), interaction tests query by role or label.
- The offline fetch corpus under `service/websearch/request/testdata/fetch-eval/` replays recorded pages under `-tags fetch_eval`; see `docs/fetch-eval.md` before changing page extraction.
- Run the tests of the packages you touched before claiming completion. `go test -race -count=1 ./<package>/` is expected after touching test helpers or shared globals.

## Security considerations

- `CRYPTO_SECRET` is required: `common.InitEnv` exits when it is unset or still `random_string`. It signs task-artifact URLs and auth cache entries. `SESSION_SECRET` is optional but falls back to a random per-process UUID, so sessions and auth flows die on restart and differ between nodes unless every node sets the same value. Every node must share both values; changing either invalidates live sessions or already-issued URLs.
- Payment signatures and OAuth query parameters never reach the logs (`middleware/request_redaction*.go`, `middleware/logger.go`). Operator metadata goes under `other.admin_info`, which is stripped from non-admin log views.
- Gin trusts `X-Forwarded-For` only from `TRUSTED_PROXIES`; list exact proxy addresses, never pod or cluster CIDRs. Fetch-based features use the SSRF-protected client (`common/ssrf_protection.go`, `service/websearch/request`), not the general outbound client.
- Quota paths must never produce a negative charge from overflow or unvalidated input; user-controlled multipliers (image count, video duration, max tokens, batch size) are bounded before they reach quota math. Saturation is logged and attached to the consume log.

## Rule files

`.agents/rules/` holds the detail; this file holds the index. Read the matching file in full before planning, coding, or reviewing a change in its area — a grep or a skim does not count. Rules in those files carry the same weight as the ones here.

| File | Read it when the change touches |
| --- | --- |
| `billing.md` | quota, pricing, pre-consume, settlement, refund, or any quantity derived from an upstream response |
| `channels.md` | a channel adapter, channel balance, Command Code or Antigravity or Mistral quota, a usage dialog, or `relaykit/dto/channel_settings.go` |
| `image-limit.md` | `relay/common/image_limit.go`, `relay/image_limit.go`, or any code that counts images in a request |
| `websearch.md` | `service/websearch/`, the five search and fetch routes, or `tools-search` / `tools-fetch` |
| `playground.md` | a `/pg` route, the playground group header, or a playground workbench |
| `systemone.md` | the System One contract, `relay/systemone_*`, or `relaykit/systemone/` |
| `region-lease.md` | `REGION_LEASE_ENABLED`, `model/region_pool.go`, `model/quota_reserve.go`, or the user and token quota ledgers |
| `process-lifecycle.md` | `SERVER_ROLE`, `REGION`, `main.go`'s startup or shutdown path, `middleware/draining.go`, or error-log persistence (`ERROR_LOG_ENABLED`) |
| `relay-transport.md` | stream keepalive, upstream header wait, request-log redaction, relay metrics, or the embedded-versus-nginx asset split |

## Fork maintenance

### Upstream

- Do not merge `upstream/main` on a schedule. `master` is the deployed line and carries its own features.
- To bring an upstream feature in, cherry-pick the single commit and resolve conflicts against this tree. Do not merge an upstream branch wholesale.
- Keep the diff against upstream limited to the rule files and the index below, so later picks stay small.
- Verify a pick with `go build ./...` and the tests of the touched packages.
- The deployed commit is tagged `deploy-<YYYYMMDD>`; `git log deploy-<YYYYMMDD>..master` lists what is built but not yet released.

### Remotes

- The checkout on this workstation is often on a detached HEAD while the local `master` ref lies behind `origin/master`. Check `git status -sb` for `HEAD（非分支）` before pushing; when it is detached, push the commit you are on instead: `git push origin HEAD:master`.
- `origin` is `git@github.com:186526/new-api.git`. The deployment repository `https://git.186526.xyz/186526/kubernetes.git` is the parent tree's remote and holds `deploys/` and `monitoring/`. Push the fork to `git.186526.xyz` over HTTPS when GitHub is unreachable.
- The parent repository tracks `source/` as a gitlink (mode 160000). Bump it to the new `master` commit whenever a parent change depends on fork code; the recorded commit must be reachable from the fork remote, because a fresh clone fetches only what the remote has. Bumping the gitlink is a separate step from the code commit, and the image tags in `deploys/` name the `sha-<commit>` CI built.

### Release

- Every image is built by CI. Do not build images locally, and do not hand-assemble one on the workstation: `.github/workflows/master-image.yml` runs on every push to `master` and publishes `ghcr.io/186526/new-api:sha-<commit>` from the `backend` target (`-tags no_web_assets`) and `sha-<commit>-web` from the `web` target.
- Before pushing, run the checks CI runs: `go build ./...` and the tests of the touched packages here, then `bun install --frozen-lockfile`, `bun check -b`, `bun run format:check` and `bun run test` in `web/`. A red check belongs in the commit that fixes it.
- The race detector is not a gate. Run `go test -race -count=1 ./<package>/` yourself after touching a package's test helpers, and keep what passes `-race` passing. `relay/channel/gemini` is such a package: `TestMain` sets `gin.SetMode(gin.TestMode)` and `constant.StreamingTimeout` once, and no test writes either global.
- The node pulls from GHCR directly, so an image never has to be copied onto it: `k3s ctr -n k8s.io images pull --platform linux/amd64 ghcr.io/186526/new-api:sha-<commit>`, and the same with `-web`. A backend-only change needs no new web image.
- Do not hand-assemble an image archive and `k3s ctr -n k8s.io images import` it: such archives fail there, typically with `ctr: unexpected EOF`, and a manifest naming a blob the content store lacks fails earlier with `content digest ... not found`. A `pull` fails neither way.
- Keep the previous image tag on the node; rolling back means re-applying it. `imagePullPolicy: IfNotPresent` still pulls a tag the node does not have, so pull the previous tag first if `crictl images` no longer lists it, or the Deployment stalls on a failed pull.
- After a release, `crictl rmi` every tag that is neither current nor kept for rollback, plus every `<none>` entry. Removing by ID also removes other tags sharing it, so remove unwanted tags by name when a tag to keep shares the ID.

## Index of fork-owned code

Rows here are short facts; the rule files and `docs/` above hold the reasoning.

| Path | Purpose |
| --- | --- |
| `main.go` | starts and shuts down the metrics server; starts the five-minute Command Code balance refresher, the five-minute Antigravity quota refresher, the ten-minute Antigravity credential refresher, the five-minute Mistral allowance refresher and the one-minute Mistral upstream probe, plus the `CHANNEL_UPDATE_FREQUENCY` channel-balance refresh that runs once at startup |
| `model/log.go` | settlement and task-billing metrics; resolves the user and channel names |
| `model/channel_cache.go` | publishes enabled models for the price collector |
| `model/log_other.go` | `publicInt` helper for consume-log fields |
| `pkg/perf_metrics/metrics.go` | `RecordRelayResult` takes the username label |
| `relaykit/dto/claude.go` (`ClaudeRequest.Extra`) | forwards unknown top-level Claude members without reviving a modelled member removed by channel filtering |
| `service/safeguard/` | System One and LLM tool-call classifier, transcript trimming, verdict parsing and the `safeguard_classifier` server-tool contract |
| `setting/{safeguard_setting,cache_setting}/` | persisted safeguard policy and Claude prompt-cache injection policy |
| `relaykit/relayconvert/internal/{cachebreak,carry,sanitize,contextmgmt,pipeline}/` | Claude breakpoint budget, encrypted reasoning carriers, tool pairing, context clearing and the fixed request-repair order |
| `relay/upstream_param_learning.go` | learns unknown request members from channel 400/422 answers per channel, model and member key |
| `pkg/hookjs/`, `middleware/hook.go`, `middleware/hook_upstream.go` | bounded QuickJS/WASI Hook contract with a shared compilation cache and two runtimes: `global:<key>` for administrator scripts (64 MiB, full `hookUtils`, `hookKV`, `__hookConfig`, `channel:<id>` bindings for `upstream_request` and `upstream_error`) and `user:<id>` for scripts a user binds to an API key (16 MiB, `sha256`/`base64_*` only, no header rewrite, routing hints and `respond` behind `user_hook.*` options); requests run user then administrator, responses administrator then user; `docs/gateway-hooks.md` holds the contract |
| `relaykit/relayconvert/internal/texttools/` | recovers Hermes/Qwen, DeepSeek DSML and GLM tool calls written in answer text |
| `service/geminicache/` | explicit Gemini `cachedContents` prefix keys and the Gemini 2.5/3 minimum-token thresholds |
| `relay/channel/aws/converse_*.go` | Bedrock Converse translation and `cachePoint` insertion for Claude requests |
| `relay/responses_compaction_chat.go`, `relaykit/dto/openai_compaction_items.go` | answers `POST /v1/responses/compact` on a channel without a compact endpoint with one Chat completion; expands the `newapi:v2:` compaction blob (AES-256-GCM, written by this relay) and the legacy cleartext `newapi:v1:` blob (read only) into a user message before any conversion. The encryption protects the return path, not the answer: the same summary also travels in a cleartext message item |
| `relay/responses_compaction_trigger.go`, `docs/responses-compaction.md` | answers a `POST /v1/responses` whose `input` ends with a `compaction_trigger` item by summarizing the conversation through the compact path — the native compact endpoint when `common.SupportsResponsesCompact` holds, one Chat completion otherwise, whatever the channel setting says — and publishing one `assistant`/`output_text` message item plus one compaction item; keeps the trigger out of the upstream body and the answer |
| `Dockerfile` | backend image exposes 3000 (API) and 9090 (metrics); the `web` stage serves the dashboard from OpenResty on port 80 |
| `docker/web-nginx.conf` | OpenResty config for the dashboard: hides `Server`, and answers writes to paths the ingress did not route with JSON 404 instead of nginx's HTML 405 |
| `router/task-plugin-protocol-router.go` | registers host protocol routes from the plugin registry; also answers `POST /responses` as the versionless alias of `POST /v1/responses` |
| `web/src/routes/__root.tsx`, `web/src/routes/_authenticated/route.tsx`, `web/src/routes/(auth)/sign-in.tsx`, `web/src/features/auth/auth-layout.tsx` | sign-in gate for anonymous visitors |
| `web/src/features/channels/**` | balance source selector for OpenAI channels; Antigravity channel type, key validation, credential refresh and the usage dialog; usage dialogs for Mistral channels and for Command Code balance sources |
| `relay/server_trace.go`, `relay/server_search.go` | records each server tool run of a playground request — the query or fetched URL, `ok` / `failed` / `skipped`, the result count and the top results — and publishes it as the top-level `newapi_server_tools` member: once in a non-streaming body, as one extra frame before the answer when streaming. Collected only when `IsPlayground`, so other clients' bytes are unchanged |
| `web/src/features/playground/**` | renders the server tool trace above the answer: one card per search or fetch with its result links, persisted with the message in localStorage; a fetch page without a title is linked by its URL |
| `router/relay-router.go` (`SetPlaygroundRouter`), `relay/constant/playground_path.go`, `middleware/playground_group.go`, `controller/playground.go` | the `/pg` namespace: serves Chat, Tools, Alpha, Moonshot and System One under the dashboard session, maps each `/pg` path onto the API path it relays, and resolves the relay group from `X-Playground-Group`, then `?group=`, then the chat body |
| `web/src/features/playground/components/shared/**` | the workbench shell both wide modes use: the left-build/right-response layout, the response viewer with Formatted, Raw and cURL views, and the group selector |
| `web/src/features/playground/components/tools/**` | the Tools workbench: request builder per contract, source cards for search results and the fetched-page reader, which parses the truncation footer and the outline, offers "continue reading" at the next offset, reads one declaration by an outline entry's range, and sends `offset`/`max_chars`/`include_links` on `tools/fetch` (Kimi Code's client takes its range in the URL fragment instead) |
| `web/src/features/playground/components/systemone/**` | the System One workbench: visual question builder beside a JSON editor, multipart asset upload, box-coordinate overlay and the decision result cards |
| `web/src/features/playground/lib/search-schema.ts`, `curl-builder.ts`, `tools-request.ts`, `systemone-request.ts`, `systemone-schema.ts` | the URL search schema of the three modes, cURL export from a built payload, the `/pg` Tools and System One request builders, and the System One visual document model with its JSON conversion |
| `web/src/features/tools-api/components/ChannelToolDebugger.tsx`, `web/src/features/tools-api/lib/tool-call.ts`, `tool-debug.ts` | the key-based tool debugger that the old playground debugger became: sends a Tools contract to its public endpoint with a chosen debug key (the `-<channelId>` suffix pins the channel), offers the same paging fields on `tools/fetch`, and is embedded by `RouteSimulator.tsx` |
| `web/src/features/api-docs/`, `web/src/routes/docs/` | the `/docs` API reference page: eight protocol sections in three groups, the embedded `#hooks` gateway Hook guide (the `/docs/hooks` route redirects there), behind a filter bar that shows all of them or one group; each section carries its base URL, authentication, example model, compatible clients, an endpoint table, a runnable curl and Python sample per endpoint and a collapsed expected response, and a client routing matrix above the filter bar names per client the protocols its traffic lands on and the header that carries the key. `Cmd`/`Ctrl`+`K` opens a palette indexing protocols, endpoints and clients; choosing one navigates to its hash, drops a filter that hides it, scrolls the section into view and rings it for 1.5 s — the page owns the filter and the scroll, so the palette reports the choice to it instead of touching the anchor itself. Base address, model names and endpoint paths come from `/api/status` and `/api/pricing` (the latter behind the `pricing` header-nav module gate, which may require sign-in), falling back to the documented names and paths |
| `web/src/i18n/locales/*.json` | source-link keys, balance source labels and Antigravity copy; every edit follows `.agents/skills/i18n-translate/SKILL.md`, then `bun run i18n:sync` |
| `relay/server_search_claude.go`, `docs/claude-server-search.md` | answers a `/v1/messages` request whose hosted `web_search_20250305` tool the channel cannot run: the hosted tool is replaced by the `__newapi_web_search` function tool, each search runs through the tools-search entry once and is billed once, and the client reads `server_tool_use` plus `web_search_tool_result` blocks in both modes |
| `relay/claude_client_search.go` | fills in a client search tool's empty result before the request is forwarded: an empty `Links: []` from Claude Code's own `WebSearch` is replaced by a search run through the tools-search entry, priced beside the request, and written on a copy so a retry neither repeats nor repays it |
| `docs/mistral-vibe-quota.md` | how a Mistral channel's monthly allowance is read from the channel key alone, published, and shown in the usage dialog |
| `docs/fetch-eval.md` | the offline fetch corpus: pages recorded under `service/websearch/request/testdata/fetch-eval/` and replayed under `-tags fetch_eval` through the real `readLocalBody` → `decodeLocalHTML` → `extractLocalHTML` path, each scored on recall, noise, structure and title; `known_gap` records a defect at its desired value and expires when the fetch meets it or stops matching the record |
| `docs/fetch-paging.md` | how a fetched page is read in ranges: the `offset`, `max_chars` and `include_links` arguments, the 47 KiB serialized-byte budget one answer spends on its text and footer (the other 17 KiB of the 64 KiB tool result limit is left for the JSON envelope and the page title), the truncation footer's range and heading outline, and the room the footer leaves for the next call |
| `docs/fetch-code.md`, `service/websearch/request/local_codegraph*.go`, `local_source.go` | how a source file is read by declaration (`local_response.go` decides text versus markup), the media types served as text and the octet-stream sniff, the title taken from the address and its survival across a redirect, which documents get a code outline rather than a heading one, the tolerant scanner (comment/string masking, per-language apostrophe rules, brace counting that ignores a signature's braces, Python indent, per-language keywords), and the first answer to a bare URL being one range plus the outline |
| `.github/workflows/site-image.yml`, `scripts/check-site-frontend.mjs` | frontend checks for the sign-in gate; the workflow triggers on `site/login-required`, a branch the fork remote no longer publishes |
| `.github/workflows/master-image.yml` | builds the `linux/amd64` backend and web images from every push to `master` and publishes `ghcr.io/186526/new-api:sha-<commit>` and `:sha-<commit>-web` |

The parent repository keeps the deployment and dashboards: `kubernetes/new-api/deploys/` holds the manifests, and `kubernetes/new-api/monitoring/` holds the Grafana dashboard, which is organised as 总览, 渠道与额度, 收入与用量, 质量与性能 and a collapsed 基础设施 row, plus the Prometheus alert rules.
