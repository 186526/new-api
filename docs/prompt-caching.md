# Prompt caching across protocols

The gateway forwards four request dialects (Chat, Responses, Claude Messages,
Gemini) and every pair of them loses something. Prompt caching is the first
casualty, because Anthropic marks a cached prefix with a `cache_control` block
and OpenAI asks for one with `prompt_cache_key`. This note records what the
gateway does with each, and why a wrong default is worse than no cache.

## Breakpoints on the Anthropic side

Administrators can inspect the first changed block, model, channel and key
changes in `other.admin_info.cache_break`. See the [gateway guide](gateway-intelligence.md)
for session identity, retention and the distinction between a missing cache
usage field and a reported zero.

Anthropic caches the prompt prefix up to every block that carries a
`cache_control` marker and rejects a request with more than four markers with a
400. `relaykit/relayconvert/internal/cachebreak` owns the rules:

- `BreaksOf` reports every marked block in request order (system, messages,
  tools).
- `Stamp` writes `{"type":"ephemeral"}` into an unmarked block and leaves an
  existing value alone.
- `Trim` keeps the client's earliest breakpoints when a request carries more
  than four, because those are the ones the client chose on purpose.
- `Inject` marks the last system block, the last tool definition and the
  second-to-last assistant turn, in that order, only when the estimated prefix
  reaches the model's minimum cacheable size (1024 tokens by default). The
  newest assistant turn is never marked: a client rewrites the tail every turn,
  so a breakpoint there pays a cache write on every request.

## Prompt cache hints on the OpenAI side

`prompt_cache_key` reaches every target whose API declares the member: the
OpenAI family (`APITypeOpenAI` covers both the Chat and Responses surfaces;
`APITypeCodex`, the OpenRouter, Xinference, NewAPI, Sub2API and Advanced Custom
adaptors are listed beside it) and Mistral, whose Chat Completions API declares
`prompt_cache_key` and keys its prefix cache on it. `prompt_cache_options` and
`prompt_cache_retention` are OpenAI-only extensions and reach only the OpenAI
family. Mistral rejects an undeclared member with 422, so it receives the key
and neither option. Any other target, and any final Claude or Gemini body,
keeps none of the three. `relay/common/target_request_fields.go` decides this,
and `relay/common/relay_info_request_fields.go` and the typed Responses rewrite
in `relay/request_shape.go` both read the same member groups.

`previous_response_id` and `conversation` reach only an upstream that holds the
response state: the Codex channel and any channel typed as OpenAI whose final
format is Responses. `relay/common/target_request_fields.go` does not inspect
the OpenAI channel's base URL, so an OpenAI-compatible proxy receives both
members too.

## Claude to Chat and Responses

A Claude request carrying `cache_control` keeps the markers on the Chat request
only when the channel opts in through `cache_control_passthrough`
(`ChannelSettings.CacheControlPassthrough`), which the OpenRouter Claude channels
set permanently. A strict OpenAI-compatible upstream answers a `cache_control`
member with a 400, so the default is off and an operator turns it on per
channel.

Responses has no breakpoint member. `ClaudeMessagesRequestToOpenAIResponses`
instead derives `prompt_cache_key` from the `session_id` of Claude Code's
`metadata.user_id` JSON object, truncated to 64 characters
(`claudePromptCacheKeyOf`). A plain string `user_id` names a user rather than a
session, so it is not used; when no `session_id` exists the request is sent
without a key and a conversion diagnostic records it.

## Chat and Responses to Claude

An OpenAI client that targets a Claude channel gets no breakpoints unless the
gateway writes them, so `cachebreak.Inject` runs before the request leaves for
an Anthropic-dialect upstream. The estimate comes from the request the gateway
already counted for pre-consume; below the minimum nothing is marked.

The four-marker limit is enforced at the same point: `Trim` runs after every
converter that may have added markers, including the ones a client sent.

## What is stripped before it leaves

`RemoveDisabledFields` takes `dto.TargetRequestFields` for the final upstream:

- `previous_response_id` and `conversation` are removed unless the final target
  format is Responses and the channel type is Codex or OpenAI.
- `prompt_cache_key` is removed when the target is outside the API types that
  read it (the OpenAI family and Mistral) or speaks Claude or Gemini.
- `prompt_cache_options` and `prompt_cache_retention` are removed when the
  target is not in the OpenAI family, which includes Mistral.

## Channel affinity and key stickiness

A prompt cache lives on one upstream key, so a session that hops between keys
of a multi-key channel reads nothing. Channel affinity therefore stores
`{channelID, keyID}` and resolves the key by a short hash of the key rather
than by its index: deleting a key shifts every later index, while the hash
still finds the surviving key. When the key is gone the request falls back to
the normal round-robin and the binding is rewritten.

A binding's lifetime is shortened only when the upstream actually reports cache
usage and both the read and the write counters are zero for two consecutive
turns. An upstream that omits the fields is not treated as cold, because a
request too short to cache reports nothing at all.
