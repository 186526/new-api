package websearch

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// A rendered answer carries a snippet a caller compares hits by, so a provider's
// page-length snippet is shortened; a native answer keeps the provider's bytes.
func TestClipSearchResultsShortensASnippetAndItsBody(t *testing.T) {
	results := clipSearchResults([]abstract.Result{{
		Title:   "A page",
		URL:     "https://a.example/",
		Snippet: strings.Repeat("s", maxSearchSnippetRunes+50),
		Summary: strings.Repeat("m", maxSearchContentRunes+50),
		Content: strings.Repeat("c", maxSearchContentRunes+50),
	}})
	if got := len([]rune(results[0].Snippet)); got != maxSearchSnippetRunes+1 {
		t.Errorf("the snippet holds %d characters, want %d and the ellipsis", got, maxSearchSnippetRunes+1)
	}
	if got := len([]rune(results[0].Content)); got != maxSearchContentRunes+1 {
		t.Errorf("the body holds %d characters, want %d and the ellipsis", got, maxSearchContentRunes+1)
	}
	if !strings.HasSuffix(results[0].Snippet, "…") {
		t.Errorf("the shortened snippet does not mark the cut: %q", results[0].Snippet[len(results[0].Snippet)-10:])
	}
}

// A snippet shorter than the bound is carried whole.
func TestClipSearchResultsLeavesAShortSnippetAlone(t *testing.T) {
	results := clipSearchResults([]abstract.Result{{Snippet: "A sentence."}})
	if results[0].Snippet != "A sentence." {
		t.Errorf("a short snippet was rewritten as %q", results[0].Snippet)
	}
}
