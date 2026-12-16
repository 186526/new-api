# Compaction on the Responses endpoints

A Responses client that has filled its context window asks the relay to summarize
the conversation instead of answering the next turn. Codex CLI 0.177.4 sends that
request as an ordinary `POST /v1/responses` whose `input` array ends with one extra
item:

```json
{"type": "compaction_trigger"}
```

Before this feature the relay read that item as a message and answered the turn, so
the client reported `remote compaction v2 expected exactly one compaction output
item, got 0 from 1 output items`.

## What answers a trigger

`relay/responses_compaction_trigger.go` handles the request in
`responsesCompactionTriggerAnswer`, called from `ResponsesHelper` in
`relay/responses_handler.go` before the compact branch and before
`PrepareResponsesRequest`.

1. `stripCompactionTrigger` removes every `compaction_trigger` item from the input
   array and reports whether one was there. An input without one returns `false`
   and the ordinary answer path runs unchanged.
2. The remaining conversation is summarized by the same code path
   `POST /v1/responses/compact` uses, with the same
   `compactionSummaryInstruction`. A trigger *is* a compact round, so the
   summarizer is chosen on what the channel can answer, not on any setting:
   - a channel with no compact endpoint (`common.SupportsResponsesCompact` is
     false — Mistral, Claude, Gemini, Custom, and the preset-route channels)
     summarizes through one Chat completion (`runCompactionChatSummary`),
     whether or not `responses_compaction: chat` is set;
   - a channel with a compact endpoint summarizes on that endpoint
     (`runNativeCompactionSummary`).
3. The trigger item is never forwarded upstream. On a passthrough channel the
   client's document is replaced with the stripped projection, because the stored
   body still carries the trigger.
4. An input that is only the trigger is refused with 400 `invalid_request`: there
   is nothing to summarize.

## The answer

Both shapes publish the readable summary as a `message` item and the blob as a
`compaction` item, under one shared id, in that order. The message is published
first so a client that reads only messages still sees the summary text.

The answer is a `response`, so its message item is a `ResponseOutputMessage`:
`role: "assistant"` with an `output_text` part. The `role: "user"` /
`input_text` pair belongs to the `response.compaction` envelope of
`POST /v1/responses/compact`, which `buildCompactionEnvelope` still writes that
way.

The blob is produced by `dto.EncodeCompactionContent`. A native upstream may
answer with an opaque blob this relay cannot read, and that blob is forwarded
unchanged — but only when the upstream states no readable summary. When the
upstream answer carries both a readable `message` and an opaque
`encrypted_content`, the readable text wins and the published blob is regenerated
from it, so the message item and the blob state the same summary. The tests
`TestResponsesCompactionTriggerPrefersTheReadableSummaryOverTheUpstreamBlob` and
`TestResponsesCompactionTriggerForwardsAnOpaqueBlobWithoutReadableText` pin both
sides.

### The blob formats

`relaykit/dto/openai_compaction_items.go` writes and reads two prefixes:

- `newapi:v2:` is what this relay writes now. It is `nonce || ciphertext || tag`
  in base64, AES-256-GCM, under the key
  `SHA-256("compaction-v2:" + CRYPTO_SECRET)`, with the prefix as associated data.
  A blob that claims this prefix and cannot be opened is refused with 400
  `invalid_request`; it is never dropped quietly. A remote-compaction client
  replaces its whole history with this one item, so dropping it would hand the
  upstream an empty context.
- `newapi:v1:` is the cleartext format written before encryption existed. It is
  read during the transition, because a client still holds those blobs in its own
  history, and it is never written again. Reading one logs a
  `responses_compaction_item_legacy:` line.

The encryption protects the return path — a client sending the blob back proves it
is resuming the conversation this gateway compacted — not the confidentiality of
the answer: the same summary also travels in the message item's cleartext text, so
anyone holding the response can read it. Dropping the message item would make the
blob confidential as well.

A trigger never appears in the answer's `output`. A client that read it back would
send it as history and ask for compaction again on every later turn.

### Non-streaming

`writeCompactionResponsesDocument` publishes one JSON document with
`object: "response"`, `status: "completed"`, the two items and the usage the
summarization round reported.

### Streaming

`writeCompactionResponsesStream` writes the protocol's own event sequence:

| # | event | item |
| --- | --- | --- |
| 1 | `response.created` | — (`output: []`, `status: in_progress`) |
| 2 | `response.output_item.added` | message, `output_index: 0`, no content |
| 3 | `response.output_item.done` | message, `output_index: 0`, summary text |
| 4 | `response.output_item.added` | compaction, `output_index: 1`, `encrypted_content: ""` |
| 5 | `response.output_item.done` | compaction, `output_index: 1`, full blob |
| 6 | `response.completed` | — (every terminal item, `status: "completed"`) |

The compaction item is added with an empty `encrypted_content` and carries the blob
only when it is done, because a client reads that member at the done event. The
`item.id` and `output_index` of the added and done events match, and
`response.completed.response.output` lists those same items in the same order.

Every frame carries a `sequence_number`, counted from `0` in send order, the way
the response streams this relay converts from Chat, Gemini and Claude number
theirs.

The summarization round never streams, even when the client asked its own answer to
stream: the round's answer is read out of one document and the caller writes the
stream itself.

## `POST /v1/responses/compact` is not a streaming endpoint

The compact endpoint answers one document. An explicit `stream: true` is refused
with 400 `invalid_request_error` and the message
`/v1/responses/compact does not support streaming; send stream:false`. `stream:
false` and an absent `stream` are both answered normally. The refusal is decided
before any upstream call.

This is a visible change for existing callers: before the refusal was added, a
`stream: true` on this endpoint was ignored and the caller received one JSON body
anyway; it now receives the 400 above.

## A malformed input is the client's own request error

A compact input the Chat converter cannot carry — an `input` that is neither a
message nor an array of items, or an array item the Chat protocol has no shape for
such as a `function_call` without a `name` — fails the same way on every channel.
It is answered as the client's own invalid request: 400 whose `type` and `code` are
both `invalid_request_error`, the string Anthropic also defines, so
`ToClaudeError` writes it unchanged. A conversion that rejected an optional
capability is answered 400 as well, but it keeps the internal code
`convert_request_failed` and its `conversion_diagnostics` on the admin record.
Only the client's own mistake renames the error type; a capability loss only
lowers the status.

Every conversion failure of this round now carries skip-retry: a rejected
optional capability, a rejected client input, and the other conversion failures
alike. None of them reaches the upstream, so no channel produced the failure. All
of them were already stopped and already left the channel enabled before this
round, because the relay raised each of them itself and each carried the `local`
source; they still stop and still leave it enabled. What changes is the recorded
reason on the retry decision: `non_retryable_error` where it used to read
`local_rejection`.

Skip-retry is load-bearing for the client-input frame alone. That frame's source is
now read as `upstream`, because the source is derived from the error type and this
frame carries the OpenAI type in order to name `invalid_request_error` as both
`type` and `code`; the source was what used to exclude the frame from retrying and
from disabling a channel. Under the default ranges neither check would move on its
own: 400 matches no retry range and is not in the `{401}` disable range, so the
frame would stop and leave the channel enabled anyway. The mark is what makes both
hold under any other configuration, because `DecideRelayRetry` and
`ShouldDisableChannel` read it before any configured status-code range, and the
channel check reads it before the configured disable keyword. The other two frames
keep the `local` source, which excludes them either way.

The error log shows that source change: this frame is now labelled upstream rather
than local, although no request of it was ever sent upstream.

This is a visible change for existing callers: the summarization round on a
channel without a compact endpoint used to report every conversion failure as a
500 `new_api_error` with the internal code `convert_request_failed`, whatever the
cause. A rejected client input and a rejected optional capability are the only two
conversion failures that now answer 400, and only the first renames the error type.
Every other conversion failure keeps its 500 and its code. An upstream failure of
the same round is unaffected: it keeps the status the upstream answered with and
stays retryable.

## Tests

`relay/responses_compaction_trigger_test.go` drives the real handler and the real
`/v1/responses` route against an `httptest` upstream:

- `TestResponsesCompactionTriggerAnswersACompactionItem` — non-streaming native
  path: item order, shared id, decode, the `assistant` / `output_text` shape of
  the message, no trigger upstream or in the answer.
- `TestResponsesCompactionTriggerStreamsTheProtocolEventOrder` — the six-event
  table above, the `sequence_number` of every frame, the empty added blob, the ids
  the completed output repeats.
- `TestResponsesCompactionTriggerSummarizesThroughChat` — the chat fallback with
  `responses_compaction: chat` set.
- `TestResponsesCompactionTriggerSummarizesThroughChatAtDefaultSettings` /
  `TestResponsesCompactionTriggerStreamsAtDefaultSettings` — a channel with no
  compact endpoint at default settings is summarized through Chat, non-streaming
  and streamed, rather than refused with a 400.
- `TestResponsesCompactionTriggerPrefersTheReadableSummaryOverTheUpstreamBlob` /
  `TestResponsesCompactionTriggerForwardsAnOpaqueBlobWithoutReadableText` — the
  blob tie-break.
- `TestResponsesCompactionTriggerStreamsAChannelThatSummarizesWithChat` — a
  streamed answer whose summary came from a Chat round that stayed one document.
- `TestResponsesWithoutATriggerKeepsTheOrdinaryAnswer` — the branch that decides
  whether the request is a compaction round.
- `TestCompactEndpointRefusesAStream` / `TestCompactEndpointAcceptsAnExplicitNonStream`
  — the compact endpoint's stream rule.

`relay/responses_compaction_client_input_test.go` drives the same handler and
upstream to pin the error classification above:

- `TestCompactionSummarizerAnswersClientInputAsAResponseError` — two malformed
  compact inputs, one that is neither a message nor an array and one whose
  `function_call` item has no `name`, on `POST /v1/responses/compact`: 400 with
  `invalid_request_error` on both the OpenAI and Claude frames, skip-retry, `stop`
  from the retry decision, no upstream call and no answer body.
- `TestCompactionTriggerAnswersClientInputAsAResponseError` — the same malformed
  input behind a `compaction_trigger` on `POST /v1/responses`, so the trigger path
  reads the same frame.
- `TestCompactionSummarizerKeepsAnUpstreamFailureRetryable` — the contrast: an
  upstream 500 and 502 of the same round keep their own status and stay
  retryable, so the classification is not applied to every failure.
