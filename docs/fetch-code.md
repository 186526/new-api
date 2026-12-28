# Source files read by declaration

`web_fetch` answers a source file with a range of its text and an outline of its
declarations. The outline names the character range every declaration occupies,
so a caller reads one function by passing that range instead of paging to it.
This document covers what a text fetch answers, how a declaration is found, and
what the outline costs.

## What is read as text

The fetcher chooses a reader by the response's media type. HTML is parsed and
checked for a single-file view before ordinary pages are rendered to Markdown.
Text files keep their whitespace after charset decoding and the character cap.
The accepted media types include plain text, Markdown, JSON, XML, RSS, Atom,
YAML, CSV and source types such as `text/typescript`, `application/javascript`,
`text/x-go`, `text/x-sh` and `text/x-python`. See `localTextMediaTypes` and
`localSourceMediaTypes` in `service/websearch/request/local_media.go`.

A body whose header names `application/octet-stream` is decided by its bytes:
the first 512 bytes are checked for a NUL or a C0 control character, and a body
without one is served as text (`localLooksLikeText`, `local_source.go`). A body
with no `Content-Type` at all is read as markup, which is right for a page; when
its bytes look like text and either the address identifies code or the first
line names a known interpreter, the file reader preserves literal angle brackets. A PDF, an image
or an archive keeps its own answer (`localResponseKind`, `local_response.go`).

A text answer carries a title taken from the address — the last path segment, or
the host when the address names no file — because the body holds no `<title>` for
the parser to read (`localSourceTitle`, `local_source.go`). A redirect that lands
on a link naming no file, which is what an object store's signed URL is, does not
rename the document: the language, the outline and the title are read from the
address asked for when the address the redirect finished at carries no extension
(`localTextAddress`, `local_source.go`).

A GitHub blob address (`https://github.com/{owner}/{repo}/blob/{ref}/{path}`) is
rewritten to `https://raw.githubusercontent.com/{owner}/{repo}/{ref}/{path}`
before the request is sent (`localFetchTarget`, `local.go`). The blob page is a
viewer whose markup wraps the file, so fetching it answers the viewer rather than
the file. A ref holding a slash cannot be told from the path by the URL's syntax,
so every segment after `blob` is kept and the raw host resolves the branch; an
address with a `/tree/` segment, a trailing slash or a non-GitHub host is left as
it is.

## The extractor recognizes file views by structure

`local_code_view.go` looks for one main code area with evidence such as a file
name, language label, sequential line numbers or a file action. Independent prose,
multiple examples, directory listings and comparisons keep the Markdown renderer.
Login, challenge and refusal checks still apply. The viewer rules use no host or
path patterns.

`local_file_view_lines.go` reads text nodes in preformatted blocks, nested
highlighting, line elements and two-column tables. It keeps decoded entities,
tabs, blank lines and trailing spaces. Only layout line numbers, generated hints
and placeholder separators are removed. A complete file returns its name and
text without fences or a link appendix, even with `include_links` enabled.

An incomplete view can report loading, folding, truncation or missing lines.
`local_raw_link.go` resolves a unique visible raw or download link against the
final page URL. The link and its redirects must identify the same filename,
use HTTP(S) without credentials, keep HTTPS on secure pages and stay within
the same registrable domain. The protected HTTP client makes at most one
additional download, with the time and byte budgets left by the first request.
`local_raw.go` accepts a complete text response. A failure returns the original
readable page uncached. An empty page remains an error. The download stays
inside the original Fetch call and adds no separate charge.

## The extractor chooses the outline once

`localFileView.filePage` in `local_source.go` selects the outline before caching.
The final file extension takes precedence, with the requested extension used
when a redirect loses it. Extensionless files can carry an explicit source
media type, a first-line interpreter such as `#!/bin/sh`, `#!/usr/bin/env bash`
or `#!/usr/bin/env -S python3 -u`, or a supported viewer language label.
Ordinary keywords do not establish a language.

| Document | Footer |
| --- | --- |
| Recognized source | Code outline when declarations are found |
| Rendered article, Markdown file or Markdown media type | Heading outline |
| Other plain text, JSON and CSV | No outline |

The local cache stores the language and outline mode with the body. Moonshot
and summaries use the classification carried by `FetchMeta.LocalLanguage`.
This also preserves the heading outline for articles served at code-like URLs.

The code outline lists one entry per declaration.

```
Code outline (go, 887 lines, 32903 chars). line is a landmark only: read one with offset and max_chars.
- const localBrowserUserAgent | line=37 offset=2410 len=178
- type localRequester | line=52 offset=3120 len=140
  - func localRequester.Fetch | line=61 offset=4180 len=2760
- func FetchPageText | line=118 offset=7420 len=310
```

Each entry states `offset` and `len` in characters, counted from the start of the
answer's text, which is the same unit `offset` and `max_chars` take. A caller
reads one declaration by passing the entry's `offset` as `offset` and its `len`
as `max_chars`. The `line` value is the line the declaration starts on, printed
as a landmark for a reader; it is not a reading coordinate, so nothing is
converted from it.

The text and structured outline share a limit of 80 entries. The 8 KiB text
budget includes the count of omitted declarations.

## Finding a declaration

The scanner uses the original text to count character offsets even when the
download ends inside a declaration. It locates declarations by line. Several
declarations on one line can share a range or be omitted.

`local_codegraph_shell.go` tracks quotes, command substitutions, parameter
expansions and here documents. The `#` in `${value##pattern}` and `${#value}`
belongs to the expansion. Lines inside `<<EOF`, `<<'EOF'` and `<<-EOF` stay out
of the function list.

`local_codegraph_javascript.go` keeps declarations in immediately invoked
module wrappers and includes async and ordinary functions and arrows assigned
directly to `exports.name`, `module.exports.name` or `module.exports`. It skips
callbacks and references to existing functions. It masks regular expressions
and parameter groups so braces in patterns and defaults cannot end a function.

`local_codegraph_mask.go` blanks every comment and string literal in place, so a
brace or a keyword inside one is not read as code. A quote is a literal only where
the language puts nothing else there: Rust writes a lifetime `'a` with the same
character as a string, so its apostrophe quotes only a one-character literal such
as `'{'`, and Python writes an apostrophe inside a word. A backslash escapes a
multi-line string's delimiter everywhere except in Go's backtick literal.

`local_codegraph_brace.go` counts the braces outside them and records a declaration
only outside every function body — at the file's top level, or inside any number
of container blocks: a method in a class, a method in a class inside a namespace,
a function in an `impl` block. A brace between parentheses is part of the
signature rather than the body: `func Foo(v interface{})`, `func Bar(x struct{ A
int })` and a destructured parameter list all open and close before the body's
brace. A brace after a colon belongs to the signature too, as TypeScript writes
`foo(): { a: number } {` and C++ writes `Foo(int x) : a{1}, b(x) {`; the last
brace on the line is the body when the grouped expression before it closed. A
brace an operator introduces is part of a type expression rather than a body:
`render(): Promise<{ a: number }>;` and `fetch(): Foo & { ok: boolean };` declare
a member of an interface and no body at all. A container's colon writes a base
class rather than a return type (`class A : B {`), so its first brace opens the
container even when that colon wraps onto the next line. A line ending in a colon
continues a signature only when the colon closes a parameter list; C++'s
`public:` and a `case 1:` are labels. A signature that ends without an operator
may still own a line that is only `{`, which is how C and C# write a class and a
method; a cut file's last open block ends at the last line read.

A keyword names a declaration on the line it is read, and a block declaration
(`const (`, `var (`, `type (`) is listed once under the first name inside its
parentheses. A JavaScript or TypeScript method carries no keyword: `listen(port:
number) {`, `async handleRequest(req) {`, `get body() {`, `static create(): Foo
{` and `#privateMethod() {` are read inside a class block and named after it; a
member an interface writes without a body (`render(): { a: number };`) is not a
method. A block that no declaration owns is a control-flow body, so the `if`,
`for`, `while`, `switch` and `catch` statements' contents are not listed. A
C-family function is read from its return type (`static void *persist_malloc(size_t
n)`, `HRESULT STDMETHODCALLTYPE foo()`, `static struct Node *create_node(int x)`),
and recorded only when its body's brace arrives: a prototype ends at its semicolon
and spends no outline entry or entry limit, and so does a forward declaration
declared at the file's top level (`struct Node;`), which C and C++ write but Rust's
`struct Wrapper(pub i32);` and C# 12's `class Name(int x);` do not — those define
the type and are listed. A constructor or a destructor written outside its class
(`Foo::Foo(int x)`, `Foo::~Foo()`) is one of these, and a constructor written inside
it is read even when its initializer list wraps onto the lines below the
signature.

A C-family function is also read when the return type stands on the line above
the name, which is how GNU-style projects write all of them (`static u32` then
`openssl_ops_enc (…)`). A macro body is text the preprocessor expands rather than
code the file defines, so a `#define` and its `\`-continued lines are skipped:
VPP writes a whole family of functions inside one and the template is not what a
reader opens. A `typedef` is listed under the name it defines, which is the last
identifier before its semicolon — or the name inside a function pointer's own
parentheses — and for `typedef struct { … } Point;` the closing brace names it.

`local_codegraph_indent.go` reads Python, whose declarations end where the indent
returns; a docstring and an indented comment are part of the declaration's range
even though the masker blanks them. `local_codegraph_languages.go` states each
language's comment syntax, string delimiters and declaration keywords.

A file that is a handful of very long lines is bundled or generated, so it answers
no outline (`localLooksMinified`, `local_codegraph_scan.go`). A language the
keyword table does not name answers no outline either.

## The first answer to a bare URL

A source file read through the injected tool, MCP or `/v1/tools/fetch` with no `offset` and no
`max_chars` is answered with one page-sized range and the outline
(`localAnswersWithOutline`, `local.go`). Handing the file over whole would either
pass the tool result limit — whose cut keeps the head and drops the outline — or
spend the caller's context on code it did not ask for.

A later range is answered with that range alone: the caller already holds the
outline it used to choose the offset. `/moonshot.service/v1/fetch` answers the
whole file with the outline and one line saying a declaration is read with
`#offset=N&max_chars=M`, because its range travels in the URL's fragment rather
than a body member.

The outline is measured against the same 47 KiB budget as the rest of an answer
(`maxPagedAnswerBytes`, `local_paging.go`), so a file's first answer never passes
the tool result limit and never loses its outline to that cut.
