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

A call that names neither `offset` nor `max_chars` is answered with the page
exactly as it did before paging existed, so paging did not change what that
call receives. What it receives depends on the surface: on the server-tool
surface — the MCP `web_fetch` tool and the injected tool of a chat request — the
answer goes through `relay.limitToolResult`, which cuts a document over 64 KiB
from the tail with no footer and no `Next` line in what remains. `/moonshot.service/v1/fetch`
answers the body directly and applies no such cut, so it always receives the
whole page. On the server-tool surface a long page is therefore read by naming
`max_chars`; on `/moonshot.service/v1/fetch` there is nothing to page for, which
is why that route does not publish `offset` or `max_chars`.

`offset` alone reads on from that character and asks for one default range
(24000 characters, `request.DefaultPagingMaxChars`).

## The byte budget behind the default range

`max_chars` and `offset` are counted in characters, but the answer has a budget in
bytes. The injected `web_fetch` result is cut at 64 KiB of serialized bytes by
`relay.limitToolResult` (`maxToolResultBytes`, `relay/server_search.go`), and that
cut keeps the head of the content: a longer answer loses its footer, its `Next`
line and its heading outline, and the model reads a silently shortened page. So
one answer spends at most 47 KiB (`maxPagedAnswerBytes`,
`service/websearch/request/local_paging.go`) on the text it shows plus its
footer, measured as JSON-encoded bytes, and the remaining 17 KiB of the 64 KiB is
left for the JSON envelope and the page title.

The two units diverge on text that is not ASCII. A page of Chinese prose takes
about three bytes per character; 24000 characters of it encode as 72002 bytes,
over the tool result budget and past the point where the footer survives. Such a
range is trimmed until it fits, and the footer names the range the answer really
carries, which is shorter than the `max_chars` that was asked for. The same trim
applies to a caller who asks for the 400000 maximum on such a page. Following the
`Next` offset always continues from where the answer stopped, so a trimmed range
costs more calls, never a gap.

The page title is written into the same JSON document as the text, and the page
chooses it through `<title>`. It is therefore clamped at 512 characters: a page
that names itself in a paragraph would otherwise spend the answer's budget on its
name and push the footer past the same 64 KiB limit. A real title — a search
result shows about 60 characters, and every title in the recorded corpus is
shorter than 100 — is carried whole. A call that names neither `offset` nor
`max_chars` is answered with the page untouched, so it keeps the title exactly as
the page wrote it; a paged answer carries the clamped title.

## The truncation footer

A range that does not reach the end of the page ends with a footer that names the
range, the length of the page, the offset that continues it, and a heading
outline:

```
[TRUNCATED: showing chars 0..24000 of 128450 (18%). Remaining: 104450 chars.]

Next: call web_fetch again with the same url and offset=24000 to read the rest of the page.

Heading outline (offset | heading):
- offset=2640 | Installation
- offset=9210 | Configuration
- offset=28140 | 4. Authentication & Tokens
- offset=44020 | Troubleshooting
```

The range the footer names always ends where the answer's text ends, and the
`Next` offset is that same end, so following it reads on from the last character
shown rather than leaving a gap. Every offset in the footer is an offset into the
whole page, not into the range, so a model asks for `offset=28140` and lands on
that heading. A level-1 heading is left out of the outline because it is the
document's title, which is already the answer's title. At most 40 headings are
listed, each heading is shortened to 100 characters, and the outline stops at
8 KiB; the entries it leaves out are counted.

The footer is the part to read after a truncated first page: it names both where
the answer stopped and which sections are worth jumping to.

## Reading a page in ranges

1. Call `web_fetch` with `url` and `max_chars` (24000, the default range). The
   answer is the page when it is shorter than that, and a range plus a footer
   when it is not. A call with only `url` asks for no range: on a long page the
   tool result limit then cuts the answer from the tail with no marker, and the
   model reads the surviving head as the whole page.
2. Read the footer for the `Next` offset and for the heading outline. Continue by
   calling `web_fetch` with the same `url` and that `offset`. The page is cached,
   so naming the offset answers from the copy already read instead of fetching
   the URL again; a second call with no offset answers the whole cached page,
   which on a long page is again cut without a footer, not the first range.
3. To jump to another part of the page instead of reading on, use the offset the
   outline names for it.

One range usually holds several sections. Read the outline before asking for more,
and fetch a range for the section the answer needs rather than reading the page
front to back.

Paging is bounded on purpose. The server-tool loop allows six tool calls per
request (`relay/server_search.go`), so a model can turn a page a few times inside
one request and no more. An unbounded paging loop spends rounds and quota without
producing an answer, which is why the footer names the next offset and why the
outline exists.

## What the fetch does not do

The fetch is one static HTTP GET. It runs no JavaScript, follows no login and
sends no cookies, so a page that builds its body in the browser, or a page behind
a paywall or a challenge page, returns little or nothing. A non-2xx answer is
reported with the target's own status.

## Where it is implemented

- `service/websearch/server_tools.go` publishes the schema and the description,
  parses the arguments with `DisallowUnknownFields`, and cuts an answer from any
  provider down to the requested range.
- `service/websearch/request/local_paging.go` holds the slice, the byte budget,
  the footer and the heading outline.
- `service/websearch/request/local.go` caches the whole extracted page and slices
  it after the cache lookup, so turning a page never reads the source again. Its
  cache key is the extraction mode: the read limit, the user agent, whether the
  link appendix is kept, and the address without its bare `#fragment`.
- `service/websearch/request/cache_admin.go` normalises a forward-scope URL the
  same way, so clearing a page with the URL a browser shows — fragment included —
  reaches the entry the fetch wrote.

## Scope

Paging is served on the server-tool surface: the MCP `web_fetch` tool
(`router/mcp-router.go`) and the injected `web_fetch` of a chat request
(`relay/server_search.go`). `/moonshot.service/v1/fetch` answers the page directly
and does not read the paging members, so it receives the whole page and needs no
range. The HTTP route `/v1/tools/fetch` does not read them yet either: it builds
its own query without them, so a caller of that route receives the whole page.
Wiring it means copying `offset` and `max_chars` into the query it builds, which
is a separate change.
