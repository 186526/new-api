# Claude native web search through the server search middle layer

A `/v1/messages` request may declare Anthropic's hosted `web_search_20250305` tool. Only an upstream that implements that tool can run it. When the selected channel cannot, the gateway answers the search itself: it rewrites the request into ordinary function-tool rounds, runs every search the model asks for through the same authorized entry the `/v1/tools/search` route uses, and renders the final answer back in the Messages protocol — including the `server_tool_use` and `web_search_tool_result` blocks a Messages client expects to read.

The code lives in `relay/server_search_claude.go`, the interception point is in `relay/claude_handler.go` (`ClaudeHelper`), and the channel capability is `pkg/toolcatalog`'s `ServesClaudeWebSearch`.

## When the request is intercepted

`shouldUseClaudeServerSearch` requires all of the following:

- The relay format is Claude (`/v1/messages`).
- The request carries at least one client message and a hosted tool entry — a `web_search*` search, or a hosted `web_fetch*`.
- Neither the global `PassThroughRequestEnabled` nor the channel's `pass_through_body` is on.
- `toolcatalog.ServesClaudeWebSearch(channelType)` is false.
- `common.EndpointSupportFor(channelType).Claude` is true, so the Messages protocol can reach the upstream at all.
- No other middle layer already owns this request (`server_search_owner`).

The gate does **not** require a channel that offers the tools-search contract. That contract is resolved per search, at execution time, by the same routing `/v1/tools/search` uses; a search no channel can run degrades into a `web_search_tool_result_error` the model reads (see Failures). Requiring the contract at the gate instead meant a hosted tool on a channel without it reached the upstream, which dropped the tool and answered 200 with text the model wrote about being unable to browse.

A hosted fetch is read from the raw `tools` member, because `dto.ProcessTools` collects only the `web_search*` prefix into its hosted list (`relaykit/dto/claude.go`). A request that declares only `web_fetch` or `web_fetch_20250910` is therefore intercepted too, and refused by `installClaudeSearchTool` with `400 invalid_request`.

A channel is treated as able to run the hosted tool itself when its type is Anthropic, AWS Bedrock, Vertex AI, Ali, DeepSeek, or MiniMax. The test is whether the endpoint the channel sends a Messages request to executes `web_search_20250305` and reports it in `usage.server_tool_use.web_search_requests`, not whether this tree prices the answer: stripping the tool from a channel that runs it removes a working search.

- Ali's DashScope endpoint runs the tool on `/apps/anthropic/v1/messages` and needs the `cc_entrypoint=cli` marker the adaptor adds, so it must keep the client's bytes.
- DeepSeek documents the tool on its own Messages endpoint ([reference](https://api-docs.deepseek.com/api/create-message/)), and `relay/channel/deepseek/adaptor.go` sets `WebSearchBillingKey` to `deepseek_search` for exactly that path.
- MiniMax's server tools guide names `web_search_20250305` as the one server tool its Messages endpoint executes ([guide](https://platform.minimax.io/docs/guides/server-tools)).

Moonshot stays on the middle layer, and not for a billing reason. Its Messages reference ([reference](https://platform.kimi.ai/docs/api/messages)) documents client tools only — the response block list is `thinking`, `text` and `tool_use`, with no `server_tool_use` or `web_search_tool_result`, and `tools` has no hosted entry. Third-party reports that the endpoint executes the tool do not agree with the vendor reference, so the search is answered here, where it is also priced.

Zhipu GLM stays on the middle layer too: its Anthropic-compatible endpoint accepts the tool, but the blocks third parties report back (`server_tool_use` naming `web_search_prime`, a `tool_result` carrying a Python-repr string) are not the Anthropic pair, and other reports say the tool is ignored. The search runs through the GLM Chat `web_search` encoder in `relay/channel/zhipu_4v/web_search.go` instead. VolcEngine, Ollama, Perplexity, Mistral, VLLM and SGLang reach the protocol by conversion or over a proxy address, so none of them can promise the hosted tool runs.

The decision is made from the channel type, never from the base URL, so a Claude-compatible gateway that is not one of these channels is served by the middle layer.

There is no "off" value for this interception. `dto.ChannelSettings.ServerSearch` admits only the empty string, `fallback`, and `always`; the hosted tool on a channel that cannot run it is always intercepted. To obtain the upstream's own behaviour, put the request on a channel of one of the six types above, or turn on pass-through body for that channel.

## The request a round sends

The round body is the client's own Messages request with two changes:

- Every hosted `web_search*` entry leaves `tools`; every client function tool stays exactly as written; a hosted `tool_choice` is dropped.
- One function tool is appended:

```json
{
  "name": "__newapi_web_search",
  "description": "Search the web for relevant pages. Pass one query per call.",
  "input_schema": {
    "type": "object",
    "properties": { "query": { "type": "string" } },
    "required": ["query"],
    "additionalProperties": false
  }
}
```

The schema offers only `query`, because the arguments are read with `DisallowUnknownFields`. The client's `allowed_domains` and `blocked_domains` therefore travel in the description as guidance, not as arguments the model can set.

History inside the loop uses the ordinary tool shapes: the assistant turn carries the `tool_use` blocks the model wrote, and the next user turn carries one `tool_result` per call, addressed by `tool_use_id`. Every round is non-streaming (`stream: false`) and every round's prompt is estimated when `CountToken` is on. The client's own `stream` value is restored before the answer is written.

A round stops the loop when it asks for no `__newapi_web_search` call, or when it asks for any other tool at all: the client owns that call, so the answer goes out as it is. A round that asks for a client tool and a search together still has its search executed; the answer carries the search pair first and then the client's own blocks, and the injected block itself is always dropped, because the client never declared that tool. At most three rounds run, and a single round executes at most four searches (the whole request at most six), the same bounds the chat middle layer applies, so a model that keeps searching is cut off with `bad_response_body` rather than fanning out unbounded billable searches.

A request that declares a hosted fetch tool (`web_fetch_20250910`) is refused with `400 invalid_request` instead of silently losing that tool: this path offers only a search, and an upstream told to run a fetch would answer a call the client never made. The refusal covers a request that declares a fetch beside a search and one that declares only a fetch.

## The answer the client reads

Non-streaming:

```json
{
  "id": "msg_...",
  "type": "message",
  "role": "assistant",
  "model": "<upstream model>",
  "content": [
    { "type": "server_tool_use", "id": "toolu_...", "name": "web_search", "input": { "query": "..." } },
    { "type": "web_search_tool_result", "tool_use_id": "toolu_...",
      "content": [ { "type": "web_search_result", "url": "...", "title": "..." } ] },
    { "type": "text", "text": "<the model's answer>" }
  ],
  "stop_reason": "end_turn",
  "stop_sequence": null,
  "usage": { "input_tokens": 21, "output_tokens": 5,
             "server_tool_use": { "web_search_requests": 1 } }
}
```

One `server_tool_use` and one `web_search_tool_result` pair is written per search that **ran**, in the order they ran, ahead of the blocks the final round answered with. A search a bound refused still gets its pair, carrying a `web_search_tool_result_error`, but does not count toward `web_search_requests`.

A result row carries only `type`, `url`, and `title`, and the two members it leaves out are left out for different reasons. `encrypted_content` cannot be produced at all: it is the vendor's opaque continuation state for a search this layer never sent, so there is nothing to carry. `page_age` is omitted because the value available is in the wrong format: Anthropic's `page_age` is a human-readable relative time such as `2 days ago`, while the tools-search answer this layer reads supplies a calendar date such as `2026-12-15` (`Date` in `service/websearch/response/tools_search.go`). Copying that date into `page_age` would state something the field does not mean, which is worse than leaving it out.

`stop_sequence` is the upstream answer's own member, forwarded as it was written. The final round's answer is a complete Messages document in both modes, so the sequence the upstream reported travels unchanged and agrees with the `stop_reason` beside it: an answer that ended on a requested sequence names that sequence here exactly as the plain relay does.

Streaming writes the same message as Messages events with strictly increasing block indices:

| order | event | content |
| --- | --- | --- |
| 1 | `message_start` | id, model, empty content, usage |
| 2.. | `content_block_start` / `content_block_delta` (`input_json_delta`) / `content_block_stop` | one `server_tool_use` block per search |
| .. | `content_block_start` / `content_block_stop` | the matching `web_search_tool_result` block, no deltas |
| .. | one triple per block | the model's own `text` and `tool_use` blocks, text as one `text_delta` and tool input as one `input_json_delta` |
| last-1 | `message_delta` | `stop_reason`, `stop_sequence`, `usage.server_tool_use.web_search_requests` |
| last | `message_stop` | — |

The client never sees `__newapi_web_search`: a block naming it is dropped from the answer, and the search it asked for is rebuilt as the `web_search` pair. That holds for a round that mixed a client call with a search too — the client's own blocks travel, the injected one does not.

`message_start` carries the start frame's usage: the prompt the last round sent, no completion, and no search count, because nothing has been generated when the message opens. The finished counts, including `usage.server_tool_use.web_search_requests`, arrive with `message_delta`.

## The client's own search tool

An agent such as Claude Code runs its own web search: the model writes a `WebSearch` `tool_use`, the client runs the search, and the next request carries a `tool_result` whose text ends in `Links: [...]`. A gateway in front of this relay (CPA, LiteLLM and the like) may forward that result with an empty link list, and an upstream model then reads the history as a search that never happened: it asks again, the client answers with nothing again, and the turn ends with the model saying it did not search.

`relay/claude_client_search.go` fills that result in before the request reaches the upstream. It is not a tool loop: the tools, the stream and the channel stay the ones the request chose, and the model reads the request the client sent with one member changed.

- It reads only the last `user` message, and only the `tool_result` blocks whose `tool_use_id` names a `tool_use` of a client tool called `WebSearch` (or `mcp__<server>__WebSearch`). The value of the last `Links:` member in the result text is read as a JSON array, across lines; a result with no such member, one that is not an array, one carrying a `url`, or one marked `is_error` is left alone. An earlier empty result is history and is never refilled, so a follow-up question does not rerun searches the user has moved past.
- Each empty query runs once through `executeSearchCall`, the same authorized entry, provider selection and price the injected loops use, and is bounded to four searches per request. A search that finds nothing, fails or is refused leaves the client's result as written.
- A filled result replaces the client's text with `Web search results for query: "<query>"`, a blank line, and `Links: [{"title": ..., "url": ...}]`.
- The message slice is copied before the result is written: the controller reuses the request across attempts, so the body it holds keeps the client's own result and every attempt writes its own copy. A retry writes the earlier attempt's search from the ledger instead of running and paying for it again.

The search is priced beside the request it was run for: the ledger travels in the context (`constant.ContextKeyClientSearchBackfill`) and `PostTextConsumeQuota` prices it with the text charge, so the consume log carries `server_tool_calls` and `server_tool_charges` for a request that itself answered as the model.

## Tool calls in the consume log

Every loop publishes what it ran, beside what it cost:

- `server_tool_charges` (unchanged) totals the quota a request spent on tools, one entry per tool model and channel.
- `server_tool_calls` lists each execution: `tool` (`web_search` or `web_fetch`), `contract` (`tools/search`, `tools/fetch`, `alpha/search`, `moonshot/search`, `moonshot/fetch`), `provider`, `outcome` (`success`, `empty`, `upstream_error` or `unavailable`), `cache_hit`, `channel_id` (the tool channel, or 0 for a global credential or the in-process fetcher), `quota` and the tool `model`.

The loops also set `info.ToolExecution` once their answer has been written, so a looped request is found by the log page's tool endpoint filter (`model/log.go`, `applyToolContractLogFilter`) beside a request that called the tool route itself. That filter reads `other.server_tool_calls` as well as `other.tool_execution.contract`.

## Failures

A failed search does not fail the request unless authorization was refused. The result block carries an error instead:

```json
{ "type": "web_search_tool_result", "tool_use_id": "toolu_...",
  "content": { "type": "web_search_tool_result_error", "error_code": "unavailable" } }
```

`error_code` is one of `unavailable` (any other failure), `too_many_requests` (upstream 429), `invalid_tool_input` (upstream 400), or `max_uses_exceeded` when the client's `max_uses` is reached. The model receives the degraded tool result and can answer without it. A 401 or 403 from the authorization step aborts the request instead, because the caller is not allowed to run the tool at all.

A search no channel can run answers `unavailable` the same way: the routing that picks a tools-search channel fails, the failure becomes the tool result, and the request settles once with no tool charge. That is the case a model channel on a type with no tools-search binding reaches, and it is why the interception does not depend on such a channel existing.

`max_uses` bounds the number of searches **executed**: a call past the limit is answered as `max_uses_exceeded` without being sent, so it is not billed. The per-round call bound and the request-wide bound answer `unavailable` in the same way. None of these refused calls is counted in `usage.server_tool_use.web_search_requests`.

## Billing

Each model round is priced on its own usage through `ServerSearchQuota.AddRound`; each executed search is priced once through `PriceServerTool` and added with `quota.AddTool`. The request settles once, through `quota.Post`, which writes a single consume log. That log publishes `server_search_rounds` (one entry per model round) and `server_tool_charges` (one entry per executed search, naming the tool model and the channel that ran it). `PostTextConsumeQuota` is never called on this path, so the loop cannot write one log per round.

A search that was not executed — degraded, or past `max_uses` — adds no tool charge.

The retry loop is stopped for the whole request: `service.MarkServerSearchExecuted` is set by the search execution, and `DecideRelayRetry` reads that marker before any other branch. A channel error in a search round therefore ends the request instead of retrying onto another channel, which would run the search twice.

## Configuration

Nothing needs to be enabled. The channel that runs the searches is chosen by the ordinary tools-search routing (group policy, provider preferences, `selectChannelForRequest` on `tools-search`), exactly as `/v1/tools/search` chooses it. A group whose tools policy is `disabled` refuses the search, which surfaces as the abort case above.

## 服务端分类检查（safeguards）

Anthropic 的 `safeguards` 和 `safeguard_results` 表示 Anthropic 上游对请求作出的分类结果。网关不会生成这两个成员，也不会把网关自己的判定写入其中，因为转发到 OpenAI、Gemini 或其他渠道时，上游无法兑现 Anthropic 的分类语义（`setting/safeguard_setting/config.go:1-8`）。网关自己的判定写在 `newapi_safeguard_classifier` 成员里，与 Claude 请求的 `safeguards` 无关，转换到 Chat 与 Responses 时连同 `safeguards` 一起丢弃（`relaykit/relayconvert/internal/claude_messages/safeguards_omit_test.go:15-45`）。网关保留 Claude 请求里未建模的顶层成员，未知成员随请求原样转发到同一个通道（`relaykit/dto/claude.go:245-350`）；`safeguard_results` 只出现在上游的响应里，网关不解析也不重写。

网关使用独立成员 `newapi_safeguard_classifier` 发布自己的工具调用检查结果。该成员记录判定来源、后端、模型、状态、动作、是否标记和逐项解释（`relay/safeguard_autoinject.go:119-135`）。管理员可以通过 MCP 工具 `safeguard_classifier` 或 `POST /v1/tools/safeguard` 手动检查待执行的工具调用；启用自动判定后，网关也在原请求首次发送前检查一次，并把结果用于响应注记或本地拒绝（`service/mcp/wire_tools.go:25-105`，`router/relay-router.go:143`，`controller/relay.go:200-208`）。计费、两种后端和动作的完整说明见 [safeguard-classifier.md](safeguard-classifier.md)。
