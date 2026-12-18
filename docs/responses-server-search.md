# Responses hosted web search and fetch through the server search middle layer

A `POST /v1/responses` request may declare OpenAI's hosted web search tool,
`{"type":"web_search"}`, and the hosted fetch tool, `{"type":"web_fetch"}`. Only
an upstream that runs a given tool can answer it, and the two tools are not
served by the same set of channels: an OpenAI-family endpoint runs the search and
never the fetch. When the selected channel cannot run a tool, this relay answers
that tool itself: it rewrites the request into ordinary function-tool rounds,
runs every search and every fetch the model asks for through the same authorized
entry the `/v1/tools/search` and `/v1/tools/fetch` routes use, and renders the
final answer in the Responses protocol — including the `web_search_call` items a
Responses client expects to read. A tool the channel does run stays in the body
it sends, so the vendor executes and bills it as usual.

Before this feature the tool was dropped on the way to the upstream and the
request settled as if the search had run. The production record is a Mistral
channel (type 42) reporting
`code="hosted_web_search_omitted" severity="error" from="openai_responses" to="openai" path="tools[13]"`,
on a request that answered HTTP 200 with text the model wrote without searching.

The code lives in `relay/server_search_responses.go`, the interception point is in
`relay/responses_handler.go` (`ResponsesHelper`), and the channel capability that
decides the search's half of the split is `responsesHostedSearchExecutableOn` in
`relay/request_shape.go`.

## When the request is intercepted

`shouldResponsesUseServerSearch` requires all of the following:

- The relay format is Responses, and the request is not the compact branch
  (`/v1/responses/compact` keeps its own answer shape).
- Neither the global `PassThroughRequestEnabled` nor the channel's
  `pass_through_body` is on: those bytes are the client's own.
- No other middle layer already owns the request (`ginKeyServerSearchOwner`),
  which is what keeps a second loop from driving the same tool calls.
- The request declares at least one hosted web tool — a hosted `web_search*` or a
  hosted `web_fetch*` — that this loop takes over. The decision is taken per
  tool, not per request: the hosted search is left to a channel whose own
  endpoint runs it, and the hosted fetch is always taken over, because no
  endpoint of that family runs one.
- `common.EndpointSupportFor(channelType).Responses` is true, so the protocol can
  reach the upstream at all. A channel with no Responses endpoint keeps the
  conversion's own refusal and its error code instead of a search that can never
  be sent.

The gate does **not** require a channel that offers the tools-search or
tools-fetch contract. Each contract is resolved per call, at execution time, by
the same routing `/v1/tools/search` and `/v1/tools/fetch` use; a call no channel
can run degrades into a result the model reads (see Failures). Requiring the
contract at the gate instead left a hosted tool on the way to an upstream that
ignores it, which is the silent drop this loop exists to prevent.

### Whether the channel runs the tool itself

`responsesHostedSearchExecutableOn` asks what the attempt's converter writes into
the upstream body, not which channel type it is. Four protocols answer
differently:

- **Claude.** The encoder writes `web_search_20250305`
  (`relaykit/relayconvert/internal/toolconv/encode_claude.go:55-70`), which the
  Messages endpoint executes and bills. No channel registers an encoder for the
  Claude target that omits it: the encoders in
  `relay/channel/{ali,mistral,zhipu_4v}/web_search.go` all answer nil unless a
  chat call is set. `toolcatalog.ServesClaudeWebSearch`
  (`pkg/toolcatalog/catalog.go:224`) names the channel types that run the tool on
  their own Messages endpoint, which is the independent statement of the same set
  for every channel whose protocol is fixed by its type. An advanced-custom
  channel is the exception: its protocol is decided by the route the request
  matched, so a route naming the Messages converter writes the tool while
  `ServesClaudeWebSearch` answers false for the family. This predicate follows the
  converter's output, which is the narrower and the correct question.
- **Gemini.** The encoder writes `{"googleSearch":{}}` when the source is not
  Gemini (`encode_gemini.go:107`), and Gemini and Vertex ground and bill on it.
- **Chat.** The default encoding writes `web_search_options`, which is an OpenAI
  member and says nothing about the endpoint behind the chat body. Mistral is the
  case this predicate exists for: its encoder reports the hosted search as
  omitted (`relay/channel/mistral/web_search.go:20-25`), so the endpoint runs no
  search and the request would otherwise settle for one that never ran.
- **Responses.** The body is the client's own, so the table below is exactly the
  right evidence, and the strip and this predicate share it.

`responsesHostedToolsFor` (`relay/request_shape.go`) therefore answers only the
Responses lane: a channel earns an entry there when its endpoint is documented, or
proven by its own billing reader, to accept the tool definition. Today that is
Azure, DeepSeek, Ali, xAI, OpenAI, Moonshot, Zhipu v4 and Codex. On those types
the hosted search travels unchanged and the vendor executes and bills it.

The fetch is a separate question, and the answer is never the channel: no entry
of that table names `web_fetch` — OpenAI's Tool union lists no such type — and no
converter writes a vendor fetch tool, so a declared hosted fetch is always taken
over here, on every lane. A request that declares both tools on a channel that
runs the search is therefore split: the vendor's `web_search` stays in the body
the upstream reads, and only the fetch becomes a function tool this loop
executes. `TestResponsesHostedFetchIsTakenOverOnASearchCapableChannel` pins that
split, `TestResponsesHostedSearchAloneStaysWithASearchCapableChannel` pins the
other side — a search-only request on the same channel is not intercepted at
all.

Anthropic, Gemini, Vertex and Aws are not in that table and do run the search:
their converters rewrite the body into a Messages or `generateContent` request
carrying the vendor's own hosted tool, so the gate leaves them alone. An
advanced-custom channel belongs to whichever of these two groups its matched
route's converter names: a route that converts to Gemini or to Messages runs the
search like the four above, and a route that converts to chat stays with the
middle layer for the reason the Chat bullet gives. The lanes are pinned by
`TestConvertingLanesKeepTheVendorHostedSearch` and
`TestAdvancedCustomConverterRoutesKeepTheVendorHostedSearch`
(`relay/responses_hosted_tools_test.go`), which assert on the bytes each adaptor
wrote.

Reading the Responses table for the other lanes is the defect this section
replaces: it answered "cannot run the search" for every channel that converts the
body away from Responses, so the vendor's tool was stripped and the search, its
grounding payload and its billing moved onto this relay's tools-search channel.

Antigravity is reported as a Gemini target because its converter builds a Gemini
request before encoding it
(`relay/channel/antigravity/adaptor.go:105`); `common.NativeRelayFormatFor`
answers OpenAI for that channel type because that table describes what
`DoResponse` writes, not what this converter emits.

Service capability is a different question and is answered elsewhere
(`pkg/toolcatalog`, `.agents/rules/websearch.md`), which is why this predicate
says nothing about whether some channel could proxy a search.

There is no "off" value for this interception. To obtain the upstream's own
search behaviour, put the request on a channel whose converter writes the
vendor's own hosted tool (Anthropic, Gemini, Vertex, Aws, or an advanced-custom
route converting to Gemini or Messages) or a channel in the table above, or turn
on pass-through body for that channel. An advanced-custom route converting to chat
is not one of those channels: the chat body carries `web_search_options`, an
OpenAI member with no statement about the endpoint behind it, so the middle layer
keeps that search. None of these choices affects the fetch, which no channel of
this family runs.

## The request a round sends

The round body is the request the ordinary path would send, with two changes:

- Every hosted `web_search*` and `web_fetch*` entry this round took over leaves
  `tools`; every client tool stays exactly as written, and so does a hosted
  `web_search*` the channel runs itself. A `tool_choice` that selects a hosted
  web tool this round took over is dropped, because the tool the round offers is
  a function tool the choice cannot select; a choice naming a search the channel
  runs stays, because the upstream was given that tool. The protocol states the
  forced tool either as its own entry (`{"type":"web_search"}`) or as a function
  entry naming it (`{"type":"function","name":"web_search"}`), so both members are
  read and either one can name the selected tool.
- One function tool per hosted tool this round took over is appended, from the
  definitions the chat middle layer publishes (`service/websearch/server_tools.go`),
  so both lanes offer the model one description and one schema per tool:

```json
{
  "type": "function",
  "name": "__newapi_web_search",
  "description": "Search the web for relevant pages.",
  "parameters": {
    "type": "object",
    "properties": {
      "query": { "type": "string" },
      "count": { "type": "integer", "minimum": 1, "maximum": 20 }
    },
    "required": ["query"],
    "additionalProperties": false
  }
}
```

```json
{
  "type": "function",
  "name": "__newapi_web_fetch",
  "description": "Fetch a public HTTP(S) web page and return its text as Markdown. ...",
  "parameters": {
    "type": "object",
    "properties": {
      "url": { "type": "string" },
      "offset": { "type": "integer", "minimum": 0 },
      "max_chars": { "type": "integer", "minimum": 1, "maximum": 400000 },
      "include_links": { "type": "boolean" }
    },
    "required": ["url"],
    "additionalProperties": false
  }
}
```

Only a tool this round took over is offered: the loop executes what the model
asks for, and a fetch nobody declared would let the model read pages the client
never asked about. A call's arguments are reduced to the members the injected
schema of that tool publishes before they reach the tool contract, because the
contract decodes them with `DisallowUnknownFields`; a model that invents another
member reaches the tool as the members it names.

A `__newapi_web_fetch` call runs through `/v1/tools/fetch` with `url` and, when
given, `offset`, `max_chars` and `include_links`.

Every round is sent as one document (`stream: false`), whatever the client asked
for, and the client's own `stream` value is restored before the answer is written.
A Gemini body has no `stream` member — that protocol picks streaming from the
request URL and rejects an unknown top-level member — so the override stops short
of it, exactly as `.agents/rules/websearch.md` requires; the round's URL carries
`:generateContent` instead. A bridged channel — one whose adaptor does not serve
the Responses protocol — converts the round body into its native format and
converts the answer back, the same way the ordinary relay does.

History inside the loop uses the ordinary item shapes: `function_call` items
carrying the calls the model made, then one `function_call_output` per call
addressed by `call_id`. An item the vendor published for a tool it ran itself —
its own `web_search_call` for a search this loop left with the channel — is
carried in that history too, exactly as the upstream wrote it, so the next round
reads the search it caused. That last part holds only on a lane that sends the
round as a native Responses document: a converted lane reads its history through
a converter that cannot represent a Responses `web_search_call` and reports the
loss, which a channel whose `tool_loss_policy` is `safe` or `strict` turns into
the request's answer — answering `400` after the fetch it already ran was paid
for. The item therefore reaches the client on every lane and is replayed into the
history only where the protocol can carry it. The model's intermediate text is not
carried either, so each upstream body holds one assistant tool-call turn per
round, which is the shape every chat upstream accepts.

At most three rounds run, and a single round executes at most four web calls (the
whole request at most six), the same bounds the chat and Messages middle layers
apply, so a model that keeps calling the tools is cut off with
`bad_response_body` rather than fanning out unbounded billable calls.

A round ends the loop when it asks for no injected web tool call, or when it asks
for any other tool at all: the client owns that call, so the answer goes out as it
is. A round that asks for a client tool and a web call together still has its web
call executed, but only the client's own items travel, because the injected item
names a tool the client never declared.

## The answer the client reads

Non-streaming: the final round's document with `output` replaced by everything the
earlier rounds produced — the web calls this request ran and the items the vendor
published for the tools it ran itself, in the order those rounds wrote them —
followed by the final round's own items with the calls of the injected tools
removed.

Every round's vendor item is carried, not only the final round's. A round's own
answer prices its completed `web_search_call` items the moment it is read
(`quota.AddRound`), so a vendor search that happens in a round which also asks for
the injected fetch is already billed; dropping its item would take money for
something the client never reads. The answer is the same shape on every lane; only
the history replay above is limited to the lane that sends native Responses
documents.

```json
{
  "id": "resp_...",
  "object": "response",
  "status": "completed",
  "model": "<upstream model>",
  "output": [
    { "type": "web_search_call", "id": "ws_...", "status": "completed",
      "action": { "type": "search", "query": "weather tomorrow" } },
    { "type": "web_search_call", "id": "ws_...", "status": "completed",
      "action": { "type": "open_page", "url": "https://example.test/page" } },
    { "type": "message", "role": "assistant", "status": "completed",
      "content": [ { "type": "output_text", "text": "<the model's answer>" } ] }
  ],
  "usage": { "input_tokens": 21, "output_tokens": 5, "total_tokens": 26 }
}
```

A `web_search_call` item carries only `type`, `id`, `status` and `action`, which
is what the item type publishes (`relaykit/dto/openai_response.go`). Its status is
`completed` for a call that ran and `failed` for one whose result carried an error,
the same reading relaykit applies to a hosted result
(`relaykit/relayconvert/internal/toolconv/response_artifacts.go`). The id carries
the `ws_` prefix relaykit uses for the same item type.

The action states what the call did: a search carries `{"type":"search","query":...}`
and a fetch carries the address it read as
`{"type":"open_page","url":"https://example.test/page"}`. `open_page` is the action
relaykit's own `NormalizeResponsesWebSearchAction` reads for reading one page
(`relaykit/dto/openai_response.go`), and it is what a vendor's billing reader
prices as a fetch (`relay/channel/deepseek/web_search.go:20-35`), so a fetch this
loop ran is billed as a fetch on the way out as well as on the way in. A call whose
action cannot be stated — a search with no query, a fetch with no address — is not
published as an item.

A client that reads only `output_text` is unaffected: the message is still its own
item, and the web call items are placed ahead of it.

Streaming writes the same answer as the protocol's item events:

| order | event | content |
| --- | --- | --- |
| 1 | `response.created` | id, model, `status: in_progress`, empty `output` |
| 2.. | `response.output_item.added` / `response.output_item.done` | one pair per terminal item, in the non-streaming order |
| .. | `response.content_part.added` / `response.output_text.delta` / `response.output_text.done` / `response.content_part.done` | inside a message's added/done pair, one quad per content part, so a client that accumulates text events reads the same text |
| last-1 | `response.completed` | every terminal item, `status: completed`, the round's usage |
| last | — | the stream status is marked done |

The client never sees `__newapi_web_search` or `__newapi_web_fetch`: an item naming
either is dropped from the answer, and the call it asked for is rebuilt as a
`web_search_call` item.

## Failures

A failed web call does not fail the request unless authorization was refused. The
model receives the degraded result the hosted tool reports — a JSON object naming
the failure and its status code — and can answer without it. A call that degraded
is published as a `failed` `web_search_call` item and adds no tool charge.

A 401 or 403 from the authorization step aborts the request instead, because the
caller is not allowed to run the tool at all. That covers a group whose tools
policy is `disabled` and a token whose model allowlist excludes the tools-search
or tools-fetch model.

A call no channel can run answers `unavailable` the same way: the routing that
picks a tools-search or tools-fetch channel fails, the failure becomes the tool
result, and the request settles once with no tool charge. That is why the
interception does not depend on such a channel existing.

A client that declares a function tool named `__newapi_web_search` or
`__newapi_web_fetch` is refused with `400 invalid_request` and told to rename it
when this round injects that name, because an upstream rejects a duplicate tool
name. On a channel that runs the hosted search the search name is not injected,
so a client function of that name is its own: the model's call under it ends the
loop and reaches the client as the client's call.

A request whose only hosted web tool is a search the channel runs itself is not
intercepted: the gate declines, and the request travels as the client wrote it.
A hosted fetch declared beside that search is taken over on its own, so the
request is intercepted for the fetch while the search stays with the vendor.

The retry loop is stopped for the whole request: `service.MarkServerSearchExecuted`
is set by the tool execution, and `DecideRelayRetry` reads that marker before any
other branch. A channel error in a round therefore ends the request instead of
retrying onto another channel, which would run the same tool call twice.

## Billing

Each model round is priced on its own usage through `ServerSearchQuota.AddRound`;
each executed web call is priced once through `PriceServerTool` and added with
`quota.AddTool`. A round the ledger retry sent twice is added once, from the usage
the last attempt reported.

A fetch is priced once per document per request: a second call that reads another
range of a page this request already read runs and answers from the copy the first
read stored, and is not charged again (the rule of M97,
`relay/server_search.go:newFetchCharges`). It also spends no second call slot, so a
model paging a long page is not cut off by the per-request bound.

The request settles once, through `quota.Post` at the end of the loop, which writes
a single consume log publishing `server_search_rounds` (one entry per model round)
and `server_tool_charges` (one entry per executed call, naming the tool model and
the channel that ran it). The handler returns the loop's answer directly and never
reaches `ConsumeResponsesQuota`, so there is no second settlement and no second
log.

## Configuration

Nothing needs to be enabled. The channels that run the calls are chosen by the
ordinary tools routing (group policy, provider preferences,
`selectChannelForRequest` on `tools-search` and on `tools-fetch`), exactly as
`/v1/tools/search` and `/v1/tools/fetch` choose them.

Not covered by this loop: the hosted tools' `filters` and `user_location` members
are not read.
