# Source files read by declaration

`web_fetch` answers a source file with a range of its text and an outline of its
declarations. The outline names the character range every declaration occupies,
so a caller reads one function by passing that range instead of paging to it.
This document covers what a text fetch answers, how a declaration is found, and
what the outline costs.

## What is read as text

The fetcher chooses a reader by the response's media type. HTML is parsed and
rendered to Markdown. Every other text type is passed through after charset
decoding and the character cap:

- `text/plain`, `text/markdown`, JSON, XML, RSS, Atom, YAML and CSV;
- a source file's own media type: `text/typescript`, `application/javascript`,
  `text/css`, `text/x-go`, `text/x-python`, `text/x-sql`, `text/x-patch`,
  `application/toml` and the rest of `localTextMediaTypes`
  (`service/websearch/request/local_media.go`).

A body whose header names `application/octet-stream` is decided by its bytes:
the first 512 bytes are checked for a NUL or a C0 control character, and a body
without one is served as text (`localLooksLikeText`, `local_source.go`). A body
with no `Content-Type` at all is read as markup, which is right for a page; when
its address names a source file and its bytes are text, it is served as text
instead, because the HTML parser eats a generic's angle brackets. A PDF, an image
or an archive keeps its own answer (`localResponseKind`, `local_response.go`).

A text answer carries a title taken from the address — the last path segment, or
the host when the address names no file — because the body holds no `<title>` for
the parser to read (`localSourceTitle`, `local_source.go`). A redirect that lands
on a link naming no file, which is what an object store's signed URL is, does not
rename the document: the language, the outline and the title are read from the
address asked for when the address the redirect finished at carries no extension
(`localTextAddress`, `local_source.go`).

## The outline a footer carries

A text document's footer maps one of three things, decided by the address's
extension (`localTextOutlineMode`):

| Address | Footer |
| --- | --- |
| a source extension (`.go`, `.ts`, `.py`, `.rs`, `.java`, `.c`, `.cpp`, `.cs`, `.php`, `.sh`, `.swift`, `.scala`, `.dart`, …) | a code outline |
| `.md` or `.markdown`, or the media type `text/markdown` | the heading outline a page gets |
| anything else | no outline |

A `.txt` file, a JSON body and a CSV export get no outline: a `#` at the start of
a line there is the document's own text, and listing those lines as sections
filled the footer with a table of contents of comments. An extracted HTML page
keeps its heading outline whatever its address, because the extractor wrote those
headings.

The code outline is written as one entry per declaration:

```
Code outline (go, 887 lines, 32903 chars). Each entry names its own range: read one with offset and max_chars.
- const localBrowserUserAgent | offset=2410 len=178
- type localRequester | offset=3120 len=140
  - func localRequester.Fetch | offset=4180 len=2760
- func FetchPageText | offset=7420 len=310
```

Each entry states `offset` and `len` in characters, counted from the start of the
answer's text, which is the same unit `offset` and `max_chars` take. A caller
reads one declaration by passing the entry's `offset` as `offset` and its `len`
as `max_chars`; nothing is counted in lines, so no conversion is needed.

The outline is bounded at 80 entries and 8 KiB. A file with more declarations is
read as a page: its outline would name a list rather than the code.

## Finding a declaration

The scan is tolerant rather than exact. A fetch reads whatever bytes the target
served, including a file cut at the read limit or a snippet pasted without its
package clause, and a grammar-based parser rejects the whole document on the first
syntax error.

`local_codegraph_mask.go` blanks every comment and string literal in place, so a
brace or a keyword inside one is not read as code. A quote is a literal only where
the language puts nothing else there: Rust writes a lifetime `'a` with the same
character as a string, so its apostrophe quotes only a one-character literal such
as `'{'`, and Python writes an apostrophe inside a word. A backslash escapes a
multi-line string's delimiter everywhere except in Go's backtick literal.

`local_codegraph_brace.go` counts the braces outside them and records a declaration
only at the file's top level or one container deep — a method in a class, a
function in an `impl` block — and never inside a function body. A brace between
parentheses is part of the signature rather than the body: `func Foo(v
interface{})`, `func Bar(x struct{ A int })` and a destructured parameter list all
open and close before the body's brace. A signature that ends without an operator
may still own a line that is only `{`, which is how C and C# write a class and a
method; a cut file's last open block ends at the last line read.

`local_codegraph_indent.go` reads Python, whose declarations end where the indent
returns; a docstring and an indented comment are part of the declaration's range
even though the masker blanks them. `local_codegraph_languages.go` states each
language's comment syntax, string delimiters and declaration keywords.

A file that is a handful of very long lines is bundled or generated, so it answers
no outline (`localLooksMinified`, `local_codegraph_scan.go`). A language the
keyword table does not name answers no outline either.

## The first answer to a bare URL

A source file read through the injected tool or MCP with no `offset` and no
`max_chars` is answered with one page-sized range and the outline
(`localAnswersWithOutline`, `local.go`). Handing the file over whole would either
pass the tool result limit — whose cut keeps the head and drops the outline — or
spend the caller's context on code it did not ask for.

A later range is answered with that range alone: the caller already holds the
outline it used to choose the offset. `/moonshot.service/v1/fetch` keeps the whole
page, because it publishes no range to continue with.

The outline is measured against the same 47 KiB budget as the rest of an answer
(`maxPagedAnswerBytes`, `local_paging.go`), so a file's first answer never passes
the tool result limit and never loses its outline to that cut.
