# Fetch paging

`web_fetch` reads a public page with one static HTTP GET and returns its text as
Markdown. A page longer than one answer is read in ranges, and the answer says
where the rest of the page is, so a model reads a section at a time instead of
receiving a body that was cut without explanation.

## Arguments

`web_fetch` takes four arguments. Only `url` is required.

| Argument | Type | Meaning |
| --- | --- | --- |
| `url` | string | The page to read. HTTP or HTTPS, without credentials. |
| `offset` | integer | The character the answer starts at, counted in characters (runes) from the start of the extracted page. Default 0. |
| `max_chars` | integer | How many characters the answer holds. Between 1 and 400000; a larger value is refused, not silently shortened. |
| `include_links` | boolean | Whether the answer keeps the page's link appendix. Default true. Applies to the in-process extractor; a provider that returns its own page text ignores it. |

A call that names neither `offset` nor `max_chars` receives the whole extracted
page, exactly as it did before paging existed, so `/moonshot.service/v1/fetch`
and every other caller that passes only `url` is unchanged.

`offset` alone reads on from that character and answers one page-sized range
(24000 characters).

## The truncation footer

A range that does not reach the end of the page ends with a footer that names the
range, the length of the page, the offset that continues it, and a heading
outline:

```
[TRUNCATED: showing chars 0..24000 of 128450 (18%). Remaining: 104450 chars.]

Next: call web_fetch again with the same url and offset=28140 to read the rest of the page.

Heading outline (offset | heading):
- offset=2640 | Installation
- offset=9210 | Configuration
- offset=28140 | 4. Authentication & Tokens
- offset=44020 | Troubleshooting
```

Every offset in the footer is an offset into the whole page, not into the range,
so a model asks for `offset=28140` and lands on that heading. A level-1 heading is
left out of the outline because it is the document's title, which is already the
answer's title. At most 40 headings are listed, and the rest are counted.

## Reading a page in ranges

1. Call `web_fetch` with `url`. The answer is the whole page when it is short and
   a first range plus a footer when it is long.
2. To continue, call `web_fetch` with the same `url` and the `offset` the footer
   names. Do not fetch the URL again without an offset: the page is cached, and
   a second call with no offset answers the same first range.
3. To jump to a section, use the offset the outline names for it.

Paging is bounded on purpose. The server-tool loop allows six tool calls per
request (`relay/server_search.go`), so a model can turn a page a few times inside
one request and no more. An unbounded paging loop spends rounds and quota without
producing an answer, which is why the footer names the next offset and why the
outline exists: one fetch per section, not a scan.

## What the fetch does not do

The fetch is one static HTTP GET. It runs no JavaScript, follows no login and
sends no cookies, so a page that builds its body in the browser, or a page behind
a paywall or a challenge page, returns little or nothing. A non-2xx answer is
reported with the target's own status.

## Where it is implemented

- `service/websearch/server_tools.go` publishes the schema and the description,
  parses the arguments with `DisallowUnknownFields`, and cuts an answer from any
  provider down to the requested range.
- `service/websearch/request/local_paging.go` holds the slice, the footer and the
  heading outline.
- `service/websearch/request/local.go` caches the whole extracted page and slices
  it after the cache lookup, so turning a page never reads the source again. Its
  cache key is the extraction mode: the read limit, the user agent, whether the
  link appendix is kept, and the address without its bare `#fragment`.

## Scope

Paging is served on the server-tool surface: the MCP `web_fetch` tool
(`router/mcp-router.go`) and the injected `web_fetch` of a chat request
(`relay/server_search.go`). The HTTP route `/v1/tools/fetch` does not read the two
paging members yet: `relay/deepseek_tools_handler.go` builds its query without
them, so a caller of that route receives the whole page. Wiring it means copying
`offset` and `max_chars` into the query it builds, which is a separate change.
