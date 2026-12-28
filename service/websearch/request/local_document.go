package request

import (
	"bytes"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/186526/new-api/service/websearch/abstract"

	"golang.org/x/net/html"
)

// extractLocalHTML turns a page into markdown, keeping the page's link
// appendix, which is what every caller of the in-process fetcher received before
// the appendix became optional.
func extractLocalHTML(body []byte, pageURL *url.URL) (localPage, error) {
	return extractLocalDocument(body, pageURL, true, false)
}

// extractLocalDocument checks for an intact file before Markdown rendering
// removes the layout and whitespace that distinguish it from an article.
//
// keepLinks decides whether the page's link appendix is written. A caller that
// asked for the body alone skips collecting the links as well as writing them,
// because a scan of every anchor is work whose result is then discarded.
func extractLocalDocument(body []byte, pageURL *url.URL, keepLinks, capped bool) (localPage, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return localPage{}, fmt.Errorf("websearch: parse html: %w", err)
	}

	// The title is read from the document, before any subtree is chosen or
	// pruned: <title> sits in <head>, which is never part of the body.
	facts := localPageFacts{page: localPage{Title: localDocumentTitle(doc, pageURL)}, markup: body, structure: readLocalDocumentShape(doc)}
	// Login detection needs the original heading above a credential field.
	if facts.structure.credential || capped {
		return renderLocalDocument(doc, pageURL, keepLinks, facts)
	}
	view, isFile := detectLocalFileView(doc, pageURL)
	if isFile && !view.incomplete {
		page := view.filePage("")
		if page.Title == "" {
			page.Title = facts.page.Title
		}
		return page, facts.checkAccess(pageURL, page.Content)
	}
	// Inspect the toolbar before pruning. The download waits until the
	// rendered document has passed the ordinary challenge and login checks.
	if isFile && view.incomplete {
		facts.page.rawTarget = view.rawTarget(doc, pageURL)
	}
	return renderLocalDocument(doc, pageURL, keepLinks, facts)
}

func (facts localPageFacts) checkAccess(pageURL *url.URL, content string) error {
	facts.page.Content = content
	if reason, blocked := localSoftBlock(facts); blocked {
		return localSoftBlockError{URL: localBaseURL(pageURL), Reason: reason}
	}
	return nil
}

func renderLocalDocument(doc *html.Node, pageURL *url.URL, keepLinks bool, facts localPageFacts) (localPage, error) {
	roots := findLocalContentRoots(doc)
	if len(roots) == 0 {
		return localPage{}, abstract.ErrEmptyContent
	}
	// The page's links are collected before any chrome is pruned: the archive,
	// category and tag links a blog keeps in its sidebar are exactly the blocks
	// pruning removes, and they are the only way to reach those pages. A caller
	// that asked for the body alone skips the scan as well as the appendix.
	var pageLinks localLinkGroups
	if keepLinks {
		pageLinks = collectLocalLinks(doc, pageURL, localMaxScannedLinks)
	}
	// A page may keep its data in a table beside its article rather than inside
	// it, and choosing the article leaves the table out of the answer.
	extraTables := collectLocalTablesBesideTheBody(doc, roots, pageURL)

	var out strings.Builder
	for _, root := range roots {
		// Chrome is pruned only inside a container the page marked as its article.
		// The fallback is the whole body, where a listing page's own entries look
		// like navigation and pruning them would drop the answer.
		if root.Data != "body" && root.Data != "html" {
			pruneLocalChrome(root)
		}
		renderLocalNode(&out, root, pageURL)
	}
	appendLocalTables(&out, extraTables, pageURL)
	rendered := renderLocalMarkdown(out.String())
	if err := facts.checkAccess(pageURL, rendered); err != nil {
		return localPage{}, err
	}
	// The appendix is decided against the whole rendered body and joined before
	// the cap. Capping first let the appendix push the answer past the bound, and
	// a page over the bound then arrived with neither a truncation marker nor its
	// links kept inside the budget. It is kept whole: it is the only list of links
	// the page offers, so the cap spends its budget on the body and leaves room
	// for the appendix instead of cutting the appendix off an over-long page.
	appendix := ""
	if keepLinks {
		appendix = renderLocalLinkAppendix(pageLinks, rendered)
	}
	facts.page.Content = capLocalTextKeepingTail(rendered, appendix)
	if facts.page.Content == "" && facts.page.rawTarget == nil {
		return localPage{}, abstract.ErrEmptyContent
	}
	facts.page.Outline = localOutlineHeadings
	return facts.page, nil
}

// localTitleSeparators are what a page puts between its own name and the site's
// in <title>. They are the separators a sitemap plugin writes by default.
var localTitleSeparators = []string{" | ", " - ", " — ", " – ", " · ", " :: "}

// localDocumentTitle reads the page's <title> as the name of the document.
//
// A page writes "<page name> <separator> <site name>", so the site suffix is
// dropped: a document titled "AS47778 - sunoaki.net" is about AS47778 rather
// than about the site it lives on. The suffix is removed only when it names the
// page's own host, which keeps a title that merely holds a dash whole: "Export -
// Import policy" survives because "Import policy" is not a host name.
func localDocumentTitle(doc *html.Node, pageURL *url.URL) string {
	// Only the head names the page. An inline SVG carries a <title> of its own,
	// which labels the icon rather than the document: a page with no head, or a
	// fragment, would otherwise be called "Close icon" after its first button.
	var title string
	if head := findFirstLocalNode(doc, "head"); head != nil {
		title = collapseLocalSpace(localNodeText(findFirstLocalNode(head, "title")))
	}
	if title == "" {
		return ""
	}
	if pageURL == nil {
		return title
	}
	// The split is at the rightmost separator, so a page name that holds one
	// itself ("Export - Import - Example Blog") keeps it.
	host := strings.TrimPrefix(strings.ToLower(pageURL.Hostname()), "www.")
	splitAt, separator := -1, ""
	for _, candidate := range localTitleSeparators {
		if index := strings.LastIndex(title, candidate); index > splitAt {
			splitAt, separator = index, candidate
		}
	}
	if splitAt < 0 {
		return title
	}
	if !localHostMatchesSiteName(host, title[splitAt+len(separator):]) {
		return title
	}
	if name := strings.TrimSpace(title[:splitAt]); name != "" {
		return name
	}
	return title
}

// localHostMatchesSiteName reports whether a title suffix names the page's host.
// A site names itself in a title by its bare domain ("sunoaki.net"), by the
// domain followed by what it does ("sunoaki.net blog"), by the first label of a
// subdomain ("blog" for blog.example.com), or by the host as written.
//
// A suffix that merely begins with one of those words is not the site's name:
// "news roundup" on news.ycombinator.com, and "example roundup" on example.com,
// say what the page is about. Only an exact match, or the bare domain followed
// by more words, drops the suffix, because truncating a real title is worse than
// keeping a site name.
func localHostMatchesSiteName(host, site string) bool {
	normalized := strings.ToLower(strings.TrimSpace(site))
	if normalized == "" {
		return false
	}
	if host == normalized {
		return true
	}
	labels := strings.Split(host, ".")
	if len(labels) > 1 {
		bare := strings.Join(labels[len(labels)-2:], ".")
		if normalized == bare || strings.HasPrefix(normalized, bare+" ") {
			return true
		}
	}
	return normalized == labels[0]
}

// capLocalText bounds one page so a huge document cannot fill the caller's
// context.
//
// The bound is in runes rather than bytes: a page of Chinese is three bytes a
// character, so a byte cut kept only a third of the characters and, worse, cut
// inside a character, which the caller's JSON encoding then wrote as a
// replacement character. The marker names the page's whole length, so a reader
// knows the answer is a prefix rather than the document.
func capLocalText(text string) string {
	if utf8.RuneCountInString(text) <= localExtractMaxChars {
		return text
	}
	cut := 0
	count := 0
	for index := range text {
		if count == localExtractMaxChars {
			cut = index
			break
		}
		count++
	}
	if cut == 0 {
		return text
	}
	return strings.TrimRight(text[:cut], "\n") + "\n\n" + localTruncationMarker(utf8.RuneCountInString(text))
}

// capLocalTextKeepingTail bounds one page and keeps the appendix whole. The
// appendix is the only list of links the page offers, and it is written after the
// body: capping the joined text then cut it off the end of every page over the
// bound, so a long page answered with no links at all.
//
// The room for the appendix is reserved before the body is cut, and the marker
// still names the document's own length, as the plain cap does. The appendix is
// the extractor's own addition rather than the page's text, so it is not counted.
func capLocalTextKeepingTail(text, tail string) string {
	if tail == "" {
		return capLocalText(text)
	}
	joined := strings.TrimSpace(text) + "\n\n" + tail
	if utf8.RuneCountInString(joined) <= localExtractMaxChars {
		return joined
	}
	budget := localExtractMaxChars - utf8.RuneCountInString(tail)
	if budget < localExtractMaxChars/2 {
		// An appendix half the cap long is not an appendix. The body is capped
		// on its own and the appendix joins it, which is what the plain cap did:
		// the alternative is an answer that is a link list with no page above it.
		return capLocalText(joined)
	}
	cut := 0
	count := 0
	for index := range text {
		if count == budget {
			cut = index
			break
		}
		count++
	}
	if cut == 0 {
		return joined
	}
	body := strings.TrimRight(text[:cut], "\n")
	return body + "\n\n" + localTruncationMarker(utf8.RuneCountInString(text)) + "\n\n" + tail
}

// localTruncationMarker is the line a capped page ends with. It names the
// document's own length, which the cap cannot spend a whole line on without
// making the wrapper's number disagree with what it read.
func localTruncationMarker(total int) string {
	return "… (truncated: the page holds " + strconv.Itoa(total) + " characters)"
}
