package request

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// A thread keeps its replies. Each post is its own <article>, all of them
// children of the same element, and the opening post is what carries the text:
// each answer runs to a paragraph where the post runs to several. Weighed one by
// one against the densest container, every answer fell under the 40% gate and
// the fetch served the question with none of the replies.
func TestLocalFetchKeepsTheRepliesOfAThread(t *testing.T) {
	page := `<html><body><div class="posts">
<article><h2>Opening post</h2><p>` + localRepeatToRunes("The opening post describes the problem. ", 1_500) + `</p></article>
<article><h2>First reply</h2><p>` + localRepeatToRunes("A first answer that tries something. ", 300) + `</p></article>
<article><h2>Second reply</h2><p>` + localRepeatToRunes("A second answer that works. ", 200) + `</p></article>
</div></body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"Opening post", "First reply", "Second reply",
		"A first answer that tries something.", "A second answer that works."} {
		if !strings.Contains(got, want) {
			t.Errorf("a thread lost a post: %q missing\n%.400s", want, got)
		}
	}
}

// The replies above must reach the grouped path, or the test proves nothing
// about it. This one asks the resolver directly: three sibling articles are
// answered as three roots, although each reply alone is under the share the gate
// asks of a lone container.
func TestLocalFetchChoosesAThreadsPostsAsRoots(t *testing.T) {
	page := `<html><body><div class="posts">
<article><h2>Opening post</h2><p>` + localRepeatToRunes("The opening post describes the problem. ", 1_500) + `</p></article>
<article><h2>First reply</h2><p>` + localRepeatToRunes("A first answer that tries something. ", 300) + `</p></article>
<article><h2>Second reply</h2><p>` + localRepeatToRunes("A second answer that works. ", 200) + `</p></article>
</div></body></html>`

	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	roots := findLocalContentRoots(doc)
	if len(roots) != 3 {
		t.Fatalf("the resolver chose %d roots, want the three posts", len(roots))
	}
	for index, root := range roots {
		if root.Data != "article" {
			t.Errorf("root %d is <%s>, want an article", index, root.Data)
		}
	}
}

// Grouping a thread must not become "keep every article". A thread's list also
// holds entries that carry no post — a one-line "moved to another forum" note, a
// quote card — and those are chrome. They stay out even when the run they sit in
// is dense enough to answer, which is what the extractor's text floor decides.
func TestLocalFetchKeepsAThreadsPostsWithoutItsOneLineNotes(t *testing.T) {
	page := `<html><body><div class="posts">
<article><h2>Opening post</h2><p>` + localRepeatToRunes("The opening post describes the problem. ", 1_500) + `</p></article>
<article><h2>Moved</h2></article>
<article><h2>First reply</h2><p>` + localRepeatToRunes("A first answer that tries something. ", 300) + `</p></article>
</div></body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"Opening post", "First reply", "A first answer that tries something."} {
		if !strings.Contains(got, want) {
			t.Errorf("a thread lost a post: %q missing\n%.400s", want, got)
		}
	}
	if strings.Contains(got, "Moved") {
		t.Errorf("a one-line note rode in on the thread's density:\n%.400s", got)
	}
}

// A page of one article is not a list, and its answer is unchanged: an article
// is the page when it carries a real share of the densest container beside it.
func TestLocalFetchStillChoosesOneArticleAlone(t *testing.T) {
	page := `<html><body><main><article><h1>The only post</h1><p>` +
		localRepeatToRunes("This is the body of the page. ", 1_300) + `</p></article></main></body></html>`

	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	roots := findLocalContentRoots(doc)
	if len(roots) != 1 || roots[0].Data != "article" {
		t.Fatalf("the resolver chose %d roots, want the one article", len(roots))
	}

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "This is the body of the page.") {
		t.Errorf("the article body was dropped:\n%.400s", got)
	}
}
