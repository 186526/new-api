package request

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// sourceServer answers one body at every path, so a test can name the file by its
// address: the language is read from the extension, and the address is what the
// extension travels on.
func sourceServer(t *testing.T, body, contentType string) *httptest.Server {
	t.Helper()
	server := newStubServer(t, serveLocalPage([]byte(body), contentType, nil))
	t.Cleanup(server.Close)
	return server
}

// A source file served under its language's own media type is text, not an
// unsupported body. unpkg answers text/typescript for a .d.ts, and refusing the
// type told a reader the file held nothing.
func TestLocalFetchServesASourceFileUnderItsLanguageType(t *testing.T) {
	server := sourceServer(t, "export const answer = 42;\n", "text/typescript; charset=utf-8")

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL + "/index.ts"})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if !strings.Contains(string(upstream.Body), "export const answer = 42;") {
		t.Errorf("the source file was not served:\n%s", upstream.Body)
	}
	if upstream.Title != "index.ts" {
		t.Errorf("title = %q, want the file's own name", upstream.Title)
	}
}

// A body the server names application/octet-stream is read as text when its bytes
// are text, and refused when they are not. The header names no shape, so the bytes
// decide.
func TestLocalFetchSniffsAnUntypedBody(t *testing.T) {
	textServer := sourceServer(t, "plain words on a line\n", "application/octet-stream")
	if upstream, err := localRequesterFor(textServer).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: textServer.URL + "/notes.txt"}); err != nil {
		t.Fatalf("a text body named octet-stream was refused: %v", err)
	} else if !strings.Contains(string(upstream.Body), "plain words") {
		t.Errorf("the body was lost:\n%s", upstream.Body)
	}

	binaryServer := sourceServer(t, "\x00\x01\x02binary", "application/octet-stream")
	if _, err := localRequesterFor(binaryServer).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: binaryServer.URL + "/archive.txt"}); err == nil {
		t.Fatal("a binary body named octet-stream was served as text")
	}
}

// A code viewer that writes one element per line is a sample held in divs rather
// than in a pre: its lines are joined into one fenced block instead of being
// written as blocks with a blank line between every pair.
func TestLocalFetchJoinsAViewersCodeLinesIntoOneBlock(t *testing.T) {
	page := `<html><head><title>A file</title></head><body><article><h1>A file</h1>` +
		`<div class="react-code-lines">` +
		`<div class="react-code-text react-code-line-contents"><div><div id="LC1" class="react-file-line html-div" data-line-number="1"><span>import a from "b";</span></div></div></div>` +
		`<div class="react-code-text react-code-line-contents"><div><div id="LC2" class="react-file-line html-div" data-line-number="2"><span>  return a;</span></div></div></div>` +
		`</div><p>` + strings.Repeat("This is the body of the page. ", 20) + `</p></article></body></html>`

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "```\nimport a from \"b\";\n  return a;\n```") {
		t.Errorf("the viewer's lines were not written as one block:\n%s", got)
	}
}

// Text whose lines are neither sections nor declarations gets no heading outline:
// a `#` at the start of a line there is the document's own text. The outline used
// to list those lines as sections and spend the answer's budget on a table of
// contents of comments.
func TestLocalFetchWritesNoHeadingOutlineForPlainText(t *testing.T) {
	var source strings.Builder
	for index := 0; index < 400; index++ {
		source.WriteString("## section marker in the text ")
		source.WriteString(strconv.Itoa(index))
		source.WriteString("\nbody line\n")
	}
	server := sourceServer(t, source.String(), "text/plain; charset=utf-8")

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL + "/notes.txt", MaxChars: 500})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	body := string(upstream.Body)
	if !strings.Contains(body, "[TRUNCATED") {
		t.Fatalf("the answer carries no range footer:\n%s", body)
	}
	if strings.Contains(body, "Heading outline") {
		t.Errorf("a plain-text document was given a heading outline:\n%s", body[strings.Index(body, "[TRUNCATED"):])
	}
}

// A source file answers with a range and an outline that names every declaration's
// character range, so a caller reads one declaration by offset rather than paging
// to it.
func TestLocalFetchAnswersASourceFileWithACodeOutline(t *testing.T) {
	server := sourceServer(t, codegraphGoSource, "text/plain; charset=utf-8")

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL + "/sample.go", Contract: abstract.ContractToolsFetch})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	body := string(upstream.Body)
	if upstream.Title != "sample.go" {
		t.Errorf("title = %q, want the file's own name", upstream.Title)
	}
	if !strings.Contains(body, "Code outline (go, ") {
		t.Fatalf("the answer carries no code outline:\n%s", body)
	}
	if strings.Contains(body, "Heading outline") {
		t.Errorf("a source file was given a heading outline:\n%s", body)
	}
	for _, name := range []string{"type Config", "func Config.Run", "func helper"} {
		if !strings.Contains(body, name) {
			t.Errorf("the outline does not list %q:\n%s", name, body)
		}
	}
}

// The range an outline names is the declaration itself: reading that offset and
// length answers the declaration's own text and nothing around it.
func TestLocalFetchReadsADeclarationByItsOutlineRange(t *testing.T) {
	server := sourceServer(t, codegraphGoSource, "text/plain; charset=utf-8")
	client := localRequesterFor(server)

	first, err := client.Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL + "/sample.go", Contract: abstract.ContractToolsFetch, MaxChars: 20})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	offset, length := localOutlineRange(t, string(first.Body), "func helper")
	answer, err := client.Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL + "/sample.go", Contract: abstract.ContractToolsFetch, Offset: offset, MaxChars: length})
	if err != nil {
		t.Fatalf("read the range: %v", err)
	}
	declaration := strings.TrimSpace(string(answer.Body))
	if !strings.HasPrefix(declaration, "func helper() {") || !strings.HasSuffix(declaration, "}") {
		t.Errorf("offset=%d len=%d answered %q, want the helper declaration", offset, length, declaration)
	}
	if strings.Contains(declaration, "func (c *Config) Run") {
		t.Errorf("the range carries the declaration before it:\n%s", declaration)
	}
}

// localOutlineRange reads one outline entry's offset and length out of a footer.
func localOutlineRange(t *testing.T, body, name string) (offset, length int) {
	t.Helper()
	index := strings.Index(body, name)
	if index < 0 {
		t.Fatalf("the outline does not list %q:\n%s", name, body)
	}
	entry := body[index:]
	offsetAt := strings.Index(entry, "offset=")
	lengthAt := strings.Index(entry, "len=")
	if offsetAt < 0 || lengthAt < offsetAt {
		t.Fatalf("the entry for %q names no range", name)
	}
	return localOutlineNumber(t, entry[offsetAt:]), localOutlineNumber(t, entry[lengthAt:])
}

func localOutlineNumber(t *testing.T, text string) int {
	t.Helper()
	_, rest, _ := strings.Cut(text, "=")
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	value, err := strconv.Atoi(rest[:end])
	if err != nil {
		t.Fatalf("value %q is not a number: %v", rest[:end], err)
	}
	return value
}

// A server that names no media type at all is read as markup, which is right for
// a page and wrong for a source file: the HTML parser eats a generic's angle
// brackets and the outline is never written. The address's extension says which
// it is.
func TestLocalFetchReadsAnUntypedSourceFileAsText(t *testing.T) {
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Del("Content-Type")
		_, _ = w.Write([]byte("func Map[T any](items []T) []T {\n\treturn items\n}\n"))
	}))
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL + "/generic.go", Contract: abstract.ContractToolsFetch})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	body := string(upstream.Body)
	if !strings.Contains(body, "func Map[T any](items []T) []T {") {
		t.Errorf("the source file was read as markup:\n%s", body)
	}
	if !strings.Contains(body, "Code outline (go, ") {
		t.Errorf("the answer carries no code outline:\n%s", body)
	}
}

// A redirect carries the document to a link that names no file, which is what an
// object store's signed URL is. The address asked for still names the file, so
// the outline and the title are read from it.
func TestLocalFetchKeepsTheSourceLanguageAcrossARedirect(t *testing.T) {
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/download/7f3a" {
			http.Redirect(w, r, "/download/7f3a", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(codegraphGoSource))
	}))
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL + "/release/sample.go", Contract: abstract.ContractToolsFetch})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	body := string(upstream.Body)
	if upstream.Title != "sample.go" {
		t.Errorf("title = %q, want the file the address asked for names", upstream.Title)
	}
	if !strings.Contains(body, "Code outline (go, ") {
		t.Errorf("the redirect dropped the code outline:\n%s", body)
	}
}
