# Console Playground Rules

The console playground relays a signed-in dashboard session under `/pg`. Files: `router/relay-router.go` (`SetPlaygroundRouter`), `relay/constant/playground_path.go`, `middleware/playground_group.go`, `middleware/access_token_routes.go`, `controller/playground.go`, `common/gin.go`, `middleware/distributor.go`, `router/playground_router_test.go`.

## A dashboard session, not an API key

- Every playground route is registered in `SetPlaygroundRouter`. The group carries `RouteTag("relay")`, `SystemPerformanceCheck()`, `SystemOneErrorShape()` and `UserAuth()`; the relaying sub-group adds `Distribute()`. The playground never fetches or holds an `sk-` key; the key-based debugger under `web/src/features/tools-api/` is a separate admin surface.
- `UserAuth()` also admits a personal access token. Every `/pg` route is therefore listed as `accessTokenSessionRule` in `middleware/access_token_routes.go`: the session rule is tested ahead of the legacy branch in `enforceAccessTokenRoute`, so a token call — scoped or legacy — is refused with `AUTH_SESSION_REQUIRED`; a scoped token calling a `/pg` route missing from that table is refused as undeclared, while the legacy branch returns before that check. `setupPlaygroundContext` refuses any token-authenticated caller that still reaches it. Register the route and its table entry in the same change.
- `controller/playground.go` refuses a token-authenticated caller and otherwise builds a temporary `model.Token` of the resolved group. The token is never persisted and grants nothing beyond the request; upstream cost settles on the signed-in user's wallet. Do not persist it or give it scopes.
- The System One sub-group adds `SystemOneBodyLimit` and `SystemOneModelGuard`. Its model list carries no body and selects no channel, so it answers through `PlaygroundGroupMiddleware` without the distributor.

## Canonical path mapping

- `PlaygroundAPIPath` strips `/pg` and returns the remainder when its first segment is `v1`, `moonshot.service` or `systemone`; every other path gets `/v1` in front. The query string is carried through, and a path that only shares the letters is returned unchanged.

| Playground path | Relayed API path |
| --- | --- |
| `/pg/chat/completions` | `/v1/chat/completions` |
| `/pg/tools/search`, `/pg/tools/fetch` | `/v1/tools/search`, `/v1/tools/fetch` |
| `/pg/alpha/search` | `/v1/alpha/search` |
| `/pg/moonshot.service/v1/search`, `/pg/moonshot.service/v1/fetch` | `/moonshot.service/v1/search`, `/moonshot.service/v1/fetch` |
| `/pg/systemone/v1/models`, `/pg/systemone/v1/systemone` | `/systemone/v1/models`, `/systemone/v1/systemone` |

- Every consumer asks `PlaygroundAPIPath` instead of trimming the prefix itself: `common.NormalizeRelayPath`, `getModelRequest` in `middleware/distributor.go`, `webSearchGroupPolicyContract`, `Path2RelayMode`, `relay/common/relay_info_constructors.go` and `SystemOneUpstreamRequestPath`. A mapped path that no branch recognises falls through to `relay.TextHelper` with whatever model the body names, so a new playground route must be registered in `SetPlaygroundRouter` and must map onto a path the relay already serves.
- A new first segment is an exception in the mapping switch; do not special-case the prefix at any other call site. Add the pair to `relay/constant/playground_path_test.go`.

## Group selection

- `middleware/playground_group.go` resolves the relay group in this order: `X-Playground-Group`, then the `group` query parameter, then the JSON body `group` field — the body only when the canonical path is exactly `/v1/chat/completions`. An absent value is the caller's own group; any other value must be the caller's own or one of the caller's usable groups, or the request answers 403. The chosen group is written to `ContextKeyUsingGroup` and `ContextKeyTokenGroup`.
- It runs from `Distribute` before the model is read and before a pinned channel can bypass channel selection. The routes without a distributor call `PlaygroundGroupMiddleware`.
- A new playground surface sends its group in the header or the query and must never inject it into the request body. Chat keeps the body field only for backward compatibility: a Tools body is forwarded upstream unchanged, where a stray `group` member is a foreign field. A System One multipart body cannot gain a JSON member without rebuilding the envelope, and `relaykit/systemone/multipart.go` folds every part other than `request` into an image asset, so a `group` part would be rejected as a part no asset names.

## The browser sends the session header

- Every fetch-based playground request starts from `getFreshAuthHeaders()` in `@/lib/api` and copies only its `Authorization` member, so the request keeps the `Content-Type` it needs — multipart for a System One asset upload. The `Authorization` header is the credential; `credentials` is not, so `credentials: 'include'` or `'same-origin'` may ride along but never authenticates the call. `middleware/auth.go` `classifyDashboardCredential` reads that header and nothing else; the refresh cookie is HttpOnly, scoped to `/api/user/auth`, and only `controller/auth_session.go` reads it. A playground fetch without the header is anonymous whatever the browser holds.
- Tools and System One send `X-Playground-Group`; chat still puts the group in the body (`lib/streaming/payload-builder.ts`).

## Tests

- A `/pg` route change needs a case in `router/playground_router_test.go`; a mapping change needs `relay/constant/playground_path_test.go`.
- Frontend changes run the suites under `web/src/features/playground/**/__tests__/`. A change to the key-based debugger also runs `web/src/features/tools-api/components/__tests__/channel-tool-debugger.test.tsx` and `web/src/features/tools-api/__tests__/route-simulator-playground.test.tsx`.
