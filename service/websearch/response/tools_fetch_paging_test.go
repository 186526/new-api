package response

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/service/websearch/request"
)

// pageWithSections is one page long enough to be cut into ranges, written with
// the headings a reader would page to.
func pageWithSections(sections int) string {
	var out strings.Builder
	out.WriteString("# The document\n\n")
	for index := 0; index < sections; index++ {
		out.WriteString("## Section ")
		out.WriteRune(rune('A' + index))
		out.WriteString("\n\n")
		out.WriteString(strings.Repeat("The body of this section. ", 20))
		out.WriteString("\n\n")
	}
	return out.String()
}

// A paged answer carries the requested range and names the rest of the page with
// the footer, so a caller can read on without fetching the URL again.
func TestToolsFetchRenderKeepsASlicedPageAndItsFooter(t *testing.T) {
	content := pageWithSections(3)
	total := strconv.Itoa(len([]rune(content)))
	cut := request.SlicePage("", content, 0, 200).Content

	if !strings.HasPrefix(cut, "# The document") {
		t.Fatalf("the slice does not start at the beginning of the page: %q", cut[:min(40, len(cut))])
	}
	if !strings.Contains(cut, "[TRUNCATED: showing chars 0..200 of "+total+" ") {
		t.Errorf("the slice does not name the range it shows:\n%s", footerOf(cut))
	}
	if !strings.Contains(cut, "Heading outline (offset | heading):") {
		t.Errorf("the slice carries no heading outline:\n%s", footerOf(cut))
	}

	body, err := marshalFetchPage(toolsFetchPage{Title: "The document", Content: cut})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	var page struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("the rendered answer is not JSON: %v", err)
	}
	if page.Content != cut {
		t.Errorf("the rendered answer rewrote the sliced page")
	}
}

// The footer's offsets are offsets into the page, not into the slice, and each
// names a heading the caller can ask for.
func TestPagingFooterOffsetsIndexTheWholePage(t *testing.T) {
	content := pageWithSections(3)
	secondOffset := len([]rune(content[:strings.Index(content, "## Section B")]))
	if secondOffset <= 0 {
		t.Fatalf("the fixture has no second section")
	}

	// A range that ends before the second section still lists it, because the
	// outline describes where the page continues rather than what the slice holds.
	cut := request.SlicePage("", content, 0, secondOffset-5).Content
	if !strings.Contains(cut, "- offset="+strconv.Itoa(secondOffset)+" | Section B") {
		t.Errorf("the outline does not name the section the page continues with:\n%s", footerOf(cut))
	}
	// Reading from that offset starts at the heading it named.
	next := request.SlicePage("", content, secondOffset, 60).Content
	if !strings.HasPrefix(next, "## Section B") {
		t.Errorf("offset %d does not start the section it named: %q", secondOffset, next[:min(40, len(next))])
	}
}

// An offset past the end of the page answers nothing, which is the only honest
// answer: there is no part of the page beyond its end.
func TestPagingPastTheEndAnswersNothing(t *testing.T) {
	content := pageWithSections(2)
	total := len([]rune(content))

	if cut := request.SlicePage("", content, total+500, 100).Content; cut != "" {
		t.Errorf("an offset past the end answered %d characters", len([]rune(cut)))
	}
	// The page's own last reachable range answers the tail, and a tail that
	// reaches the end carries no footer.
	tail := request.SlicePage("", content, total-40, 100).Content
	if len([]rune(tail)) == 0 {
		t.Fatalf("the tail of the page came back empty")
	}
	if strings.Contains(tail, "[TRUNCATED") {
		t.Errorf("the tail of the page is not truncated but carries a footer:\n%s", tail)
	}
}

// An answer with no new arguments is the whole page, unchanged: that is what
// every caller that predates paging receives.
func TestPagingDefaultsLeaveTheAnswerUntouched(t *testing.T) {
	content := pageWithSections(2)
	if got := request.SlicePage("", content, 0, 0).Content; got != content {
		t.Errorf("an unpaged answer differs from the extracted page")
	}
	body, err := For(abstract.ContractToolsFetch).RenderFetch(abstract.Fetch{
		Page: abstract.Page{Title: "The document", Content: content},
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if strings.Contains(string(body), "[TRUNCATED") {
		t.Errorf("an unpaged answer carries a truncation footer:\n%s", string(body))
	}
}

// footerOf returns the part of an answer from its footer, so a failure prints
// what the caller would read last instead of the whole page.
func footerOf(content string) string {
	if index := strings.Index(content, "[TRUNCATED"); index >= 0 {
		return content[index:]
	}
	return content
}
