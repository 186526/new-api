package request

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/service/websearch/abstract"

	"github.com/andybalholm/brotli"
	"golang.org/x/net/html"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// fetchLocalPage runs the in-process extractor over one page body and returns
// its markdown, which is the same path a live fetch takes.
func fetchLocalPage(t *testing.T, page string) string {
	t.Helper()
	return fetchLocalPageFrom(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})
}

// fetchLocalPageFrom is fetchLocalPage for a test that has to answer with its
// own headers, which is what a compressed or non-UTF-8 page needs.
func fetchLocalPageFrom(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := newStubServer(t, handler)
	t.Cleanup(server.Close)

	// The tests reading this answer are about the page body and its link
	// appendix, so the appendix is asked for: a bare query now leaves it out.
	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{},
		Query{URL: server.URL, IncludeLinks: boolPointer(true)})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	return string(upstream.Body)
}

// fetchLocalBody runs the in-process extractor over one page body and returns
// its markdown without the link appendix, which is where a page's footer and
// sidebar entries are listed. A test about what the body carries asks this; a
// test about the appendix asks fetchLocalPage.
//
// The appendix opens either with `## Links` or, on a page whose own links are
// all in the body already, with `## Site navigation`.
func fetchLocalBody(t *testing.T, page string) string {
	t.Helper()
	body := fetchLocalPage(t, page)
	for _, heading := range []string{"\n## Links\n", "\n## Site navigation\n"} {
		if cut, _, ok := strings.Cut(body, heading); ok {
			return cut
		}
	}
	return body
}

// A page that marks several articles keeps the one that holds the body, not the
// first one in the document. www.debian.org is the live example: its six
// <article> elements are one-line news headings.
func TestLocalFetchTakesTheArticleHoldingTheBody(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body>
	<article><h2>DC26 Group Photo</h2></article>
	<article><h2>New Debian release</h2><p>` + long + `</p></article>
	</body></html>`

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "This is the body of the page.") {
		t.Fatalf("the article holding the body was not chosen: %q", got)
	}
	if !strings.Contains(got, "New Debian release") {
		t.Errorf("the chosen article lost its heading: %q", got)
	}
}

// Several short sibling containers are blocks of the page, not the page: a
// 130-character sponsor banner beside the real text must not win. The bare-<p>
// case above covers the body sitting outside any container; this one covers the
// page split into containers that are all small.
func TestLocalFetchRendersTheWholePageWhenEveryContainerIsABlock(t *testing.T) {
	section := func(id, name, sentence string) string {
		return `<div id="` + id + `"><h2>` + name + `</h2><p>` + strings.Repeat(sentence, 4) + `</p></div>`
	}
	page := `<html><body>` +
		section("summary", "summary", "Summary sentence about the change. ") +
		section("details", "details", "Detail sentence explaining the change. ") +
		section("upgrade", "upgrade", "Upgrade note for operators. ") +
		`</body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"summary", "details", "upgrade", "Detail sentence explaining the change."} {
		if !strings.Contains(got, want) {
			t.Errorf("%q was dropped: one block was taken for the whole page\n%s", want, got)
		}
	}
}

// A page may wrap its whole body in an element the extractor drops: ASP.NET
// WebForms puts everything inside <form runat="server">, and some sites use an
// <aside> as the main column. The wrapper holds no navigation of its own, so
// the container inside it is the page and must still be rendered.
func TestLocalFetchKeepsTheBodyInsideADroppedWrapper(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	for name, page := range map[string]string{
		"form_div": `<html><body><form id="aspnetForm"><div id="post"><h1>A post</h1><p>` + long + `</p></div></form></body></html>`,
		"aside_div": `<html><body><div id="wrap"><aside class="col"><div id="post"><h1>A post</h1><p>` + long +
			`</p></div></aside></div></body></html>`,
		"form_main": `<html><body><form id="aspnetForm"><main><h1>A post</h1><p>` + long + `</p></main></form></body></html>`,
	} {
		t.Run(name, func(t *testing.T) {
			got := fetchLocalPage(t, page)
			if !strings.Contains(got, "This is the body of the page.") {
				t.Fatalf("the body inside the dropped wrapper was lost:\n%s", got)
			}
			if !strings.Contains(got, "A post") {
				t.Errorf("the body lost its heading:\n%s", got)
			}
		})
	}
}

// Every marked container coming up short means the page marked its chrome rather
// than its body, so the whole page is rendered instead of one heading.
func TestLocalFetchFallsBackToTheWholePageWhenEveryContainerIsShort(t *testing.T) {
	body := strings.Repeat("The actual article text lives outside any marked container. ", 20)
	// The body sits in bare paragraphs, which hold a phrase rather than a
	// container, so the only candidate is the short teaser below the floor.
	page := `<html><body>
	<article><h2>Short headline</h2></article>
	<p>` + body + `</p>
	</body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "The actual article text lives outside any marked container.") {
		t.Fatalf("the body was dropped when every container was short: %q", got)
	}
	if !strings.Contains(got, "Short headline") {
		t.Errorf("the fallback dropped the page's own text: %q", got)
	}
}

// www.kernel.org keeps its release list in a table. Flattening the cells into one
// paragraph loses both the columns and the row boundaries.
func TestLocalFetchRendersATableAsRows(t *testing.T) {
	page := `<html><body><article>
	<h1>Releases</h1>
	<table>
	  <thead><tr><th>Version</th><th>Date</th></tr></thead>
	  <tbody>
	    <tr><td>7.3.6</td><td>2026-11-23</td></tr>
	    <tr><td>6.18.65</td><td>2026-11-23</td></tr>
	  </tbody>
	</table>
	</article></body></html>`

	got := fetchLocalPage(t, page)
	for _, want := range []string{
		"| Version | Date |",
		"| --- | --- |",
		"| 7.3.6 | 2026-11-23 |",
		"| 6.18.65 | 2026-11-23 |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered table is missing %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "\n") < 4 {
		t.Errorf("the rows were flattened onto one line:\n%s", got)
	}
}

// A page ships text for readers who cannot see the rendered result: a browser
// upgrade notice, a login dialog, a cookie bar. They sit behind display:none
// until a script shows them, so reading the markup as written puts a warning
// about the visitor's own browser into an answer about the page.
func TestLocalFetchSkipsHiddenSubtrees(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><article><h1>A page</h1><p>` + long + `</p>
	<div style="display: none">You are using an out of date browser.</div>
	<div style="display:none">Compressed hidden notice.</div>
	<div hidden>Hidden by attribute.</div>
	<div aria-hidden="true">Hidden from assistive tools.</div>
	<div style="border: 1px solid red; display:  NONE ">Spaced and cased hidden notice.</div>
	<p>Visible closing paragraph.</p>
	</article></body></html>`

	got := fetchLocalPage(t, page)
	for _, unwanted := range []string{
		"out of date browser",
		"Compressed hidden notice",
		"Hidden by attribute",
		"Hidden from assistive tools",
		"Spaced and cased hidden notice",
	} {
		if strings.Contains(got, unwanted) {
			t.Errorf("a hidden subtree reached the extracted text: %q\n%s", unwanted, got)
		}
	}
	if !strings.Contains(got, "Visible closing paragraph.") {
		t.Errorf("visible text was dropped along with the hidden subtrees:\n%s", got)
	}
}

// An accessibility skip link is the first thing a page ships: an anchor kept out
// of sight until it takes focus, whose href is a bare fragment. VitePress writes
// it as <a href="#VPContent" class="VPSkipLink visually-hidden">Skip to
// content</a>, and reading it as body text opened sunoaki.net's BGP-community
// page with "Skip to content" ahead of the page title. The text is the page's
// own but is not meant to be read; the link is no target either.
func TestLocalFetchSkipsAnAccessibilitySkipLink(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><div id="app"><div class="Layout">
<span tabindex="-1" data-v-0b0ada53></span>
<a href="#VPContent" class="VPSkipLink visually-hidden" data-v-0b0ada53>Skip to content</a>
<div class="VPContent has-sidebar" id="VPContent"><main><div class="VPDoc">
<h1>AS47778 BGP communities</h1>
<p>` + long + `</p>
</div></main></div>
</div></div></body></html>`

	got := fetchLocalBody(t, page)
	if strings.Contains(got, "Skip to content") {
		t.Fatalf("the skip link reached the extracted text as its opening line:\n%s", got)
	}
	if !strings.Contains(got, "AS47778 BGP communities") {
		t.Errorf("the page title was dropped:\n%s", got)
	}
}

// The pattern each site uses to hide its skip link is the same one it uses to
// hide an icon-only label, and that label sits inside a link a reader can use.
// The rule keys on both halves: a visually-hidden name and a link that stays on
// this page. WordPress, Bootstrap/Tailwind and Drupal each name the first kind.
func TestLocalFetchSkipsANamedSkipLink(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	for name, skipLink := range map[string]string{
		"wordpress": `<a class="screen-reader-text skip-link" href="#content">Skip to content</a>`,
		"bootstrap": `<a class="visually-hidden visually-hidden-focusable" href="#main">Skip to main content</a>`,
		// Bootstrap's own skip link names only the focusable variant.
		"bootstrap_focusable_only": `<a class="visually-hidden-focusable" href="#content">Skip to main content</a>`,
		// Tailwind ships focus:not-sr-only beside sr-only, and the paired sr-only
		// is the class that hides the text; a breakpoint prefix is read past.
		"tailwind":       `<a class="sr-only focus:not-sr-only" href="#content">Jump to main content</a>`,
		"tailwind_md":    `<a class="md:sr-only" href="#content">Jump to main content</a>`,
		"drupal":         `<a class="visually-hidden" href="#main-content">Skip to main content</a>`,
		"uppercase_name": `<a class="Visually-Hidden" href="#main-content">Skip to main content</a>`,
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><div id="app">` + skipLink + `<main id="main"><div class="content">
<h1>A page</h1><p>` + long + `</p></div></main></div></body></html>`

			got := fetchLocalBody(t, page)
			for _, unwanted := range []string{"Skip to content", "Skip to main content", "Jump to main content"} {
				if strings.Contains(got, unwanted) {
					t.Errorf("the skip link reached the extracted text: %q\n%s", unwanted, got)
				}
			}
			if !strings.Contains(got, "This is the body of the page.") {
				t.Errorf("the article body was dropped with the skip link:\n%s", got)
			}
		})
	}
}

// A visually-hidden anchor whose href leaves this page is not a skip link: an
// icon-only control carries its sole accessible name this way, and dropping it
// would leave the control with no label at all. The anchor carries the
// visually-hidden class itself, which is what the rule reads; with the class on
// a child span instead, the anchor never matches and this case would pass even
// if only the fragment half were checked.
func TestLocalFetchKeepsAVisuallyHiddenAnchorThatLeavesThePage(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><div id="app"><div class="content"><h1>A page</h1><p>` + long + `</p>
<p>Choose <a href="/account/settings" class="sr-only">Account settings</a> to change the password.</p>
<p><a href="/help" class="visually-hidden">Help centre</a></p>
</div></div></body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"Account settings", "Help centre"} {
		if !strings.Contains(got, want) {
			t.Errorf("the icon-only control lost its accessible name %q:\n%s", want, got)
		}
	}
}

// A fragment link in prose is a reader's own text: "see the details below" links
// the next section, and the phrase is what the sentence is made of. It carries
// no visually-hidden name, so the fragment half alone must not remove it.
func TestLocalFetchKeepsAFragmentLinkInProse(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><div id="app"><div class="content"><h1>A page</h1><p>` + long + `</p>
<p>See <a href="#details">the details below</a> for more.</p>
<h2 id="details">Details</h2><p>Another paragraph.</p>
</div></div></body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"See", "the details below", "for more."} {
		if !strings.Contains(got, want) {
			t.Errorf("a prose fragment link was dropped: %q missing\n%s", want, got)
		}
	}
	if strings.Contains(got, "See for more.") {
		t.Errorf("the fragment link's label was removed from the sentence:\n%s", got)
	}
}

// A class that starts with a convention's name is the site's own helper rather
// than the convention itself: sr-only-note and visually-hidden-caption are names
// a site invents, and the label under one is ordinary text. Only the convention
// and Bootstrap's focusable variant match.
func TestLocalFetchKeepsALabelUnderAConventionLikeClassName(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><div id="app"><div class="content"><h1>A page</h1><p>` + long + `</p>
<p><a href="#note" class="sr-only-note">Read the note below</a></p>
<p><a href="#caption" class="visually-hidden-caption">The caption below</a></p>
<p><a href="#alt" class="screen-reader-text-alt">The alternative below</a></p>
</div></div></body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"Read the note below", "The caption below", "The alternative below"} {
		if !strings.Contains(got, want) {
			t.Errorf("a label under a site's own helper class was dropped: %q missing\n%s", want, got)
		}
	}
}

// A table of contents is the page's own structure: its entries point within this
// page, and they are what a reader uses to move around the document. A page may
// ship the entries' own names hidden — an off-canvas contents list does — and
// they stay, because the kept nav is the page's structure rather than chrome.
func TestLocalFetchKeepsAFragmentLinkInsideTheContents(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>A document</h1><p>` + long + `</p>
<nav id="TableOfContents">
<a href="#first">First section</a>
<a href="#second"><span class="visually-hidden">Section two: </span>Second section</a>
<a href="#third" class="visually-hidden">Third section</a>
</nav>
</article></main></body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"[First section](#first)", "](#second)", "Second section", "[Third section](#third)"} {
		if !strings.Contains(got, want) {
			t.Errorf("a contents entry was dropped: %q missing\n%s", want, got)
		}
	}
}

// A target that answered with its own status keeps it, so a caller tells a
// mistyped URL from a host that could not be reached.
func TestLocalFetchReportsTheStatusTheTargetAnswered(t *testing.T) {
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)

	_, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: server.URL})
	if err == nil {
		t.Fatal("a 404 answered the fetch instead of failing it")
	}
	status, answered := FetchAnswerStatus(err)
	if !answered {
		t.Fatalf("the status was not carried by the error: %v", err)
	}
	if status != http.StatusNotFound {
		t.Errorf("status = %d, want the target's own %d", status, http.StatusNotFound)
	}
}

// A host that cannot be reached answers no status of its own, so the failure
// stays a gateway error rather than borrowing one.
func TestLocalFetchReportsNoStatusForAnUnreachableHost(t *testing.T) {
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	server.Close()

	_, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: server.URL})
	if err == nil {
		t.Fatal("an unreachable host answered the fetch")
	}
	if status, answered := FetchAnswerStatus(err); answered {
		t.Errorf("status = %d was reported for a host that never answered", status)
	}
}

// A listing page puts each entry's title and date in that entry's own header. A
// header used to be dropped wherever it appeared, so blog.186526.xyz's index
// page came out empty and a fetch answered 200 with no text at all.
func TestLocalFetchKeepsAnArticlesOwnHeader(t *testing.T) {
	page := `<html><body>
<header class="site-banner"><a href="/">Site name</a></header>
<main><article>
<header class="article-header"><h2>First post title</h2><time>10月 27, 2026</time></header>
</article><article>
<header class="article-header"><h2>Second post title</h2><time>1月 10, 2026</time></header>
</article></main>
<footer class="site-footer">Copyright notice</footer>
</body></html>`

	got := fetchLocalBody(t, page)
	for _, wanted := range []string{"First post title", "Second post title", "10月 27, 2026"} {
		if !strings.Contains(got, wanted) {
			t.Errorf("an article's own header was dropped with the site banner: %q missing\n%s", wanted, got)
		}
	}
	if strings.Contains(got, "Site name") || strings.Contains(got, "Copyright notice") {
		t.Errorf("the page banner or footer reached the text:\n%s", got)
	}
}

// A sidebar is chrome the page names: its class says so and its text is all
// links. Keep it, and every answer about the page opens with the site menu.
func TestLocalFetchDropsANamedSidebar(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article>
<h1>The article</h1>
<p>` + long + `</p>
<aside><div class="sidebar"><ul>
<li><a href="/a">Archive</a></li>
<li><a href="/b">Categories</a></li>
<li><a href="/c">Subscribe</a></li>
<li><a href="/d">About</a></li>
</ul></div></aside>
</article></main></body></html>`

	got := fetchLocalBody(t, page)
	if strings.Contains(got, "Archive") || strings.Contains(got, "Subscribe") {
		t.Errorf("the named sidebar reached the text:\n%s", got)
	}
	if !strings.Contains(got, "This is the body of the page.") {
		t.Errorf("the article body was dropped with the sidebar:\n%s", got)
	}
}

// A listing page's entries are title links with no prose. Readability prunes such
// blocks only inside the candidate it already chose, and so does this extractor:
// pruning the whole body would empty the page.
func TestLocalFetchKeepsAListingPagesEntries(t *testing.T) {
	var entries strings.Builder
	for _, title := range []string{"First post", "Second post", "Third post", "Fourth post"} {
		entries.WriteString(`<article><header class="article-header"><h2>` + title + `</h2></header></article>`)
	}
	page := `<html><body><div class="container"><main>` + entries.String() + `</main></div></body></html>`

	got := fetchLocalPage(t, page)
	for _, title := range []string{"First post", "Second post", "Third post", "Fourth post"} {
		if !strings.Contains(got, title) {
			t.Errorf("a listing entry was pruned as navigation: %q missing\n%s", title, got)
		}
	}
}

// The renderer used to keep the indentation a line had in the source, which
// markdown reads as a code block: www.linux.org's first entry came out as
// "             [PocketBeagle ..." and rendered as preformatted text.
func TestLocalFetchDoesNotIndentALineIntoACodeBlock(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := "<html><body><article><h1>The article</h1>\n" +
		"<p>        " + long + "</p>\n" +
		"<p>\t\tA tab-indented paragraph.</p>\n" +
		"</article></body></html>"

	got := fetchLocalPage(t, page)
	for _, line := range strings.Split(got, "\n") {
		if line == "" || strings.HasPrefix(line, "```") {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			t.Errorf("a line kept its indentation, which markdown reads as a code block: %q", line)
		}
	}
}

// A heading is what makes a block a listing entry rather than navigation, so a
// block holding one is never pruned for being link-heavy.
func TestLocalFetchKeepsALinkHeavyBlockThatHoldsAHeading(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>The article</h1><p>` + long + `</p>
<div class="related-posts"><h2><a href="/x">A related post with a long title</a></h2>
<h2><a href="/y">Another related post with a long title</a></h2></div>
</article></main></body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "A related post with a long title") {
		t.Errorf("a block holding headings was pruned as navigation:\n%s", got)
	}
}

// A listing entry often links its whole card, so the anchor wraps the title and
// the date instead of holding a phrase. Writing the anchor as one label glued
// them together: "即使过了做梦的年纪10月 27, 2026".
func TestLocalFetchWritesACardAnchorAsBlocks(t *testing.T) {
	page := `<html><body><div class="container"><main><section>
<article><a href="/post/one/"><div class="article-details">
<h2 class="article-title">First post title</h2>
<footer class="article-meta"><time>10月 27, 2026</time></footer>
</div></a></article>
<article><a href="/post/two/"><div class="article-details">
<h2 class="article-title">Second post title</h2>
<footer class="article-meta"><time>1月 10, 2026</time></footer>
</div></a></article>
</section></main></div></body></html>`

	got := fetchLocalPage(t, page)
	if strings.Contains(got, "年纪10月") || strings.Contains(got, "title10月") || strings.Contains(got, "title1月") {
		t.Errorf("a title and its date were glued together:\n%s", got)
	}
	for _, wanted := range []string{"First post title", "Second post title", "10月 27, 2026"} {
		if !strings.Contains(got, wanted) {
			t.Errorf("%q missing from the listing:\n%s", wanted, got)
		}
	}
	if !strings.Contains(got, "[First post title](http://") {
		t.Errorf("the entry's title lost its link:\n%s", got)
	}
}

// A listing card may link its whole self: the anchor holds the thumbnail, the
// title and the summary. Every character of the card is then link text, so the
// link-density rule read it as a navigation strip and took the summary with it.
// www.liaoxuefeng.com's course list is nine such cards, and the extraction kept
// the titles while dropping every summary.
func TestLocalFetchKeepsAListingCardThatLinksItsWholeSelf(t *testing.T) {
	var cards strings.Builder
	for i := 1; i <= 9; i++ {
		n := strconv.Itoa(i)
		cards.WriteString(`<div class="course-card"><a href="/course/` + n + `/"><div><img src="/` + n + `.png">` +
			`<div class="title">Course number ` + n + `</div>` +
			`<div class="desc">Course ` + n + ` explains one part of the language in order.</div></div></a></div>`)
	}
	page := `<html><body><div id="content">
<div class="intro">These original courses cover one language from the first line of code to a working program.</div>` + cards.String() + `</div></body></html>`

	got := fetchLocalBody(t, page)
	for i := 1; i <= 9; i++ {
		n := strconv.Itoa(i)
		for _, wanted := range []string{"Course number " + n, "Course " + n + " explains one part of the language in order."} {
			if !strings.Contains(got, wanted) {
				t.Errorf("a listing card was pruned as navigation: %q missing\n%s", wanted, got)
			}
		}
	}
}

// The card rule is structural, so it must not cover a navigation strip: neither
// a row of bare anchors, one anchor holding only a phrase, nor a menu entry whose
// anchor wraps a single label block is a card.
func TestLocalFetchStillPrunesALinkStripOfBareAnchors(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>An article</h1><p>` + long + `</p>` +
		`<div class="section-links"><a href="/one/">Alpha</a><a href="/two/">Beta</a>` +
		`<a href="/three/">Gamma</a><a href="/four/">Delta</a><a href="/five/">Epsilon</a></div>` +
		`<div class="read-more"><a href="/more/">Read the rest of this entry</a></div>` +
		`</article></main></body></html>`

	got := fetchLocalBody(t, page)
	for _, unwanted := range []string{"Alpha", "Epsilon", "Read the rest of this entry"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("a link strip survived as a card: %q found\n%s", unwanted, got)
		}
	}
	if !strings.Contains(got, "This is the body of the page.") {
		t.Errorf("the article body was dropped with the strip:\n%s", got)
	}
}

// A menu entry often wraps its label in a block, which gives the anchor a single
// element child. That is still one label, not a card: a card shows a thumbnail, a
// heading or several blocks, and the wrapped strip is pruned as navigation.
func TestLocalFetchPrunesAMenuStripWhoseAnchorWrapsItsLabel(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	var strip strings.Builder
	for i := 1; i <= 8; i++ {
		n := strconv.Itoa(i)
		strip.WriteString(`<div class="navcol"><a href="/m` + n + `"><div>Naventry ` + n + ` of the site menu</div></a></div>`)
	}
	page := `<html><body><main><article><h1>An article</h1><p>` + long + `</p>` +
		strip.String() + `</article></main></body></html>`

	got := fetchLocalBody(t, page)
	for i := 1; i <= 8; i++ {
		n := strconv.Itoa(i)
		if strings.Contains(got, "Naventry "+n+" of the site menu") {
			t.Errorf("a wrapped menu entry survived as a card: Naventry %s found\n%s", n, got)
		}
	}
	if !strings.Contains(got, "This is the body of the page.") {
		t.Errorf("the article body was dropped with the strip:\n%s", got)
	}
}

// An icon beside a label is decoration, not a second label. Counting element
// children instead of labels spared this strip: the icon font and the span made
// two elements. The icon counts for nothing, so the entry stays a link strip.
func TestLocalFetchPrunesAMenuStripOfAnIconAndALabel(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	var strip strings.Builder
	for i := 1; i <= 8; i++ {
		n := strconv.Itoa(i)
		strip.WriteString(`<div class="navcol"><a href="/m` + n + `"><i class="ico"></i><span>Naventry ` + n + ` of the site menu</span></a></div>`)
	}
	page := `<html><body><main><article><h1>An article</h1><p>` + long + `</p>` +
		strip.String() + `</article></main></body></html>`

	got := fetchLocalBody(t, page)
	for i := 1; i <= 8; i++ {
		n := strconv.Itoa(i)
		if strings.Contains(got, "Naventry "+n+" of the site menu") {
			t.Errorf("an icon-and-label menu entry survived as a card: Naventry %s found\n%s", n, got)
		}
	}
	if !strings.Contains(got, "This is the body of the page.") {
		t.Errorf("the article body was dropped with the strip:\n%s", got)
	}
}

// A card's thumbnail may sit inside its own block rather than directly in the
// anchor, which is how openresty.org and css-tricks.com write one. The thumbnail
// block is still a label, so a card of a thumbnail block and a text block keeps
// its description.
func TestLocalFetchKeepsACardWhoseThumbnailSitsInABlock(t *testing.T) {
	var cards strings.Builder
	for i := 1; i <= 3; i++ {
		n := strconv.Itoa(i)
		cards.WriteString(`<div class="swiper-slide"><a class="article-item" href="/c` + n + `">` +
			`<div class="article-image"><img src="/` + n + `.png" alt="thumbnail"></div>` +
			`<div class="article-text"><p>Card ` + n + ` title</p><p>Card description ` + n + ` here.</p></div></a></div>`)
	}
	page := `<html><body><div id="content"><div class="intro">A short line of prose that is not a link.</div>` + cards.String() + `</div></body></html>`

	got := fetchLocalBody(t, page)
	for i := 1; i <= 3; i++ {
		n := strconv.Itoa(i)
		if !strings.Contains(got, "Card description "+n+" here.") {
			t.Errorf("a listing card with a block-wrapped thumbnail was pruned: description %s missing\n%s", n, got)
		}
	}
}

// A block container separates what it holds into its own paragraphs.
func TestLocalFetchSeparatesTheBlocksOfAContainer(t *testing.T) {
	page := `<html><body><div class="container"><main><article>
<div class="title">A title</div>
<div class="date">Nov <b>11</b></div>
<div class="body">The body of the entry.</div>
</article></main></div></body></html>`

	got := fetchLocalPage(t, page)
	// <b> is bold, so the renderer writes the date as "Nov **11**". The test is
	// about the space between the two inline nodes, which has to survive either
	// way.
	if !strings.Contains(got, "Nov 11") && !strings.Contains(got, "Nov **11**") {
		t.Errorf("%q missing: the container's children were joined\n%s", "Nov 11", got)
	}
	for _, line := range []string{"A title", "The body of the entry."} {
		if !strings.Contains(got, line) {
			t.Errorf("%q missing: the container's children were joined\n%s", line, got)
		}
	}
	if strings.Contains(got, "Nov11") {
		t.Errorf("the space HTML puts between two inline nodes was dropped:\n%s", got)
	}
}

// A page whose body sits past the old 200 KB read limit still extracts. On
// github.com and kubernetes.io the download stopped before the article, so both
// answered 200 with 15 bytes and nothing at all.
func TestLocalFetchReadsPastTheOldBodyLimit(t *testing.T) {
	// Comments carry the length without adding a container the density scan
	// could pick over the article.
	padding := strings.Repeat("<!--"+strings.Repeat("x", 40)+"-->\n", 6000)
	page := `<html><body>` + padding + `
<main><article><h1>A page behind a wall of markup</h1>
<p>` + strings.Repeat("The body of the article. ", 20) + `</p></article></main></body></html>`
	if len(page) <= 200<<10 {
		t.Fatalf("the fixture must exceed the old 200 KB limit, got %d bytes", len(page))
	}

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "A page behind a wall of markup") {
		t.Errorf("the body did not survive the download limit:\n%s", got)
	}
}

// A code block keeps its own line breaks. localNodeText folded every newline into
// one space, which put a REPL transcript's every line on one line.
func TestLocalFetchKeepsTheLinesOfACodeBlock(t *testing.T) {
	page := `<html><body><main><article><h1>REPL</h1>
<p>Run it:</p>
<pre>$ python -m asyncio
&gt;&gt;&gt; import asyncio
&gt;&gt;&gt; await asyncio.sleep(10, result='hello')
'hello'</pre>
</article></main></body></html>`

	got := fetchLocalPage(t, page)
	block := got[strings.Index(got, "```"):]
	for _, line := range []string{"$ python -m asyncio", ">>> import asyncio", "'hello'"} {
		if !strings.Contains(block, line) {
			t.Errorf("%q is not a line of its own inside the fence:\n%s", line, got)
		}
	}
}

// A list item whose text sits in a paragraph keeps its bullet on the same line.
// Writing "- " before the children let the paragraph's blank line start the text
// on the next line, which markdown reads as an empty bullet.
func TestLocalFetchKeepsABulletBesideItsText(t *testing.T) {
	page := `<html><body><main><article><h1>APIs</h1>
<p>asyncio provides:</p>
<ul><li><p>run coroutines concurrently;</p></li>
<li><p>perform network IO;</p></li></ul>
</article></main></body></html>`

	got := fetchLocalPage(t, page)
	for _, line := range []string{"- run coroutines concurrently;", "- perform network IO;"} {
		if !strings.Contains(got, line) {
			t.Errorf("%q missing: the bullet and its text were split\n%s", line, got)
		}
	}
}

// A table used to place the page rather than to hold data is walked as blocks.
// news.ycombinator.com nests a three-column table per story, and rendering every
// one as a row turned its front page into a single `| --- |` line.
func TestLocalFetchWalksALayoutTableAsBlocks(t *testing.T) {
	page := `<html><body><main><article><h1>Stories</h1>
<table><tr><td>1.</td><td></td><td><a href="/a">A story title</a></td></tr>
<tr><td colspan="2"></td><td>187 points by someone</td></tr>
<tr><td>2.</td><td></td><td><a href="/b">Another story</a></td></tr>
<tr><td colspan="2"></td><td>655 points by another</td></tr></table>
</article></main></body></html>`

	got := fetchLocalPage(t, page)
	if strings.Contains(got, "| --- |") {
		t.Errorf("a layout table was rendered as a grid:\n%s", got)
	}
	for _, wanted := range []string{"A story title", "187 points by someone", "Another story"} {
		if !strings.Contains(got, wanted) {
			t.Errorf("%q missing:\n%s", wanted, got)
		}
	}
}

// A real grid still renders as a table, columns intact.
func TestLocalFetchKeepsADataTable(t *testing.T) {
	page := `<html><body><main><article><h1>Protocols</h1>
<table><tr><th>Protocol</th><th>Location</th></tr>
<tr><td>HTTP</td><td>https://www.kernel.org/pub/</td></tr>
<tr><td>GIT</td><td>https://git.kernel.org/</td></tr></table>
</article></main></body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "| Protocol | Location |") || !strings.Contains(got, "| --- | --- |") {
		t.Errorf("a data table lost its grid:\n%s", got)
	}
	if !strings.Contains(got, "| HTTP | https://www.kernel.org/pub/ |") {
		t.Errorf("a data row lost its columns:\n%s", got)
	}
}

// localRepoFileTree builds the file listing a repository landing page carries:
// a data table beside the README, one row per file, each name a link into the
// tree. It is the shape github.com writes, written here without GitHub's class
// names so the rules that keep it cannot lean on them.
func localRepoFileTree(count int) string {
	var rows strings.Builder
	for i := 1; i <= count; i++ {
		name := "dir" + strconv.Itoa(i)
		rows.WriteString(`<tr><td><a href="/owner/repo/tree/main/` + name + `">` + name + `</a></td>` +
			`<td>a commit message for ` + name + `</td><td>2026-11-0` + strconv.Itoa(i%9+1) + `</td></tr>`)
	}
	return `<table><thead><tr><th>Name</th><th>Last commit message</th><th>Last commit date</th></tr></thead>` +
		`<tbody>` + rows.String() + `</tbody></table>`
}

// A repository landing page holds two things a reader came for: the README and
// the listing of the files in the repository. The README sits in <article>, the
// listing in a table beside it, and the table was discarded with the container
// that lost the choice: a fetch of github.com/sunoaki/vpp answered with the
// README alone.
func TestLocalFetchKeepsADataTableBesideTheArticle(t *testing.T) {
	readme := strings.Repeat("This is the README body of the repository. ", 20)
	page := `<html><body><main>
<div class="tree">` + localRepoFileTree(6) + `</div>
<article><h1>The README</h1><p>` + readme + `</p></article>
</main></body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "The README") {
		t.Fatalf("the article was not chosen:\n%s", got)
	}
	for _, wanted := range []string{
		"| Name | Last commit message | Last commit date |",
		"| [dir1](http://",
		"| a commit message for dir1 | 2026-11-02 |",
		"| [dir6](http://",
		"| a commit message for dir6 | 2026-11-07 |",
	} {
		if !strings.Contains(got, wanted) {
			t.Errorf("the file listing was dropped with the article's container: %q missing\n%s", wanted, got)
		}
	}
}

// The table is kept once and only beside the chosen container: a table that is
// part of the rendered body must not be written a second time, and the link
// appendix must not be used as the route for the listing's addresses.
func TestLocalFetchWritesADataTableBesideTheArticleOnce(t *testing.T) {
	readme := strings.Repeat("This is the README body of the repository. ", 20)
	page := `<html><body><main>
<div class="tree">` + localRepoFileTree(3) + `</div>
<article><h1>The README</h1><p>` + readme + `</p>
<table><tr><th>Version</th><th>Date</th></tr><tr><td>1.0</td><td>2026-11-01</td></tr></table>
</article></main></body></html>`

	got := fetchLocalPage(t, page)
	if count := strings.Count(got, "| a commit message for dir1 | 2026-11-02 |"); count != 1 {
		t.Errorf("the listing was written %d times, want once:\n%s", count, got)
	}
	if count := strings.Count(got, "| 1.0 | 2026-11-01 |"); count != 1 {
		t.Errorf("the article's own table was written %d times, want once:\n%s", count, got)
	}
}

// The listing is the page's data, not its chrome, so the nav budget must not
// spend its whole allowance on the header before reaching it. A page whose
// masthead links far more than the scan limit is the shape github.com has: 85
// anchors ahead of the file table, and an appendix of site navigation.
func TestLocalFetchAppendsTheListingLinksNotTheMasthead(t *testing.T) {
	var masthead strings.Builder
	for i := 1; i <= 320; i++ {
		masthead.WriteString(`<li><a href="/site/menu/` + strconv.Itoa(i) + `">Site menu entry ` + strconv.Itoa(i) + `</a></li>`)
	}
	readme := strings.Repeat("This is the README body of the repository. ", 20)
	page := `<html><body>
<header class="masthead"><ul>` + masthead.String() + `</ul></header>
<main><div class="tree">` + localRepoFileTree(6) + `</div>
<article><h1>The README</h1><p>` + readme + `</p></article></main></body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "Site menu entry 1") {
		t.Errorf("the masthead was not collected at all, so the fixture proves nothing:\n%s", got)
	}
	if !strings.Contains(got, "](http://") || !strings.Contains(got, "/tree/main/dir1)") {
		t.Errorf("the listing's links never reached the appendix:\n%s", got)
	}
	for _, wanted := range []string{"/tree/main/dir1)", "/tree/main/dir6)"} {
		if !strings.Contains(got, wanted) {
			t.Errorf("a listing link %q was crowded out by the masthead:\n%s", wanted, got)
		}
	}
}

// A page that is nothing but a masthead still answers with its article alone:
// the table rule keeps a grid that holds data, and the link budget keeps the
// chrome, so neither may turn a navigation page into a listing.
func TestLocalFetchStillTrimsAPureNavigationPage(t *testing.T) {
	var masthead strings.Builder
	for i := 1; i <= 320; i++ {
		masthead.WriteString(`<li><a href="/site/menu/` + strconv.Itoa(i) + `">Site menu entry ` + strconv.Itoa(i) + `</a></li>`)
	}
	readme := strings.Repeat("This is the body of the page. ", 20)
	page := `<html><body>
<nav class="masthead"><ul>` + masthead.String() + `</ul></nav>
<footer class="site-footer"><table>
<tr><th>Follow</th><th>Contact</th></tr>
<tr><td>Mastodon</td><td>press</td></tr>
<tr><td>RSS</td><td>jobs</td></tr>
<tr><td>Newsletter</td><td>support</td></tr>
</table></footer>
<main><div class="sidebar"><table>
<tr><th>Tag</th><th>Count</th></tr>
<tr><td>go</td><td>41</td></tr>
<tr><td>html</td><td>12</td></tr>
<tr><td>css</td><td>7</td></tr>
</table></div>
<article><h1>A post</h1><p>` + readme + `</p></article></main></body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "This is the body of the page.") {
		t.Fatalf("the article was dropped:\n%s", got)
	}
	for _, unwanted := range []string{"| Follow | Contact |", "| Mastodon | press |", "| Tag | Count |", "| go | 41 |"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("a footer table was written beside the article: %q\n%s", unwanted, got)
		}
	}
	// The fixture's own links are all chrome, so the appendix opens with the
	// navigation heading rather than `## Links`. Counting from either heading is
	// what keeps this assertion a guard on the appendix budget: starting only at
	// `## Links` reads zero entries and passes whatever the budget does.
	lines := strings.Split(got, "\n")
	appendix := 0
	inAppendix := false
	for _, line := range lines {
		if line == "## Links" || line == "## Site navigation" {
			inAppendix = true
			continue
		}
		if inAppendix && strings.HasPrefix(line, "- ") {
			appendix++
		}
	}
	if !inAppendix {
		t.Fatalf("the fixture lost its appendix, so this test guards nothing:\n%s", got)
	}
	// 300 navigation links reached the appendix, and the scan ceiling alone keeps
	// at most that many, so the budget must be what trims them. The explicit
	// ceiling catches a budget raised past it: comparing to localMaxAppendedLinks
	// would move with the constant and pass whatever it became.
	if appendix > localMaxAppendedLinks+2 {
		t.Errorf("the appendix holds %d entries, so the masthead crowded out its own budget:\n%s", appendix, got)
	}
	if appendix > 200 {
		t.Errorf("the appendix holds %d entries, so the budget no longer trims it:\n%s", appendix, got)
	}
	if !strings.Contains(got, "[Site menu entry 1](") {
		t.Errorf("the masthead was trimmed to nothing, so the fixture proves nothing:\n%s", got)
	}
}

// The table beside the article is data, and a blog's comment grid is data too:
// nothing structural tells the two apart. The answer is therefore bounded rather
// than the shape judged — a table longer than localMaxAppendedTableRows keeps its
// header and its first rows and says how many it left out.
func TestLocalFetchBoundsALongTableBesideTheArticle(t *testing.T) {
	var rows strings.Builder
	for i := 1; i <= 300; i++ {
		rows.WriteString(`<tr><td>commenter` + strconv.Itoa(i) + `</td><td>a comment body number ` + strconv.Itoa(i) + `</td></tr>`)
	}
	// The article out-weighs the grid, so the article is the chosen container and
	// the grid is the table beside it. A shorter article lets the grid win the
	// choice, which renders it as the body and tests the wrong path.
	readme := strings.Repeat("This is the body of the page. ", 300)
	page := `<html><body><main>
<article><h1>A post</h1><p>` + readme + `</p></article>
<div class="comments"><table><thead><tr><th>Author</th><th>Comment</th></tr></thead><tbody>` +
		rows.String() + `</tbody></table></div></main></body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "| Author | Comment |") {
		t.Fatalf("the comment grid was not written beside the article:\n%s", got)
	}
	if !strings.Contains(got, "| commenter1 | a comment body number 1 |") {
		t.Errorf("the first row of the grid was dropped:\n%s", got)
	}
	written := strings.Count(got, "| commenter")
	if written > localMaxAppendedTableRows {
		t.Errorf("the grid wrote %d rows, want at most %d:\n%s", written, localMaxAppendedTableRows, got)
	}
	if !strings.Contains(got, "more rows") {
		t.Errorf("a truncated grid said nothing about what it left out:\n%s", got)
	}
}

// localRepoListing builds the row markup of a repository's root listing: one
// row per entry, each name a link into the tree. The generator writes it without
// GitHub's class names, because the rule that keeps it must not lean on them.
func localRepoListing(count int) (string, []string) {
	var rows strings.Builder
	var names []string
	for i := 1; i <= count; i++ {
		name := "entry" + strconv.Itoa(i)
		names = append(names, name)
		rows.WriteString(`<tr><td><a href="/owner/repo/tree/main/` + name + `">` + name + `</a></td>` +
			`<td>a commit message for ` + name + `</td><td>2026-11-01</td></tr>`)
	}
	return `<table><thead><tr><th>Name</th><th>Last commit message</th><th>Last commit date</th></tr></thead>` +
		`<tbody>` + rows.String() + `</tbody></table>`, names
}

// A large repository's root listing is what the row ceiling exists to carry, not
// what it may cut. The roots of rust-lang/rust and kubernetes/kubernetes carry 38
// and 36 rows, and torvalds/linux 42; a ceiling below that showed a truncation
// marker as the first thing a reader saw on exactly the page this rule is for.
func TestLocalFetchKeepsALargeRepositoryListingWhole(t *testing.T) {
	// The article must out-weigh the listing, or it loses the container choice and
	// the listing renders as the body, where no ceiling applies.
	readme := strings.Repeat("This is the README body of the repository. ", 300)
	// The ceiling counts the header row, so the largest listing that fits whole is
	// one name short of it. That case is the boundary; 38 and 42 are the real pages.
	largest := localMaxAppendedTableRows - 1
	for _, count := range []int{38, 42, largest} {
		t.Run(strconv.Itoa(count)+"_rows", func(t *testing.T) {
			listing, names := localRepoListing(count)
			page := `<html><body><main>
<div class="tree">` + listing + `</div>
<article><h1>The README</h1><p>` + readme + `</p></article>
</main></body></html>`

			got := fetchLocalPage(t, page)
			for _, name := range []string{names[0], names[len(names)-1]} {
				if !strings.Contains(got, "| ["+name+"](http") ||
					!strings.Contains(got, "| a commit message for "+name+" | 2026-11-01 |") {
					t.Errorf("a %d-row listing lost %q:\n%s", count, name, got)
				}
			}
			if strings.Contains(got, "more rows") {
				t.Errorf("a %d-row listing was summarised, but the ceiling is %d:\n%s",
					count, localMaxAppendedTableRows, got)
			}
		})
	}
}

// The row ceiling is per table, so three tables each at the ceiling would still
// be three answers' worth of side data. The budget bounds them together, and the
// table the budget cuts says how many rows it left out.
func TestLocalFetchKeepsAppendedTablesWithinTheRowBudget(t *testing.T) {
	// The article must out-weigh the grids, or it loses the container choice and
	// the grids render as the body instead of being appended.
	readme := strings.Repeat("This is the README body of the repository. ", 200)
	var overview strings.Builder
	for i := 1; i <= localMaxAppendedTables; i++ {
		listing, _ := localRepoListing(localMaxAppendedTableRows)
		overview.WriteString(`<div class="grid` + strconv.Itoa(i) + `">` + listing + `</div>`)
	}
	page := `<html><body><main>` + overview.String() +
		`<article><h1>The README</h1><p>` + readme + `</p></article></main></body></html>`

	got := fetchLocalPage(t, page)
	// The article holds no table of its own, so every row line in the answer came
	// from a grid beside it. The separator under a header is markdown syntax and
	// the summary marker is the note about what was cut; neither is a grid row.
	written := 0
	for _, line := range strings.Split(got, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") || strings.HasPrefix(line, "| ---") || strings.Contains(line, "more rows") {
			continue
		}
		written++
	}
	if written == 0 {
		t.Fatalf("no appended table reached the answer, so the budget was not exercised:\n%s", got)
	}
	if written > localMaxAppendedTableBudget {
		t.Errorf("the appended tables wrote %d rows, want at most %d:\n%s", written, localMaxAppendedTableBudget, got)
	}
	if written < localMaxAppendedTableBudget {
		t.Errorf("the appended tables stopped at %d rows, so the budget left room unused:\n%s", written, got)
	}
	if !strings.Contains(got, "more rows") {
		t.Errorf("a table the budget cut said nothing about what it left out:\n%s", got)
	}
}

// A short grid beside the article is still data: a two-row spec table or a
// one-entry release table carries content the article does not, and dropping it
// left it in neither the body nor the appendix.
func TestLocalFetchKeepsAShortGridBesideTheArticle(t *testing.T) {
	readme := strings.Repeat("This is the body of the page. ", 20)
	for name, table := range map[string]string{
		"header_one_row":     `<table><thead><tr><th>Release</th><th>Date</th></tr></thead><tr><td>2.0</td><td>2026-11-01</td></tr></table>`,
		"headerless_two_row": `<table><tr><td>Download</td><td>https://example.test/dl</td></tr><tr><td>Mirror</td><td>https://mirror.test/dl</td></tr></table>`,
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><body><main><article><h1>A post</h1><p>` + readme + `</p></article>` +
				`<div class="release">` + table + `</div></main></body></html>`
			got := fetchLocalPage(t, page)
			if !strings.Contains(got, "| --- |") {
				t.Errorf("a short data grid was dropped: it reached neither the body nor the appendix\n%s", got)
			}
		})
	}
}

// collectLocalLinks asks the chrome question once per element rather than once
// per anchor. Asking it per anchor made the walk superlinear: each call walks the
// ancestors, and an <aside> ancestor scans its own subtree, so a sidebar holding
// a few thousand archived links cost O(anchors × subtree). A blog's archive list
// is exactly that shape, and it is the shape the link appendix exists for.
//
// The bound is the walk's own growth rather than a wall-clock constant: doubling
// the links must not more than triple the time. A quadratic walk quadruples it.
// The absolute ceilings keep a machine that is merely slow from failing the test
// while still catching the runaway case, which used to take minutes.
func TestLocalFetchCollectsALargeArchiveInLinearTime(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	measure := func(count int) time.Duration {
		var links strings.Builder
		for i := 0; i < count; i++ {
			n := strconv.Itoa(i)
			links.WriteString(`<li><a href="/archive/` + n + `">Archived entry ` + n + `</a></li>`)
		}
		readme := strings.Repeat("This is the article body. ", 30)
		page := `<html><body><main><article><h1>A post</h1><p>` + readme + `</p></article>` +
			`<aside class="archive"><ul>` + links.String() + `</ul></aside></main></body></html>`
		pageURL, err := url.Parse("http://example.test/")
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if _, err := extractLocalHTML([]byte(page), pageURL); err != nil {
			t.Fatalf("extract %d links: %v", count, err)
		}
		return time.Since(start)
	}

	// The first call also pays for parsing its own page, which is linear too, so
	// both measurements are warm after a small throwaway extraction.
	measure(10)
	small := measure(3000)
	large := measure(6000)
	if large > time.Second {
		t.Errorf("6000 archived links took %s, which no linear walk needs", large)
	}
	// Doubling the anchors must not more than triple the time. The floor keeps
	// timer noise on a fast machine from turning a sub-millisecond reading into
	// a ratio.
	if small > 20*time.Millisecond && large > 3*small {
		t.Errorf("doubling the links took %s from %s, so collection is not linear", large, small)
	}
}

// encodeGBK writes the text as a GBK page body, the encoding people.com.cn and
// most older Chinese sites serve.
func encodeGBK(t *testing.T, text string) []byte {
	t.Helper()
	encoded, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatalf("encode gbk: %v", err)
	}
	return encoded
}

func serveLocalPage(body []byte, contentType string, headers map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		for key, value := range headers {
			w.Header().Set(key, value)
		}
		_, _ = w.Write(body)
	}
}

// A GBK page read as UTF-8 comes out as mojibake. The header names the encoding,
// and the decoder has to follow it.
func TestLocalFetchDecodesAGBKPage(t *testing.T) {
	long := strings.Repeat("这是页面的正文。", 60)
	page := `<html><body><article><h1>中文标题</h1><p>` + long + `</p></article></body></html>`

	got := fetchLocalPageFrom(t, serveLocalPage(encodeGBK(t, page), "text/html; charset=gbk", nil))
	if !strings.Contains(got, "这是页面的正文") {
		t.Fatalf("a GBK page was read as mojibake:\n%s", got)
	}
	if !strings.Contains(got, "中文标题") {
		t.Errorf("the heading was not decoded:\n%s", got)
	}
}

// people.com.cn answers with charset=gbk in the header while its markup says
// utf-8. The header describes the bytes, so it wins.
func TestLocalFetchPrefersTheHeaderCharsetOverTheMetaTag(t *testing.T) {
	long := strings.Repeat("这是页面的正文。", 60)
	page := `<html><head><meta http-equiv="content-type" content="text/html; charset=utf-8"></head>
<body><article><p>` + long + `</p></article></body></html>`

	got := fetchLocalPageFrom(t, serveLocalPage(encodeGBK(t, page), "text/html; charset=gbk", nil))
	if !strings.Contains(got, "这是页面的正文") {
		t.Fatalf("the meta tag won over the header:\n%s", got)
	}
	if strings.Contains(got, "\ufffd") {
		t.Errorf("the body came back with replacement characters:\n%s", got)
	}
}

// The header may name no charset at all; a page declaring it in a meta tag is
// still decodable.
func TestLocalFetchSniffsTheMetaCharsetWhenTheHeaderHasNone(t *testing.T) {
	page := `<html><head><meta charset="gbk"></head><body><article><p>` +
		strings.Repeat("这是页面的正文。", 60) + `</p></article></body></html>`

	got := fetchLocalPageFrom(t, serveLocalPage(encodeGBK(t, page), "text/html", nil))
	if !strings.Contains(got, "这是页面的正文") {
		t.Fatalf("the meta charset was not applied:\n%s", got)
	}
}

// A blog's pagination and its archive links are the only route to the older
// pages. Both used to disappear with the nav they sit in.
func TestLocalFetchKeepsPaginationAndArchiveLinks(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>A post</h1><p>` + long + `</p>
<nav class="pagination"><a href="/page/2/">下一页</a><a href="/archives/">归档</a></nav>
</article></main></body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"[下一页](http://", "/page/2/", "[归档](http://", "/archives/"} {
		if !strings.Contains(got, want) {
			t.Errorf("pagination link %q missing:\n%s", want, got)
		}
	}
}

// A pagination strip is a row of anchors with no whitespace between them in the
// source: the layout separates them by CSS, so the markup runs them together.
// blog.186526.xyz is the live example, and its strip came out as
// "1[2](https://blog.186526.xyz/page/2/)[3](…)[4](…)", which reads as one word.
// Each page number is a separate unit a reader clicks.
func TestLocalFetchSeparatesAdjacentPageLinks(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>A listing</h1><p>` + long + `</p>
<nav class=pagination role=navigation aria-label=pagination>
<a class="page-link disabled" aria-disabled=true><svg viewBox="0 0 24 24"><path d="M15 6l-6 6 6 6"/></svg>
</a><a class="page-link current" aria-label="Page 1" aria-current=page>1
</a><a class=page-link href=/page/2/ aria-label="Page 2">2
</a><a class=page-link href=/page/3/ aria-label="Page 3">3
</a><a class=page-link href=/page/4/ aria-label="Page 4">4
</a><a class=page-link href=/page/2/ aria-label="Next page"><svg viewBox="0 0 24 24"><path d="M9 6l6 6-6 6"/></svg>
</a></nav>
</article></main></body></html>`

	got := fetchLocalBody(t, page)

	// The current page has no href, so it is written as its bare label. That
	// label must not run into the first link.
	index := strings.Index(got, "[2](http")
	if index < 0 {
		t.Fatalf("the second page's link was dropped:\n%s", got)
	}
	if !localPrecededBySpace(got, index) {
		t.Errorf("the current page number runs into the first link:\n%s", got)
	}
	if before := strings.TrimRight(got[:index], " \t\n"); !strings.HasSuffix(before, "1") {
		t.Errorf("the page number is not a unit of its own: %q precedes the first link\n%s", before, got)
	}
	for _, link := range []string{"[3](http", "[4](http"} {
		index := strings.Index(got, link)
		if index < 0 {
			t.Fatalf("%q was dropped:\n%s", link, got)
		}
		if !localPrecededBySpace(got, index) {
			t.Errorf("%q runs into the page number before it:\n%s", link, got)
		}
	}
	// The disabled anchor and the next-page anchor hold only an svg, so they add
	// no label at all; a separator must not turn them into an empty link.
	if strings.Contains(got, "[](") || strings.Contains(got, "![](") {
		t.Errorf("an anchor holding only an icon was written as an empty label:\n%s", got)
	}
}

// localPrecededBySpace reports whether the text ending at index ends a word: the
// character before it is whitespace, which is what keeps one unit from being read
// as part of the previous one.
func localPrecededBySpace(text string, index int) bool {
	if index <= 0 || index > len(text) {
		return false
	}
	switch text[index-1] {
	case ' ', '\t', '\n':
		return true
	}
	return false
}

// The separator is a property of the container's output, not of a nav: a row of
// links is written by a definition list or a contents list too, and the page
// names none of them in a way the extractor could match on.
func TestLocalFetchSeparatesAdjacentLinksInAnyContainer(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>A listing</h1><p>` + long + `</p>
<dl><dt>Where</dt><dd><a href="/here">here</a><a href="/there">there</a></dd></dl>
<nav id="TableOfContents"><a href="#first">First</a><a href="#second">Second</a></nav>
</article></main></body></html>`

	got := fetchLocalBody(t, page)
	for _, link := range []string{"[here](http", "[there](http", "[First](#first)", "[Second](#second)"} {
		index := strings.Index(got, link)
		if index < 0 {
			t.Fatalf("%q was dropped:\n%s", link, got)
		}
		if !localPrecededBySpace(got, index) {
			t.Errorf("%q runs into the link before it:\n%s", link, got)
		}
	}
}

// A listing page titles each entry with a link, so the heading wraps the anchor
// rather than sitting beside it. Folding the heading's subtree into one text run
// wrote the title and dropped its address: blog.186526.xyz's index came out as
// "## 即使过了做梦的年纪" with no way to reach the post.
func TestLocalFetchKeepsTheLinkInsideAHeading(t *testing.T) {
	page := `<html><body><main><section class="article-list"><article>
<header class="article-header">
<header class="article-category"><a href="/categories/essay/">随笔</a></header>
<div class="article-title-wrapper"><h2 class="article-title"><a href="/post/time-lapse/">即使过了做梦的年纪</a></h2></div>
<footer class="article-meta"><time>10月 27, 2026</time></footer>
</header></article>
<article>
<h2 class="article-title"><a href="/post/source-based-routing/">在 Linux Router 上配置源进源出</a></h2>
</article></section></main></body></html>`

	got := fetchLocalBody(t, page)
	for _, wanted := range []string{
		"## [即使过了做梦的年纪](http://",
		"/post/time-lapse/",
		"## [在 Linux Router 上配置源进源出](http://",
		"/post/source-based-routing/",
	} {
		if !strings.Contains(got, wanted) {
			t.Errorf("%q missing: the heading's link was folded away\n%s", wanted, got)
		}
	}
	if !strings.Contains(got, "10月 27, 2026") {
		t.Errorf("the date line was lost:\n%s", got)
	}
}

// A heading holds more than a link: the sentence around it is plain text, and
// wrapping the whole heading in one label would give that text the link's target.
// Only the anchor keeps the address.
func TestLocalFetchLinksOnlyTheAnchorInsideAHeading(t *testing.T) {
	page := `<html><body><main><article><h1>A post</h1>
<h2>Read <a href="/elsewhere/">this note</a> first</h2>
<p>` + strings.Repeat("The body of the post. ", 20) + `</p></article></main></body></html>`

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "## Read [this note](http://") {
		t.Errorf("the heading's anchor lost its target:\n%s", got)
	}
	if strings.Contains(got, "[Read this note first]") {
		t.Errorf("the whole heading was wrapped in the anchor's target:\n%s", got)
	}
	if !strings.Contains(got, "first") {
		t.Errorf("the heading lost the text after its anchor:\n%s", got)
	}
}

// The page's own structure is kept while the site menu is dropped, both named
// by their attributes: kubernetes.io uses id=TableOfContents, others aria-label.
func TestLocalFetchClassifiesNavsByName(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body>
<nav class="site-menu"><a href="/about">About the site</a><a href="/login">Sign in</a></nav>
<main><article><h1>A document</h1><p>` + long + `</p>
<nav id="TableOfContents"><a href="#first">First section</a><a href="#second">Second section</a></nav>
</article></main></body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"[First section](#first)", "[Second section](#second)"} {
		if !strings.Contains(got, want) {
			t.Errorf("a contents entry was dropped: %q missing\n%s", want, got)
		}
	}
	if strings.Contains(got, "About the site") || strings.Contains(got, "Sign in") {
		t.Errorf("the site menu reached the text:\n%s", got)
	}
}

// 186526.xyz puts its cards in custom elements rather than divs. A container scan
// that only knew div, main and article fell back to the whole body and answered
// with the page template's text instead of the cards.
func TestLocalFetchTakesAContainerOfCustomElements(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><app><contents><group><card><p>` + long + `</p></card></contents></app>
<aside class="sidebar"><ul><li><a href="/x">A sidebar entry</a></li><li><a href="/y">Another entry</a></li></ul></aside>
</body></html>`

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "This is the body of the page.") {
		t.Fatalf("the custom container was not chosen:\n%s", got)
	}
	if strings.Contains(got, "A sidebar entry") {
		t.Errorf("the sidebar reached the text:\n%s", got)
	}
}

// github.com keeps the repository chrome in <main> and the README in <article>.
// The chrome holds more text, so density alone picked it and the answer held
// "Latest commit" and "Folders and files" instead of the README.
func TestLocalFetchPrefersTheArticleOverADenserMain(t *testing.T) {
	chrome := strings.Repeat(`<div class="file-row"><a href="/tree/main/a">Folder a</a> <span>Latest commit</span></div>`, 40)
	readme := strings.Repeat("This is the README body of the repository. ", 20)
	page := `<html><body><main><div id="repo-chrome">` + chrome + `</div>
<article class="markdown-body"><h1>The README</h1><p>` + readme + `</p></article></main></body></html>`

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "The README") {
		t.Fatalf("the article was not chosen:\n%s", got)
	}
	if strings.Contains(got, "Latest commit") || strings.Contains(got, "Folders and files") {
		t.Errorf("the repository chrome reached the text:\n%s", got)
	}
}

// A card's only label is its image's alt and its only address the image's src.
// Writing the alt alone left every card on 186526.xyz without a target.
func TestLocalFetchWritesAnImagesAddress(t *testing.T) {
	page := `<html><body><article><h1>Cards</h1>
<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p>
<img alt="图" src="/a.png">
<img src="/b.png">
</article></body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"![图](http://", "/a.png)", "![](http://", "/b.png)"} {
		if !strings.Contains(got, want) {
			t.Errorf("image link %q missing:\n%s", want, got)
		}
	}
}

// An image with no address at all is a placeholder, not a picture. Resolving the
// empty attribute against the page turned every one of sspai.com's fourteen
// lazy-load images into a link to the page itself, and writing it as an image
// with no address produced a broken image, so the alt is written as the plain
// text it is.
func TestLocalFetchWritesNoAddressForAnImageWithoutSrc(t *testing.T) {
	page := `<html><body><article><h1>Cards</h1>
<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p>
<img alt="派早报">
<a href="/post"><img alt="A card"></a>
</article></body></html>`

	got := fetchLocalBody(t, page)
	if strings.Contains(got, "![派早报]") {
		t.Errorf("an image without src was given the page's own address:\n%s", got)
	}
	if strings.Contains(got, "![A card]") {
		t.Errorf("a card image without src was given the page's own address:\n%s", got)
	}
	if !strings.Contains(got, "\n派早报\n") {
		t.Errorf("the image lost its label:\n%s", got)
	}
}

// An aside wrapping the page's article is layout, not chrome: kernel.org keeps
// its whole front page in <aside id="featured">, and dropping the wrapper took
// the release matrix with it.
func TestLocalFetchKeepsAnArticleInsideAnAside(t *testing.T) {
	long := strings.Repeat("This is the release body of the page. ", 40)
	page := `<html><body>
<aside id="featured" class="body"><article><h1>Releases</h1><p>` + long + `</p></article></aside>
<section id="extras"><h2>Other resources</h2><ul><li><a href="/x">Git Trees</a></li></ul></section>
</body></html>`

	got := fetchLocalBody(t, page)
	if !strings.Contains(got, "This is the release body of the page.") {
		t.Fatalf("the article inside the aside was dropped:\n%s", got)
	}
	if !strings.Contains(got, "Releases") {
		t.Errorf("the article lost its heading:\n%s", got)
	}
}

// A lazy loader parks an inline SVG or GIF in src and keeps the real address in
// another attribute. Writing the placeholder as the address replaced master's
// usable ![alt] with base64 junk on wpbeginner.com/blog, so the alt is written as
// plain text instead.
func TestLocalFetchDoesNotWriteAnInlineImagePlaceholder(t *testing.T) {
	page := `<html><body><article><h1>Cards</h1>
<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p>
<img alt="lazy" src="data:image/gif;base64,R0lGODlhAQABAAAAACw=">
<a href="/post"><img alt="A card" src="data:image/svg+xml,%3Csvg%3E%3C/svg%3E"></a>
</article></body></html>`

	got := fetchLocalBody(t, page)
	if strings.Contains(got, "data:image") {
		t.Errorf("an inline placeholder was written as an image address:\n%s", got)
	}
	if !strings.Contains(got, "\nlazy\n") {
		t.Errorf("the labelled image lost its label:\n%s", got)
	}
}

// A scheme is case-insensitive, so an uppercase JavaScript: href is a script
// call too and must not reach the appendix.
func TestLocalFetchSkipsAnUppercaseScriptHref(t *testing.T) {
	page := `<!DOCTYPE html><html><body><main><article><h1>A post</h1>
<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p></article></main>
<aside class="sidebar"><ul><li><a href="JavaScript:void(0)">Upper js</a></li></ul></aside>
</body></html>`

	got := fetchLocalPage(t, page)
	if strings.Contains(got, "javascript:") || strings.Contains(got, "Upper js") {
		t.Errorf("an uppercase script call reached the appendix:\n%s", got)
	}
}

// An aside that wraps the page's article is layout, but only outside an article:
// a related-posts widget nests its own article snippets inside the post, and
// rendering it appends the teasers to the body. Master dropped it, so this keeps
// that.
func TestLocalFetchDropsARelatedPostsAsideInsideTheArticle(t *testing.T) {
	page := `<html><body><main><article><h1>The post</h1>
<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p>
<aside class="sidebar"><article><p>RELATED_TEASER A related post title.</p></article></aside>
</article></main></body></html>`

	got := fetchLocalBody(t, page)
	if strings.Contains(got, "RELATED_TEASER") {
		t.Errorf("a related-posts aside inside the article reached the body:\n%s", got)
	}
	if !strings.Contains(got, "This is the body of the page.") {
		t.Errorf("the article body was dropped along with the aside:\n%s", got)
	}
}

// A nav is the page's structure only when a whole name token says so. A menu
// whose class merely contains the letters of "toc" is still a menu.
func TestLocalFetchDoesNotReadANavNameFromASubstring(t *testing.T) {
	long := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>A document</h1><p>` + long + `</p>
<nav class="stock-ticker"><a href="/quotes">Stock quotes</a></nav>
<nav class="protocol-links"><a href="/protocol">A protocol</a></nav>
<nav class="contentstack"><a href="/stack">Content stack</a></nav>
</article></main></body></html>`

	got := fetchLocalBody(t, page)
	for _, unwanted := range []string{"Stock quotes", "A protocol", "Content stack"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("a menu named by a substring reached the text: %q\n%s", unwanted, got)
		}
	}
}

// A protocol-relative address names no scheme; it has to take the page's.
func TestLocalFetchResolvesAProtocolRelativeAddress(t *testing.T) {
	page := `<html><body><article><h1>Cards</h1>
<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p>
<img alt="x" src="//cdn.example/x.png">
<a href="//cdn.example/page">A protocol-relative link</a>
</article></body></html>`

	got := fetchLocalBody(t, page)
	for _, want := range []string{"![x](http://cdn.example/x.png)", "[A protocol-relative link](http://cdn.example/page)"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q missing:\n%s", want, got)
		}
	}
}

// The fetch asks for compressed bodies, so the transport hands them over still
// compressed: the extractor has to undo the encoding itself.
func TestLocalFetchDecodesACompressedBody(t *testing.T) {
	page := []byte(`<html><body><article><h1>Compressed</h1><p>` +
		strings.Repeat("This is the body of the page. ", 40) + `</p></article></body></html>`)

	var gzipped bytes.Buffer
	gzipWriter := gzip.NewWriter(&gzipped)
	if _, err := gzipWriter.Write(page); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}

	var brotlied bytes.Buffer
	brotliWriter := brotli.NewWriter(&brotlied)
	if _, err := brotliWriter.Write(page); err != nil {
		t.Fatal(err)
	}
	if err := brotliWriter.Close(); err != nil {
		t.Fatal(err)
	}

	var rawDeflated bytes.Buffer
	flateWriter, err := flate.NewWriter(&rawDeflated, flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := flateWriter.Write(page); err != nil {
		t.Fatal(err)
	}
	if err := flateWriter.Close(); err != nil {
		t.Fatal(err)
	}

	for name, body := range map[string]struct {
		encoding string
		body     []byte
	}{
		"gzip":    {"gzip", gzipped.Bytes()},
		"br":      {"br", brotlied.Bytes()},
		"deflate": {"deflate", rawDeflated.Bytes()},
	} {
		t.Run(name, func(t *testing.T) {
			got := fetchLocalPageFrom(t, serveLocalPage(body.body, "text/html; charset=utf-8",
				map[string]string{"Content-Encoding": body.encoding}))
			if !strings.Contains(got, "Compressed") || !strings.Contains(got, "This is the body of the page.") {
				t.Errorf("a %s body was not decoded:\n%s", body.encoding, got)
			}
		})
	}
}

// The appendix exists to carry the links the body leaves out, and it must not
// repeat one: the same address three times is still one entry, and a fragment or
// a script call is no entry at all.
func TestLocalFetchCollectsEachLinkOnce(t *testing.T) {
	page := `<html><body><main><article><h1>A post</h1>
<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p></article></main>
<aside class="sidebar"><ul>
<li><a href="/archives/">归档</a></li>
<li><a href="/archives/">归档 again</a></li>
<li><a href="/archives/">归档 a third time</a></li>
<li><a href="#top">Back to top</a></li>
<li><a href="javascript:void(0)">A script call</a></li>
</ul></aside></body></html>`

	got := fetchLocalPage(t, page)
	if count := strings.Count(got, "/archives/"); count != 1 {
		t.Errorf("the archive link was written %d times, want once:\n%s", count, got)
	}
	if strings.Contains(got, "javascript:") || strings.Contains(got, "Back to top") {
		t.Errorf("a link that points at no page reached the appendix:\n%s", got)
	}
}

// The appendix exists to carry what the body leaves out, and its dedupe has to
// read the whole address: a body link to /ab must not stand in for a sidebar
// link to /a.
func TestLocalFetchDoesNotSwallowAShorterHref(t *testing.T) {
	page := `<html><body><main><article><h1>A post</h1>
<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p>
<p><a href="/ab">A body link</a></p></article></main>
<aside class="sidebar"><ul><li><a href="/a">A sidebar link</a></li></ul></aside>
</body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "- [A sidebar link](http://") {
		t.Errorf("the shorter address was swallowed by the longer one:\n%s", got)
	}
}

// collectLocalLinks already tells the page's own links from its chrome, and the
// appendix used to spend that answer: everything landed in one flat list, so a
// reader could not tell the entries of the page from the site's menu. A blog
// index put its categories, tag cloud, archive years and footer credits in the
// same list as the links to its posts, and a repository page mixed the file
// table with the marketing footer.
func TestLocalFetchGroupsTheAppendixByPageRegion(t *testing.T) {
	prose := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body>
	<header class="masthead"><a href="/nav/header-a">Header entry A</a><a href="/nav/header-b">Header entry B</a></header>
	<main>
	<div class="listing">
	<a href="/entry/one">Content entry one</a>
	<a href="/entry/two">Content entry two</a>
	<a href="/entry/three">Content entry three</a>
	</div>
	<article><h1>A post</h1><p>` + prose + `</p></article>
	</main>
	<aside class="sidebar"><a href="/nav/side-a">Sidebar entry A</a><a href="/nav/side-b">Sidebar entry B</a></aside>
	<footer class="site-footer"><a href="/nav/foot-a">Footer entry A</a><a href="/nav/foot-b">Footer entry B</a></footer>
	</body></html>`

	got := fetchLocalPage(t, page)
	_, appendix, ok := strings.Cut(got, "\n## Links\n")
	if !ok {
		t.Fatalf("the page got no appendix:\n%s", got)
	}
	pageLinks, navigation, ok := strings.Cut(appendix, "\n### Site navigation\n")
	if !ok {
		t.Fatalf("the appendix does not name the group its navigation links are in:\n%s", got)
	}

	for _, want := range []string{"- [Content entry one](http", "- [Content entry two](http", "- [Content entry three](http"} {
		if !strings.Contains(pageLinks, want) {
			t.Errorf("the page's own link %q is not in the appendix's first group:\n%s", want, got)
		}
		if strings.Contains(navigation, want) {
			t.Errorf("the page's own link %q was filed as navigation:\n%s", want, got)
		}
	}
	for _, want := range []string{"- [Header entry A](http", "- [Header entry B](http", "- [Sidebar entry A](http", "- [Sidebar entry B](http", "- [Footer entry A](http", "- [Footer entry B](http"} {
		if !strings.Contains(navigation, want) {
			t.Errorf("the navigation link %q is not in the appendix's navigation group:\n%s", want, got)
		}
		if strings.Contains(pageLinks, want) {
			t.Errorf("the navigation link %q was filed as a link of the page:\n%s", want, got)
		}
	}
}

// A page whose own links are all in the body already has nothing for the
// appendix's first group. sunoaki.net's BGP-communities page is that shape: its
// section links are a table of contents the body carries, so the only entries
// left are the site's menu and footer. Opening `## Links` and writing nothing
// under it would read as a section with entries the reader never sees.
func TestLocalFetchOpensTheAppendixWithTheGroupThatHasEntries(t *testing.T) {
	prose := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>A post</h1><p>` + prose + `</p></article></main>
	<footer class="site-footer"><a href="/nav/foot-a">Footer entry A</a></footer>
	</body></html>`

	got := fetchLocalPage(t, page)
	if strings.Contains(got, "## Links\n\n") {
		t.Errorf("the appendix opened a section with no entries under it:\n%s", got)
	}
	if !strings.Contains(got, "## Site navigation\n\n- [Footer entry A](http") {
		t.Errorf("the navigation group did not open the appendix:\n%s", got)
	}
}

// Two links of a page may share a label: a blog names a category and a post
// both 随笔. The appendix keeps both, because dropping one loses a real target,
// and the label carries the address it goes to, because two identical bullets
// that point at different pages read as a duplicate.
func TestLocalFetchDisambiguatesTwoLinksThatShareALabel(t *testing.T) {
	prose := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main>
	<div class="listing"><a href="/post/essays/">随笔</a></div>
	<article><h1>A post</h1><p>` + prose + `</p></article></main>
	<aside class="sidebar"><a href="/categories/essays/">随笔</a></aside>
	</body></html>`

	got := fetchLocalPage(t, page)
	for _, want := range []string{
		"- [随笔 (/post/essays/)](http",
		"- [随笔 (/categories/essays/)](http",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the label shared by two targets was not told apart: %q missing\n%s", want, got)
		}
	}
}

// The post one of the shared labels names is rendered in the body, so only its
// category reaches the appendix. The entry still says where it leads: the body's
// heading 随笔 and a bullet 随笔 below it would otherwise read as the same link
// written twice, which is exactly the live blog index.
func TestLocalFetchTellsTheAppendixLabelApartFromTheBodyHeading(t *testing.T) {
	prose := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main>
	<article><h1>A post</h1><p>` + prose + `</p>
	<div class="listing"><h2><a href="/post/essays/">随笔</a></h2></div></article></main>
	<aside class="sidebar"><a href="/categories/essays/">随笔</a></aside>
	</body></html>`

	got := fetchLocalPage(t, page)
	if !strings.Contains(got, "## [随笔](http") {
		t.Fatalf("the fixture no longer renders the post in the body:\n%s", got)
	}
	if !strings.Contains(got, "- [随笔 (/categories/essays/)](http") {
		t.Errorf("the appendix's 随笔 reads as a repeat of the body's heading:\n%s", got)
	}
}

// The target a repeated label carries is the path the site names, decoded, so a
// Chinese category reads in Chinese. The query and fragment are dropped, since
// they name a position within the page rather than a different page, and an
// address with no path is the site's front page, which the host names.
//
// A path's literal percent sign survives: url.Parse decodes the path already, so
// decoding it again turned %2525 into "%" and named the wrong page.
func TestLocalLinkLabelTargetDecodesTheAddress(t *testing.T) {
	for _, testCase := range []struct{ href, want string }{
		{href: "https://blog.example/post/essays/", want: "/post/essays/"},
		{href: "https://blog.example/categories/%E9%9A%8F%E7%AC%94/", want: "/categories/随笔/"},
		{href: "https://blog.example/tags/go?page=2", want: "/tags/go"},
		{href: "https://blog.example/100%2525ab", want: "/100%25ab"},
		{href: "https://blog.example/x%25e4", want: "/x%e4"},
		{href: "https://blog.example/", want: "blog.example"},
		{href: "https://blog.example", want: "blog.example"},
	} {
		if got := localLinkLabelTarget(testCase.href); got != testCase.want {
			t.Errorf("localLinkLabelTarget(%q) = %q, want %q", testCase.href, got, testCase.want)
		}
	}
}

// Two links whose targets differ only in their query are two pages of a listing,
// and a pagination strip names them the same. Their labels carry the whole
// address, because dropping the query left both reading as "/list".
func TestLocalFetchTellsTwoQueryOnlyLinksApart(t *testing.T) {
	prose := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>A post</h1><p>` + prose + `</p></article></main>
	<nav class="pagination"><a href="/list?page=1">Next</a><a href="/list?page=2">Next</a></nav>
	</body></html>`

	got := fetchLocalPage(t, page)
	var labels []string
	for _, line := range strings.Split(got, "\n") {
		if !strings.HasPrefix(line, "- [Next ") {
			continue
		}
		labels = append(labels, line[:strings.Index(line, "](")])
	}
	if len(labels) != 2 {
		t.Fatalf("the pagination strip did not reach the appendix twice:\n%s", got)
	}
	if labels[0] == labels[1] {
		t.Errorf("two pages of the listing read as one entry: %q twice\n%s", labels[0], got)
	}
	for _, want := range []string{"?page=1)", "?page=2)"} {
		if !strings.Contains(labels[0]+labels[1], want) {
			t.Errorf("the label does not name the page it opens: %q missing\n%s", want, got)
		}
	}
}

// A path may hold the bracket that closes a markdown link's text. Writing it
// plain ends the label early, and the whole bullet stops being a link, so the
// label escapes it. CommonMark reads an unescaped "]" as the close of the text,
// and a label whose parens do not balance is refused as link text.
func TestLocalFetchKeepsALinkWhenTheTargetHoldsMarkdown(t *testing.T) {
	prose := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><article><h1>A post</h1><p>` + prose + `</p></article></main>
	<aside class="sidebar">
	<a href="/tags/a%5Db">Same</a>
	<a href="/tags/a%5Dc">Same</a>
	</aside>
	</body></html>`

	got := fetchLocalPage(t, page)
	for _, want := range []string{`- [Same (/tags/a\]b)](http`, `- [Same (/tags/a\]c)](http`} {
		if !strings.Contains(got, want) {
			t.Fatalf("the label holding a bracket was not escaped: %q missing\n%s", want, got)
		}
	}
	for _, line := range strings.Split(got, "\n") {
		if !strings.HasPrefix(line, "- [Same ") {
			continue
		}
		// The label must hold no unescaped closing bracket, which is what ends it.
		label := line[strings.Index(line, "[")+1 : strings.Index(line, "](")]
		if strings.Contains(strings.ReplaceAll(label, `\]`, ""), "]") {
			t.Errorf("an unescaped bracket closes the link text early: %q", line)
		}
	}
}

// The appendix is one budget, and its truncation marker must count every entry
// the budget left out, whichever group it sat in. A page whose own links fill the
// budget leaves the whole navigation group out: writing the page's own loss and
// saying nothing about the navigation's made 15 missing entries read as 5.
func TestLocalFetchReportsEveryLinkTheBudgetDropped(t *testing.T) {
	var pageLinks strings.Builder
	for i := 1; i <= localMaxAppendedLinks+5; i++ {
		pageLinks.WriteString(`<a href="/entry/` + strconv.Itoa(i) + `">Entry ` + strconv.Itoa(i) + `</a>`)
	}
	var navigation string
	for i := 1; i <= 10; i++ {
		navigation += `<a href="/nav/` + strconv.Itoa(i) + `">Nav ` + strconv.Itoa(i) + `</a>`
	}
	prose := strings.Repeat("This is the body of the page. ", 40)
	page := `<html><body><main><div class="listing">` + pageLinks.String() + `</div>
	<article><h1>A post</h1><p>` + prose + `</p></article></main>
	<footer class="site-footer">` + navigation + `</footer></body></html>`

	got := fetchLocalPage(t, page)
	// 45 page links and 10 navigation links are collected; the budget keeps 40
	// and 0, so 15 were dropped.
	if !strings.Contains(got, "- … 15 more links") {
		t.Errorf("the marker does not count every dropped link:\n%s", got)
	}
	if strings.Contains(got, "- … 5 more links") {
		t.Errorf("the marker counts only the page's own loss:\n%s", got)
	}
}

// A page whose body links everything it has needs no appendix; the body is the
// whole answer.
func TestLocalFetchAppendsNoAppendixWhenTheBodyHasTheLinks(t *testing.T) {
	page := `<html><body><article><h1>Only prose</h1>
<p>` + strings.Repeat("This is the body of the page with no links at all. ", 40) + `</p></article></body></html>`

	got := fetchLocalPage(t, page)
	if strings.Contains(got, "## Links") {
		t.Errorf("a page without extra links got an appendix:\n%s", got)
	}
}

// The document title is the page's <title>, not a line of its rendered body: the
// body is markdown, and the title is read from the document before any subtree
// is chosen.
func TestLocalFetchReportsTheDocumentTitle(t *testing.T) {
	page := `<html><head><title>A post &amp; its notes</title></head><body><article>
<h1>A post &amp; its notes</h1><p>` + strings.Repeat("This is the body of the page. ", 40) + `</p></article></body></html>`

	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: server.URL})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if upstream.Title != "A post & its notes" {
		t.Fatalf("title = %q, want %q", upstream.Title, "A post & its notes")
	}
	if !strings.Contains(string(upstream.Body), "This is the body of the page.") {
		t.Fatalf("the title replaced the body:\n%s", upstream.Body)
	}
}

// A page without a <title> reports no title, and its body is unchanged by the
// title work.
func TestLocalFetchWithoutATitleReportsNone(t *testing.T) {
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body><article><p>` +
			strings.Repeat("This is the body of the page. ", 40) + `</p></article></body></html>`))
	}))
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: server.URL})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if upstream.Title != "" {
		t.Fatalf("title = %q, want empty", upstream.Title)
	}
	if !strings.Contains(string(upstream.Body), "This is the body of the page.") {
		t.Fatalf("the body was lost:\n%s", upstream.Body)
	}
}

// A site that puts its name after the page name does not become the title: the
// suffix is dropped only when it names the page's host, so a dash inside a page
// name survives.
func TestLocalDocumentTitleDropsOnlyTheHostSuffix(t *testing.T) {
	cases := []struct {
		name     string
		rawTitle string
		host     string
		want     string
	}{
		{name: "bare domain after the page name", rawTitle: "BGP communities - sunoaki.net", host: "sunoaki.net", want: "BGP communities"},
		{name: "the site's own label", rawTitle: "A post | blog", host: "blog.example.com", want: "A post"},
		{name: "a dash inside the page name is kept", rawTitle: "Export - Import policy", host: "example.com", want: "Export - Import policy"},
		{name: "no separator at all", rawTitle: "just a title", host: "example.com", want: "just a title"},
		{name: "a suffix that is another site", rawTitle: "A post - other-site.example", host: "example.com", want: "A post - other-site.example"},
		// A suffix that merely starts with the host's first label is not the
		// site's name: "news roundup" says what the post is about.
		{name: "a suffix starting with a subdomain label", rawTitle: "Postgres 17 - news roundup", host: "news.ycombinator.com", want: "Postgres 17 - news roundup"},
		{name: "another suffix starting with a subdomain label", rawTitle: "Install guide - docs for v2", host: "docs.example.com", want: "Install guide - docs for v2"},
		{name: "a suffix starting with the domain word", rawTitle: "Release 1.0 - example roundup", host: "example.com", want: "Release 1.0 - example roundup"},
		{name: "the label alone is still the site name", rawTitle: "A post | blog", host: "blog.example.com", want: "A post"},
		{name: "the bare domain followed by a word is still the site name", rawTitle: "AS47778 - sunoaki.net blog", host: "sunoaki.net", want: "AS47778"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			doc, err := html.Parse(strings.NewReader(`<html><head><title>` + testCase.rawTitle + `</title></head><body></body></html>`))
			if err != nil {
				t.Fatal(err)
			}
			pageURL, err := url.Parse("https://" + testCase.host + "/a/page")
			if err != nil {
				t.Fatal(err)
			}
			if got := localDocumentTitle(doc, pageURL); got != testCase.want {
				t.Fatalf("title = %q, want %q", got, testCase.want)
			}
		})
	}
}

// An inline SVG icon carries its own <title>, which is a label for the icon
// rather than the name of the page. Only the document's <head> names the page.
func TestLocalFetchIgnoresAnInlineSVGTitle(t *testing.T) {
	page := `<html><body><article>
<button><svg><title>Close icon</title><path d="M0 0"/></svg></button>
<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p></article></body></html>`

	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: server.URL})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if upstream.Title != "" {
		t.Fatalf("title = %q, want empty: an icon label is not the page title", upstream.Title)
	}
	if !strings.Contains(string(upstream.Body), "This is the body of the page.") {
		t.Fatalf("the body was lost:\n%s", upstream.Body)
	}
}

// A fragment with no <head> at all must not panic the title lookup.
func TestLocalDocumentTitleWithoutAHeadDoesNotPanic(t *testing.T) {
	for name, markup := range map[string]string{
		"fragment":     `<p>a lone paragraph</p>`,
		"inline svg":   `<svg><title>Close icon</title></svg><p>a paragraph</p>`,
		"empty":        ``,
		"html no head": `<html><body><p>a paragraph</p></body></html>`,
	} {
		t.Run(name, func(t *testing.T) {
			doc, err := html.Parse(strings.NewReader(markup))
			if err != nil {
				t.Fatal(err)
			}
			pageURL, err := url.Parse("https://example.com/a/page")
			if err != nil {
				t.Fatal(err)
			}
			if got := localDocumentTitle(doc, pageURL); got != "" {
				t.Fatalf("title = %q, want empty", got)
			}
		})
	}
}
