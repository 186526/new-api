package response

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// A fetched page is mostly markup: quotes, angle brackets and ampersands on
// nearly every line. encoding/json escapes the last three by default, which
// turns one "<div>" into twenty-two bytes and spends the tool result's byte
// budget on escapes. The body has to carry the page's own characters instead.
func TestToolsFetchDoesNotEscapeMarkupCharacters(t *testing.T) {
	page := abstract.Page{
		Title:   "Rust & C++ <> Go",
		Content: "<div class=\"note\">a < b && c > d</div>",
	}
	body, err := For(abstract.ContractToolsFetch).RenderFetch(abstract.Fetch{Page: page})
	if err != nil {
		t.Fatalf("RenderFetch returned %v", err)
	}

	const want = `{"title":"Rust & C++ <> Go","content":"<div class=\"note\">a < b && c > d</div>"}`
	if string(body) != want {
		t.Fatalf("RenderFetch =\n%s\nwant\n%s", body, want)
	}
}

// The document still has to be JSON, so the characters JSON reserves keep their
// escapes. A body that stopped escaping them would no longer decode.
func TestToolsFetchStillEscapesWhatJSONRequires(t *testing.T) {
	page := abstract.Page{
		Title:   "quote \" and backslash \\",
		Content: "line one\nline two\ttabbed\x00",
	}
	body, err := For(abstract.ContractToolsFetch).RenderFetch(abstract.Fetch{Page: page})
	if err != nil {
		t.Fatalf("RenderFetch returned %v", err)
	}

	const want = `{"title":"quote \" and backslash \\","content":"line one\nline two\ttabbed\u0000"}`
	if string(body) != want {
		t.Fatalf("RenderFetch =\n%s\nwant\n%s", body, want)
	}

	var decoded toolsFetchPage
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("the rendered body does not decode: %v", err)
	}
	if decoded != (toolsFetchPage{Title: page.Title, Content: page.Content}) {
		t.Fatalf("decoded page = %#v, want %#v", decoded, page)
	}
}

// Encode terminates its document with a newline that Marshal does not write, so
// the answer must not gain one: a client comparing the body it receives across
// this change would otherwise see a difference on every page.
func TestToolsFetchWritesNoTrailingNewline(t *testing.T) {
	body, err := For(abstract.ContractToolsFetch).RenderFetch(abstract.Fetch{})
	if err != nil {
		t.Fatalf("RenderFetch returned %v", err)
	}
	if string(body) != `{"title":"","content":""}` {
		t.Fatalf("RenderFetch = %q, want the document without a trailing newline", body)
	}
}

// A page of HTML costs less once its tags stay whole, which is the point of the
// change: the escapes were the difference between a page that fits the server
// tool result budget and one that is trimmed.
func TestToolsFetchSpendsFewerBytesOnMarkup(t *testing.T) {
	content := "<p>a & b < c</p>"
	body, err := For(abstract.ContractToolsFetch).RenderFetch(abstract.Fetch{
		Page: abstract.Page{Content: content},
	})
	if err != nil {
		t.Fatalf("RenderFetch returned %v", err)
	}
	escaped, err := json.Marshal(toolsFetchPage{Content: content})
	if err != nil {
		t.Fatal(err)
	}
	if len(body) >= len(escaped) {
		t.Fatalf("unescaped body is %d bytes, escaped body is %d; want the first to be shorter", len(body), len(escaped))
	}
}
