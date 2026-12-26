# Fetch paging

`web_fetch` reads a public page with one static HTTP GET and returns its text as
Markdown. A page longer than one answer is read in ranges, and the answer says
where the rest of the page is, so a model reads a section at a time instead of
receiving a body that was cut without explanation. Three interfaces serve it —
the injected tool of a chat request, the MCP tool, and `/moonshot.service/v1/fetch`
— and they do not all handle a long page the same way, so each claim below names
which one it is about.

## Arguments

`POST /v1/tools/fetch` also accepts `summary: true` for a structured summary
of the full document before paging. Omit both `offset` and `max_chars` in that
mode. The response retains `title` and `content` and reports `generated`,
`cached` or `fallback` in `summary`. The [gateway guide](gateway-intelligence.md)
describes conditional GET, public sharing, model selection and billing.

The `web_fetch` tool published to the injected chat loop and to MCP takes four
arguments. Only `url` is required.

| Argument | Type | Meaning |
| --- | --- | --- |
| `url` | string | The page to read. HTTP or HTTPS, without credentials. |
| `offset` | integer | The character the answer starts at, counted in characters (runes) from the start of the extracted page. Default 0. |
| `max_chars` | integer | How many characters the answer holds. Between 1 and 400000; a larger value is refused, not silently shortened. |
| `include_links` | boolean | Whether the answer keeps the page's link appendix. Default false. Applies to the in-process extractor; a provider that returns its own page text ignores it. |

A call that names neither `offset` nor `max_chars` is answered with the page
exactly as it did before paging existed, so paging did not change what that
call receives. One exception exists: a URL whose extension names a source file
answers such a call with one page-sized range and a code outline, because a file
is read by declaration rather than by page; `docs/fetch-code.md` states that
behaviour. What becomes of any other whole page depends on which of three
interfaces served the call, and the three do not behave alike:

- The injected `web_fetch` of a chat request passes its result through
  `relay.limitToolResult`, which keeps the head of a result over 64 KiB
  (`maxToolResultBytes`, `relay/server_search.go`) and drops the tail. That cut
  carries no footer and no `Next` line, so a long page read this way ends
  mid-sentence with nothing in what remains saying the rest exists.
- The MCP `web_fetch` tool returns the body whole: `service/mcp/wire_tools.go`
  puts `string(answer.Body)` into the `text` content of the `tools/call` result,
  and nothing in `router/mcp-router.go`, `controller/mcp.go` or `service/mcp/`
  applies a size limit, so a 500,000-character page is delivered as 500,000
  characters.
- `/moonshot.service/v1/fetch` writes the rendered body as the HTTP response and
  never calls `relay.limitToolResult` either. It reads a range from the URL's
  fragment instead of a body member, see below, so a call that names no range
  receives the page whole.

A range is worth asking for on the two interfaces that read one, for two
different reasons. On the injected tool a `max_chars` range is what keeps the
truncation footer inside the 64 KiB cut, which is the difference between a model
that knows the page continues and one that does not. On the MCP tool there is no
cut to stay under; a range there saves the tokens a whole page spends, and the
footer still names where the rest is.

`/v1/tools/fetch` takes the same three members in its JSON body and answers the
same range. `/moonshot.service/v1/fetch` takes one body member, `url`, so its
range travels in the URL's fragment: `#offset=24000&max_chars=24000`, with
`#offset=N` alone reading on for one default range. A fragment with neither
member, such as `#section-2` or a code host's `#L10`, is left to the page, and the
fragment never reaches the upstream. A control fragment that cannot be read — a
negative offset, a zero length, a word where a number belongs, or an escape the
fragment parser refuses — is refused with HTTP 400 before any fetch. An anchor
that names no member keeps whatever it holds, including a `%` the address left
undecoded and a `;` the parser would read as a separator.

`offset` alone reads on from that character and asks for one default range
(24000 characters, `request.DefaultPagingMaxChars`).

## The byte budget behind the default range

`max_chars` and `offset` are counted in characters, but the answer has a budget in
bytes. The budget exists because of one of the three interfaces: the injected
`web_fetch` result of a chat request is cut at 64 KiB of serialized bytes by
`relay.limitToolResult` (`maxToolResultBytes`, `relay/server_search.go`), and that
cut keeps the head of the content. A longer answer there loses its footer, its
`Next` line and its heading outline, and the model reads a silently shortened
page. So one answer spends at most 47 KiB (`maxPagedAnswerBytes`,
`service/websearch/request/local_paging.go`) on the text it shows plus its
footer, measured as JSON-encoded bytes, and the remaining 17 KiB of the 64 KiB is
left for the JSON envelope and the page title. The slice is made below the
interfaces that read a range — by the local fetcher for a page it extracted, and
by `SliceFetchAnswer` in `service/websearch/server_tools.go` for any other
provider — so every interface shares the same budget. A page
answered whole is never trimmed, because a call that names no range is not
sliced at all.

The two units diverge on text that is not ASCII. A page of Chinese prose takes
about three bytes per character; 24000 characters of it encode as 72002 bytes,
over the 64 KiB the injected tool's cut leaves and past the point where the
footer survives there. Such a range is trimmed until it fits, and the footer
names the range the answer really carries, which is shorter than the `max_chars`
that was asked for. The same trim applies to a caller who asks for the 400000
maximum on such a page. Following the `Next` offset always continues from where
the answer stopped, so a trimmed range costs more calls, never a gap.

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
range, the length of the page, the offset that continues it and, on the range that
starts the document, an outline:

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
the answer stopped and which sections are worth jumping to. A later range carries
no outline: the caller read the map on the answer that started the document, and
repeating it there spent up to 8 KiB of every page on a block already read.

## Reading a page in ranges

These steps are for the three interfaces that read a range — the injected tool of
a chat request, the MCP tool and `/moonshot.service/v1/fetch`. The last one names
its offset in the URL's fragment instead of a body member.

1. Call `web_fetch` with `url` and `max_chars` (24000, the default range). The
   answer is the page when it is shorter than that, and a range plus a footer
   when it is not. A call with only `url` asks for no range: on the injected tool
   of a chat request the 64 KiB result limit then cuts a long answer from the
   tail with no marker, and the model reads the surviving head as the whole page;
   on the MCP tool the same call delivers the page entire.
2. Read the footer for the `Next` offset and, on the answer that started the
   document, for the heading outline. Continue by calling `web_fetch` with the
   same `url` and that `offset`. The page is cached, so naming the offset answers
   from the copy already read instead of fetching the URL again; a second call
   with no offset answers the whole cached page — whole, not the first range, and
   on the injected tool again subject to the result limit.
3. To jump to another part of the page instead of reading on, use the offset the
   outline names for it.

One range usually holds several sections. Read the outline before asking for more,
and fetch a range for the section the answer needs rather than reading the page
front to back.

Paging is bounded on purpose, and the bound belongs to one interface. The
injected tool loop of a chat request allows six tool calls per request
(`maxServerToolCalls`, `relay/server_search.go`), so a model can turn a page a
few times inside one request and no more. An unbounded paging loop spends rounds
and quota without producing an answer, which is why the footer names the next
offset and why the outline exists. The MCP tool has no such bound: each
`tools/call` is one JSON-RPC request of its own, so the client decides how many
times it asks, and this limit does not apply to it.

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

Paging is read on two of the three interfaces that serve `web_fetch`, which are
otherwise not alike:

| Interface | Range arguments | A long page with no range |
| --- | --- | --- |
| Injected `web_fetch` of a chat request (`relay/server_search.go`) | read | cut at 64 KiB by `relay.limitToolResult`, tail lost, no footer |
| MCP `web_fetch` (`router/mcp-router.go` → `service/mcp/wire_tools.go`) | read | delivered whole, no size limit |
| `/v1/tools/fetch` (`relay/deepseek_tools_handler.go`) | `offset`, `max_chars`, `include_links` in the body | delivered whole, no size limit |
| `/moonshot.service/v1/fetch` (`router/moonshot_service-router.go:18-31`; the `/pg` alias at `router/relay-router.go:278`) | `#offset=N&max_chars=M` in the URL fragment | delivered whole, no size limit |

The first two share the schema, the description and the parse in
`service/websearch/server_tools.go`; they differ only in what the caller does
with the answer afterwards. The third builds its own query from `url` alone
(`relay/moonshot_service_handler.go`) and renders the page as the response body.

The four interfaces do not say the same thing about a continuation. The injected
loop answers a range of a document it already read without taking a tool call slot
and without charging it again, and its footer says so; an MCP call, a
`/v1/tools/fetch` call and a `/moonshot.service/v1/fetch` call are each their own
request, and their footers name only the offset that continues the page. The
wording is chosen by the `Surface` member of `request.Query`, which every fetch
route sets.

The two HTTP routes take the paging members out of the request before it is
forwarded: members describing how much of the answer to show are not part of the
upstream's document, and the fetch cache keys on the forwarded body, so leaving
them in would split one page into one cache entry per range.
