# Relay Transport Rules

Conventions for the HTTP transport between the relay and upstream providers: stream keepalive, tiered header wait, log redaction of payment signatures, the frontend/backend asset split, and relay metrics.

## Stream keepalive

Files: `relay/helper/common.go`, `relay/helper/stream_scanner.go`, `relay/channel/api_request.go`, `relay/channel/openai/relay-openai.go`.

- `doRequest` starts the keepalive only after `client.Do` returns a 2xx, so the response headers stay uncommitted while an attempt can still fail and the client receives the real 429/504 instead of an error event inside a 200 stream.
- When `general_setting.ping_interval_enabled` is on and the request does not set `info.DisablePing`, the first heartbeat goes out immediately and commits the response. With the switch off (its default) only the headers are set: no byte is written, so the response stays uncommitted until the first data frame.
- Later heartbeats use `general_setting.ping_interval_seconds` (default 5s).
- `streamKeepAliveWriter.WriteHeader` keeps the caller's status until a heartbeat has committed the headers.
- `OaiStreamHandler` copies the forwarded upstream headers before the scanner runs, because the headers are already committed by then.

## Tiered upstream header wait

Files: `service/http_transport_policy.go`, `service/http_transport_sharded.go`, `common/constants.go`.

- `response_header_timeout_seconds` (or `RELAY_RESPONSE_HEADER_TIMEOUT`) covers the first attempt; `response_header_timeout_retry_seconds` (or `RELAY_RESPONSE_HEADER_TIMEOUT_RETRY`) covers later attempts. The total silence of a retried request therefore stays inside the edge timeout.
- `applyHTTPTransportPolicy` also sets `HTTP2.SendPingTimeout` (15s) and `HTTP2.PingTimeout` (5s), so an idle HTTP/2 connection is probed and a dead one is dropped instead of parking every multiplexed request until the header timeout.
- `prefer_ipv4` wraps the transport dialer before the HTTP/1 early return, so both protocol paths get it. A `tcp` or `tcp4` dial first tries `tcp4` with a 300ms budget and then dials again with the original network and context; every other network goes straight to the original dialer. The wrapper keeps a SOCKS5 dialer in place instead of replacing it, and `HTTPTransportPolicy.cacheKeyPart` includes the flag so channels that differ share no client. It removes the slower IPv6 path and its jitter; it does not shorten the time an upstream spends queueing a request.

## A Gemini stream ends only when the upstream finished it

Files: `relay/channel/gemini/relay-gemini.go`, `relaykit/relayconvert/internal/gemini_chat/to_oai_chat_resp.go`.

- A Gemini frame ends a turn only when it carries a `finishReason` other than `""` and `FINISH_REASON_UNSPECIFIED`. `relay/channel/openai/helper.go` records `StreamStatus.MarkCompleted` from such a frame, and that mark is the second completion signal the final response reads.
- `GeminiChatStreamHandler` treats every other end as cut short: no upstream finish reason, an already recorded failure, an error recorded on a frame, or an end reason other than `done`/`eof`/`handler_stop`. The whole truncated lane writes no terminal chunk, no `[DONE]` and no final usage frame, for every format including Claude, and returns the usage it observed so the request settles instead of refunding. A completion recorded by an earlier frame is downgraded to failed, because a transport that broke afterwards cannot describe a delivered answer.
- A frame that a client's content filter replaced carries the refusal text and no `finishReason`, so it is a truncation: the refusal reaches the client and the turn is not closed. No chunk carrying `finish_reason` is invented for it. A calling proxy that requires such a chunk reads the answer as unfinished, which is what the upstream delivered.
- A real read error (a frame that does not parse, or a handler that stops the stream early) returns a `BadResponseBody` API error that carries the observed usage. What happens to that usage depends on the lane, and neither lane bills it as returned: the HTTP chat lane (`relay/gemini_handler.go`) returns the error before `PostTextConsumeQuota`, so the usage is dropped and `RefundFailedRequestBilling` refunds the reservation; the Responses lane (`relay/channel/gemini/relay_responses.go`) writes `response.failed` into the open stream, returns `(usage, nil)`, and lets the settlement run. The controller writes the one protocol error frame for the client, and the error code keeps `DecideRelayRetry` from retrying.
- The stateless converter (`StreamResponseGeminiChat2OpenAI`) keeps the finish reason on the frame that carried it; it no longer strips `STOP`. The stateful `GeminiToChatStreamState` still strips it, because that path publishes its own `terminalChunk` and its golden snapshot pins that shape.
- The Claude relay format gets no chat chunk: a finished turn ends on `message_delta.delta.stop_reason` and `message_stop`, and a truncated one gets neither. The converter takes the stop reason from the last chunk carrying a finish reason, so the handler clears the finish reason on every frame of a tool turn (`tool_calls` already seen) as well as on the call frame itself. Otherwise the tool turn's `STOP` frame would overwrite the recorded `tool_calls` and the turn would end as `end_turn`, which ends an agent loop. A safety block keeps its own reason.
- Usage reaches a chat client exactly once, from the final usage chunk, under `stream_options.include_usage`. `handleStream` removes the `usage` object an upstream frame may carry, and the start chunk repeats none, so no frame before the final one states usage. The Claude lane keeps the upstream usage on `message_start`, which is where an Anthropic client reads it.
- `GeminiChatStreamHandler` serves the gemini, vertex and antigravity channels, so the guarantee covers all three. Vertex is covered by shared-handler reasoning only; no Vertex frame has been captured against a real upstream.

## A delivered terminal frame is never refunded

Files: `relay/common/stream_status.go`, `relay/helper/common.go`, `relay/channel/*/`, `relay/request_billing.go`.

- `StreamStatus.DeliveredTerminal()` is the one predicate for "the client read the frame that ends the answer". It holds when a protocol terminal was recorded (`terminalSeen`), the protocol outcome is `completed`, and the observation recorded that a terminal frame was flushed downstream.
- `MarkCompleted()` alone is not enough, because the adaptors mark it before the frame is written. `MarkDownstreamTerminalFlushed()` is what says the write returned successfully, so every adaptor calls it only after the write that carried the conclusion.
- The refund is keyed off the error the handler returns: `controller/relay.go` hands a non-nil error to `RefundFailedRequestBilling`, which refunds the reservation. A write that fails after `DeliveredTerminal()` is therefore not reported as a failure; the usage the handler collected is what the request is settled with.
- The other three readers of the same stream have to reach the same verdict, and each reads a different member. `StreamStatus.Complete()` is what `service.MarkRequestPolicySuccess` records as the request policy event, `perf_metrics.ClassifyRelayOutcome` reads the outcome snapshot for the relay health sample, and `service/log_info_generate.go` reads the error entries for the consume log. A handler that records the failure anyway makes all three disagree with the bank. So a handler that drops a frame it cannot write while `DeliveredTerminal()` holds calls `StreamResult.Done()` instead of `StreamResult.Stop(err)`: `Done` records `done` with no error, `Stop` records `handler_stop` plus a sticky handling failure. `geminiStreamHandler` does this for every lane it serves, the native, the chat and the Responses one.
- `MarkFailed` overwrites the outcome unconditionally, so no handler may call it on a stream whose terminal frame was delivered: the shared Gemini handler guards its own failure mark with `!DeliveredTerminal()`, and the native lane keeps the returned error from reaching the controller. A frame that does not parse after the delivered terminal is the exception: it keeps its error entry and its failure sample, because the upstream sent something broken, while the outcome stays `completed` and the request stays charged.
- Frames the write helpers can name (`[DONE]` and the typed protocol terminals) record delivery inside `helper.StringData` and `helper.ResponseChunkData`. A frame they cannot name needs the adaptor to record it: the native Gemini lane writes frames with no `type` member, so `GeminiTextGenerationStreamHandler` checks the candidate `finishReason` itself.
- The conclusion predicate is the same everywhere: a candidate whose `finishReason` is non-nil, non-empty and not `FINISH_REASON_UNSPECIFIED` ends the answer. That covers `relay/channel/openai/helper.go`'s `formatCarriesFinishReason`, `geminiStreamHandler`'s completion switch, and `nativeFrameConcludes`.
- The marking happens after the write returned, never before: a frame the client never received must not be counted as delivered.
- `relay/channel/gemini/relay_gemini_native_delivery_test.go` pins all of it: the charged case asserts `DeliveredTerminal()`, `ResponseOutcome()`, `ClassifyRelayOutcome` returning `OutcomeSuccess`, `Complete()` and a zero error count together with the charged settlement; its sibling pins the refund of a stream that never concluded.

## Payment signatures never reach the logs

Files: `middleware/logger.go`, `middleware/recover.go`, `relay/common/relay_utils.go`.

- `redactRequestTarget` drops the whole query of a payment callback, recognised by the route (`IsPaymentCallbackPath`) or by a signature key name in the query (`IsPaymentCallbackQueryText`).
- Both predicates run a second time on a target split at the `=` of a path segment. That is the shape an escaped query takes when it is decoded into the path as `…/notify/sign=SECRET&pid=ID` with no `?` and an empty `RawQuery`.
- `splitQueryDecodedIntoPath` walks the path's segments forward once and tries every `=`-bearing one, not only the first, because an earlier segment may carry a decoded `=` of its own (`/api/user/epay/x=y/notify/sign=SECRET`). It returns the first split whose route half still ends in the callback segment or whose query half starts with a signature key name.
- Each candidate hands the key-name predicate only its own segment, so the cost is linear in the request line however it is shaped. Measured with `BenchmarkRedactRequestTarget`, an `&`-dense 8 KiB path costs tens of microseconds and a single 8 KiB `=` segment a few hundred nanoseconds.
- It stops after `paymentSplitSegmentLimit` (64) `=`-bearing segments, which bounds only how many candidates a crafted path can create, and then logs the first candidate. A real callback URL has a handful of segments, so the ceiling only binds on a crafted path, and the fallback route half ends before the first `=` and drops log detail rather than a value.
- A double-encoded `=` (`%253D`) is a known limit: it decodes once to `%3D`, so the path holds no literal `=` and the value stays percent-encoded in the log, recoverable by decoding the line.
- `PanicRecover` writes the same redacted target instead of gin's request dump.

## Frontend/backend asset split

Files: `web_assets_embedded.go`, `web_assets_standalone.go`, `router/main.go`, `Dockerfile`, `docker/web-nginx.conf`.

- The default build embeds `web/dist` and serves the dashboard itself.
- `-tags no_web_assets` leaves the asset tree out and answers non-API paths with 404.
- The `web` image serves `web/dist` through nginx with immutable caching for `/static` and a client-route fallback to `index.html`.
- The analytics injection in `main.go` only runs in the embedded build, so a deployment that moves to the web image must inject analytics in its own frontend pipeline.

## Relay and upstream-attempt metrics

Files: `controller/relay.go`, `common/gin.go`, `pkg/metrics/relay.go`.

- The request body size comes from the bytes `GetBodyStorage` recorded (`common.GetRequestBodyBytes`), because a streamed request reports `Content-Length: -1` and would be sized from nothing.
- The histogram buckets are whole kilobytes, so the `le` label reads as an exact size.
- `DoApiRequest` and `DoFormRequest` build the upstream request with the client's own context, so a client disconnect cancels the upstream call. `relay/channel/upstream_trace.go` attaches an `httptrace` to each attempt recording DNS, connect, TLS, body-written and first-byte times; `commitUpstreamTrace` copies the successful attempt's phases to `RelayInfo.UpstreamWireTrace`. The log writer emits them as admin fields (`upstream_dns_ms`, `upstream_connect_ms`, `upstream_tls_ms`, `upstream_body_written_ms`, `upstream_first_byte_ms`, connect attempts, reuse, remote address and HTTP protocol), plus `upstream_header_to_first_token_ms`, which separates the wait for headers from the wait for the first token. `diagnosticUpstreamHeaders` keeps only `x-envoy-upstream-service-time`, `x-kong-upstream-latency`, `x-kong-request-id`, `mistral-correlation-id` and `cf-ray`, truncated to 128 bytes; quota and cookie headers never reach a log.
- `WroteRequest` fires with a non-nil `Err` when the write failed, so `markBodyWritten` records nothing in that case. A nil `Err` means the transport ended this write operation and will not read the original reader again; it is not proof the upstream received the body, because the callback runs before the write buffer is flushed, and an upstream that answers early (a direct 200 to an `Expect: 100-continue` request, for example) can leave the body unread while the callback still reports success. `upstreamRequestBodyWritten(req)` is that recorded signal, and `doRequest` requires it before releasing the client body, because response headers can arrive while the body is still being written. Releasing after it is safe because nothing reads the reader any more, not because the body was delivered.
- `newapi_upstream_header_seconds{channel,model,stream}` is the wait from request start to upstream response headers, so it can be compared with `frt` (`upstream_header_to_first_token_ms`) to tell an upstream queue wait from generation. `newapi_mistral_affinity_source_total{source}` counts where a Mistral `x-affinity` came from.

## Client body release

Files: `common/gin.go`, `common/body_storage.go`, `relay/channel/api_request.go`, `relay/channel/upstream_trace.go`.

- `common.GetRequestBody` records the client body under `KeyBodyStorage` and `KeyRawBodyStorage`; `KeyRequestBodyBytes` holds the byte count separately. `common.ReleaseRequestBodyStorage` closes only the raw anchor, clears it, and leaves the recorded byte count alone, so metrics and logs keep sizing the request.
- `doRequest` releases the client body only when every following condition holds: the upstream answered exactly `200`, the client asked for a stream, the relay mode is not Realtime, the lane is the OpenAI chat/completions lane, the attempt is not protocol-bridged (`info.ProtocolBridgeApplied == ""`), the transport ended its write of the body (`upstreamRequestBodyWritten(req)`), and the response became committed during this attempt (`c.Writer.Written()` rose from false to true). `doRequest` samples `Written()` exactly once, after `StartRelayStreamKeepAlive`, and never again: the only thing that can commit the response before that line is the heartbeat's own first write, so a heartbeat is the sole check point. With the heartbeat off (its default) no byte is written, the committed condition is false, and the body is kept.
- The bridge check is separate from the lane check because the lane check alone does not exclude a bridged attempt. The bridge rewrites `RelayMode` to the channel's native one (`nativeRelayMode`); a channel whose native format is OpenAI lands on `RelayModeChatCompletions` with `ApiType` `APITypeOpenAI`, so `streamErrorsSkipRetry` holds there although the client reads Responses events. The only entry is a Custom channel's `/v1/responses` stream: a Gemini inbound never satisfies the lane check. A channel that serves Gemini natively keeps the bridge out (`legacyAccepts` is true), so `RelayMode` stays `RelayModeGemini` and the mode switch rejects it, including the channels whose `ApiType` is `APITypeOpenAI`. A channel that cannot serve it natively is bridged, and every channel that bridges a Gemini inbound has an `ApiType` other than `APITypeOpenAI`, so the `ApiType` gate rejects it whatever mode the rewrite picked. `ProtocolBridgeApplied` is recorded while the bridge converts the body and stays set through `DoRequest`, so the empty check keeps that one lane out of the release whatever mode it was rewritten to. `relay/bridged_responses_body_release_test.go` pins this: a Custom channel's `/v1/responses` stream with the heartbeat on delivers converted Responses events while the client body stays readable; removing the bridge check turns the same test into `ErrStorageClosed`.
- The committed condition is only half of what makes the release safe. A 200 event stream can carry an error frame whose code starts with `channel:`, which `types.IsChannelError` ranks above the frame's own skip-retry option, so `DecideRelayRetry` alone would still return retry. M18's `DownstreamCommitted` supplies the other half: once the attempt wrote to the client, the policy returns `stop` with reason `response_committed` before it reaches the channel-error branch, so the released body is never re-read. `relay/channel/api_request_body_release_e2e_test.go` pins this combination: with the heartbeat on, a first-frame `channel:` error stops instead of retrying, and reverting `service/relay_error.go` to its pre-M18 form turns the same test into a `retry` that finds `ErrStorageClosed`.
- The lane check is not a retry guarantee, only the set of lanes whose in-stream errors are known to skip the retry loop.
- A non-200 2xx is not an accepted stream (`relay/compatible_handler.go` accepts only 200), and `status_code_mapping` may rewrite it into a retryable code, so the body must survive for the replay.
- `memoryStorage.Close` drops `data` and `reader`; `diskStorage.Close` closes the file, unlinks it, then decrements the disk accounting. `Close` stays idempotent in both.
- `ReleaseRequestBodyStorage` does not replace `c.Request.Body`: a preprocessing pass installs its own reader there for the attempt and restores it afterwards.
- For `tiered_expr` models the release also drops `RelayInfo.BillingRequestInput.Body`, but only when `billingexpr.UsedVarsByHash` returns a non-nil set that names neither `param` nor `header`; settlement re-runs the expression through `TryTieredSettle`, so a cleared body on an expression that calls `param()` would change the tier and the charge. The function returns nil for an empty expression, a failed compile or a cache miss, and reading a nil map yields false, so a nil set means the probes could not be enumerated rather than absent and the body is kept. When the expression does read it, that alias keeps the payload alive until settlement and the release saves only the storage's own copy.

## WebSocket username label

Files: `relay/responses_websocket.go`.

- WebSocket relays carry a username label.
