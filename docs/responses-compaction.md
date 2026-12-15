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
   `compactionSummaryInstruction`:
   - a channel with no compact endpoint and `responses_compaction: chat` set
     summarizes through one Chat completion (`runCompactionChatSummary`);
   - any other channel summarizes on its own compact endpoint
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

The blob is produced by `dto.EncodeCompactionContent`. A native upstream may
answer with an opaque blob this relay cannot read; that blob is forwarded
unchanged instead of a summary being invented.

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

The summarization round never streams, even when the client asked its own answer to
stream: the round's answer is read out of one document and the caller writes the
stream itself.

## `POST /v1/responses/compact` is not a streaming endpoint

The compact endpoint answers one document. An explicit `stream: true` is refused
with 400 `invalid_request_error` and the message
`/v1/responses/compact does not support streaming; send stream:false`. `stream:
false` and an absent `stream` are both answered normally. The refusal is decided
before any upstream call.

## Tests

`relay/responses_compaction_trigger_test.go` drives the real handler and the real
`/v1/responses` route against an `httptest` upstream:

- `TestResponsesCompactionTriggerAnswersACompactionItem` — non-streaming native
  path: item order, shared id, decode, no trigger upstream or in the answer.
- `TestResponsesCompactionTriggerStreamsTheProtocolEventOrder` — the six-event
  table above, the empty added blob, the ids the completed output repeats.
- `TestResponsesCompactionTriggerSummarizesThroughChat` — the chat fallback.
- `TestResponsesCompactionTriggerStreamsAChannelThatSummarizesWithChat` — a
  streamed answer whose summary came from a Chat round that stayed one document.
- `TestResponsesWithoutATriggerKeepsTheOrdinaryAnswer` — the branch that decides
  whether the request is a compaction round.
- `TestCompactEndpointRefusesAStream` / `TestCompactEndpointAcceptsAnExplicitNonStream`
  — the compact endpoint's stream rule.
