package request

import (
	"strings"

	"golang.org/x/net/html"
)

// droppedElements carry navigation, scripting or chrome rather than the body the
// caller asked for, so they never reach the extracted text.
//
// header and footer are the page's own banner only when they sit outside an
// article: an article's header carries its title and byline, and dropping it
// left a listing page with no text at all.
var droppedElements = map[string]bool{
	"script":   true,
	"style":    true,
	"noscript": true,
	"nav":      true,
	"header":   true,
	"footer":   true,
	"aside":    true,
	"form":     true,
	"iframe":   true,
	"svg":      true,
	"template": true,
	"dialog":   true,
	"menu":     true,
	"button":   true,
}

// localChromeNameParts are the words a class or id uses to name a block that
// holds something other than the article. The list is Readability.js's negative
// class list, which readeck's go-readability carries as
// internal/re2go/class-weight.re; keeping the same words means a page that
// library drops is dropped here too.
//
// A part matches only between separators (-, _, space, or the ends of the
// token), so "ad" matches "ad-slot" and "sidebar-ad" but not "author" or "load".
//
// "com" is not a part. It was Readability's own shortening of "comment", which
// the list already carries, and as a token of its own it named only the top-level
// domain of a link rather than a block of the page.
var localChromeNameParts = []string{
	"ad", "banner", "combx", "comment", "contact", "footer", "gdpr",
	"masthead", "meta", "outbrain", "promo", "related", "share", "shoutbox",
	"sidebar", "skyscraper", "sponsor", "shopping", "tags", "widget",
	"nav", "menu", "breadcrumb", "pagination", "cookie", "consent", "newsletter",
	"subscribe", "popup", "modal", "toolbar", "skip", "search", "social",
	"copyright", "recommend",
}

// localChromeExactNames are names that must match the whole token. They are too
// short or too common to match as a part without hitting content: "hid" is
// inside "hidden" but also inside nothing useful, and "com" would match
// "comment" twice.
var localChromeExactNames = map[string]bool{
	"hid": true, "hidden": true, "d-none": true,
}

// localPositiveNameParts are the words that name an article body. Readability.js
// scores them +25 against the negative list's -25, which is what keeps a page
// that wraps its article in a div named "content" from being pruned.
var localPositiveNameParts = []string{
	"article", "body", "content", "entry", "hentry", "main", "page", "post",
	"text", "blog", "story",
}

// localChromeWeight scores a node's class and id the way Readability.js does:
// -25 for a negative name, +25 for a positive one, summed over both attributes.
//
// A token is read against the chrome list first and settles there: the two lists
// both contain short words, and a positive one that prefix-matched would cancel
// the chrome name it sits inside. "comment" used to score -25 from the chrome
// list and +25 from "com", so a comment section counted as the article body.
func localChromeWeight(node *html.Node) int {
	weight := 0
	for _, attr := range node.Attr {
		if attr.Key != "class" && attr.Key != "id" {
			continue
		}
		for _, token := range localNameTokens(attr.Val) {
			if localChromeExactNames[token] || localChromeTokenMatch(token) {
				weight -= 25
				continue
			}
			if localPositiveTokenMatch(token) {
				weight += 25
			}
		}
	}
	return weight
}

// localChromeTokenMatch reports whether a token names a chrome block. The parts
// are compared whole, so "ad" matches "ad-slot" and "sidebar-ad" but not
// "author" or "load".
func localChromeTokenMatch(token string) bool {
	for _, part := range localChromeNameParts {
		if token == part {
			return true
		}
	}
	return false
}

// localPositiveTokenMatch reports whether a token names an article body. The
// comparison is whole-token: Readability.js prefix-matches, which lets a part as
// short as "com" or "body" answer for a longer word and cancel a chrome name.
func localPositiveTokenMatch(token string) bool {
	for _, part := range localPositiveNameParts {
		if token == part {
			return true
		}
	}
	return false
}

// localNavNameParts name the navs that are part of the page's own structure: a
// table of contents, a pagination strip, a previous/next post link. Their text
// is the link list a reader needs to move around the document, so they are kept.
// Every other nav is the site menu and is dropped.
var localNavNameParts = []string{
	"toc", "contents", "tableofcontents", "pagination", "pager", "pagenav",
	"postnav",
}

// localNavKept reports whether a nav carries the page's structure rather than
// the site's menu. The name is read from class, id and aria-label, because the
// sites name it every way there is: id=TableOfContents, class=pagination, and
// aria-label="Contents". A name matches only as a whole token, so a menu named
// "stock-ticker" or "protocol-links" is not read as a table of contents.
func localNavKept(node *html.Node) bool {
	for _, attr := range node.Attr {
		if attr.Key != "class" && attr.Key != "id" && attr.Key != "aria-label" {
			continue
		}
		value := strings.ToLower(attr.Val)
		// "TableOfContents" and "page nav" are one name written without its
		// separators; the joined form is compared whole so "stock-ticker" cannot
		// match on the "toc" inside it.
		joined := strings.NewReplacer("-", "", "_", "", " ", "").Replace(value)
		for _, token := range localNameTokens(value) {
			for _, part := range localNavNameParts {
				if token == part {
					return true
				}
			}
		}
		for _, part := range localNavNameParts {
			if joined == part {
				return true
			}
		}
	}
	return false
}

// localInsideKeptNav reports whether a node sits within a nav the extractor
// keeps, which is the table of contents or the pagination strip itself.
func localInsideKeptNav(node *html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type == html.ElementNode && parent.Data == "nav" && !localDroppedElement(parent) {
			return true
		}
	}
	return false
}

// localAsideIsACallout reports whether an aside inside an article is a callout
// the reader is meant to read rather than a widget beside the post.
//
// Documentation sites put a note, a warning or a tip in an aside in the middle of
// the body, and dropping every aside inside an article took them out of the page:
// the sentence that introduced the note then pointed at nothing. The widget beside
// the post is told apart structurally, by three halves:
//
//   - the page must not name it chrome, so an aside whose class says "sidebar",
//     "related" or "promo" stays a widget whatever it holds;
//   - it must sit in the article's own flow rather than wrap its own article,
//     which is what a teaser card does;
//   - it must carry prose of its own, which a tag cloud or a share bar does not;
//   - and its prose must be the aside's own rather than a list of teasers, so a
//     "read also" strip of related posts, whose paragraphs are a link and a
//     heading each, stays a widget.
func localAsideIsACallout(node *html.Node) bool {
	if !localInsideArticle(node) || localChromeNamed(node) {
		return false
	}
	if localHoldsElement(node, "article") || localHoldsElement(node, "nav") {
		return false
	}
	if localAsideIsATeaserList(node) {
		return false
	}
	return localHoldsElement(node, "p") || localHoldsElement(node, "blockquote") ||
		localHoldsElement(node, "code") || localHoldsElement(node, "pre") ||
		localHoldsElement(node, "table")
}

// localAsideIsATeaserList reports whether near every leaf block of an aside is
// mostly a link, which is what a related-posts strip looks like: one anchor and
// one heading per teaser, and no sentence of its own. A callout's note is prose,
// so its paragraphs are not mostly links even when it holds one.
func localAsideIsATeaserList(node *html.Node) bool {
	blocks, linked := 0, 0
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		// The walk stops at a nested block the extractor would drop, by the plain
		// element test: asking localDroppedElement here would ask this function
		// about the aside again and recurse.
		if current != node && current.Type == html.ElementNode && droppedElements[current.Data] &&
			current.Data != "header" && current.Data != "footer" && current.Data != "aside" {
			return
		}
		if current.Type == html.ElementNode && localContentLeafElements[current.Data] &&
			localTeaserBlockElement(current.Data) {
			blocks++
			if localLinkDensity(current) >= localTeaserLinkDensity {
				linked++
			}
			return
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return blocks > 0 && linked*10 >= blocks*7
}

// localTeaserBlockElement reports whether an inline-ish leaf element is a block
// for the teaser count: a paragraph, a heading or a list item is, and a span or
// an anchor inside one is not.
func localTeaserBlockElement(name string) bool {
	switch name {
	case "p", "h1", "h2", "h3", "h4", "h5", "h6", "li", "dt", "dd", "blockquote":
		return true
	}
	return false
}

// localTeaserLinkDensity is the share of a block's text that must sit in links
// for the block to read as a teaser rather than as prose.
const localTeaserLinkDensity = 0.5

// localHoldsKeptNav reports whether a subtree contains a nav the extractor keeps.
func localHoldsKeptNav(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			if child.Data == "nav" && !localDroppedElement(child) {
				return true
			}
			if localHoldsKeptNav(child) {
				return true
			}
		}
	}
	return false
}

// localChromeNamed reports whether a node's class or id names a block that holds
// something other than the article. The name is read as whole words: the parts
// are compared to tokens, so "author" and "load" do not match "ad".
func localChromeNamed(node *html.Node) bool {
	return localChromeWeight(node) < 0
}

// pruneLocalChrome removes the blocks Readability.js removes in
// cleanConditionally: a container whose text is mostly links is a navigation
// list, and a container that names itself chrome without one positive name is
// chrome. A block holding most of the page is kept regardless, because a page
// may wrap its whole article in a div whose name says otherwise.
func pruneLocalChrome(root *html.Node) {
	total := localContentDensity(root)
	if total <= 0 {
		return
	}
	var drop []*html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode && localPrunableChrome(child, total) {
				drop = append(drop, child)
				continue
			}
			walk(child)
		}
	}
	walk(root)
	// The nodes are collected before any is detached: removing during the walk
	// would clear the sibling pointer the loop is about to read.
	for _, node := range drop {
		if node.Parent != nil {
			node.Parent.RemoveChild(node)
		}
	}
}

// localPrunableChrome reports whether a node is a chrome block to remove.
//
// Readability.js decides this while it already holds the article candidate, so a
// rule as broad as "mostly links" is safe there. Pruning the whole page instead
// hits a listing page, whose every entry is a title link with no prose around it,
// and every bare <a>. Three conditions keep those: the node must be a container,
// it must hold no heading (a listing entry has its title as one), and it must be
// small next to the page. What is left is navigation, breadcrumbs, a link footer
// and a sticky sub-nav, which is what a reader-facing extractor should drop.
func localPrunableChrome(node *html.Node, pageDensity int) bool {
	if !localChromeContainer(node) {
		return false
	}
	// A table of contents and a pagination strip are mostly links by nature, and
	// they are the page's structure rather than its chrome.
	if localInsideKeptNav(node) || localHoldsKeptNav(node) {
		return false
	}
	// The page's data lives in its tables: a table of releases or of prices is
	// named by the page as a widget and is still the content. A block inside a
	// code sample is part of the listing, not chrome.
	if localInsideDataTable(node) || localInsideCode(node) {
		return false
	}
	// A block that holds most of the page is the page: a wrapper named "widget"
	// around the whole article must not empty the answer.
	if localContentDensity(node)*10 >= pageDensity {
		return false
	}
	if localHoldsHeading(node) {
		return false
	}
	linkDensity := localLinkDensity(node)
	// A block the page names as chrome and that is mostly links is dropped.
	if localChromeWeight(node) < 0 && linkDensity > 0.5 {
		return true
	}
	// A card that links its whole self is a listing entry, not a navigation
	// strip: the anchor wraps the entry's blocks, so the block's whole text is
	// link text even though it reads as a sentence.
	if localWrapsACard(node) {
		return false
	}
	// A block that is almost nothing but links is a navigation strip even when
	// the page gave it no telling name: linux.org's secondary section links are
	// div.p-sectionLinks-inner, which scores zero against both word lists.
	return linkDensity > 0.85
}

// localWrapsACard reports whether a node's only element child is an anchor that
// holds a card. A listing entry that links its own thumbnail, title and summary
// renders that way, and pruning it would leave the page with its titles alone.
//
// A card carries more than one label, so the anchor must show a shape a menu
// label never has: a heading, a block that itself holds blocks, or at least two
// labels. A label is a child that shows a thumbnail or carries text of its own;
// an icon font, an inline svg or an empty span is decoration and counts for
// nothing, so the icon-plus-label menu entry stays a link strip.
//
// Residual: an anchor wrapping one block that wraps a text block
// (<a><div><div>Label</div></div></a>) still passes the block clause, because the
// two are structurally the same shape as a card whose whole body is one block.
func localWrapsACard(node *html.Node) bool {
	var anchor *html.Node
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if child.Data != "a" || anchor != nil {
			return false
		}
		anchor = child
	}
	if anchor == nil {
		return false
	}
	labels := 0
	for child := anchor.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if len(child.Data) == 2 && child.Data[0] == 'h' && child.Data[1] >= '1' && child.Data[1] <= '6' {
			return true
		}
		if localContentCandidate(child) && localHoldsBlock(child) {
			return true
		}
		if localShowsLabel(child) {
			labels++
		}
	}
	return labels >= 2
}

// localShowsLabel reports whether a child of a card's anchor shows a label: a
// thumbnail wherever it sits, or text the element itself carries. An icon has
// neither, so a menu entry of one icon and one word counts one label, not two.
func localShowsLabel(node *html.Node) bool {
	if node.Data == "img" || node.Data == "picture" {
		return true
	}
	return localHoldsElement(node, "img") || strings.TrimSpace(localNodeText(node)) != ""
}

// localHoldsBlock reports whether a node's own element children include a block
// rather than only phrasing content. <div>Label</div> holds none, and neither
// does a div wrapping a heading and a paragraph, since both are leaves. Only a
// div that wraps further block containers holds one.
func localHoldsBlock(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && !localContentLeafElements[child.Data] {
			return true
		}
	}
	return false
}

// localChromeContainer reports whether a node is a block that can hold a
// navigation list, a share bar or a comment section. An inline element is never
// one, so a bare <a> is not pruned for being all link text.
func localChromeContainer(node *html.Node) bool {
	switch node.Data {
	case "div", "section", "aside", "ul", "ol", "menu", "header", "footer",
		"form", "widget", "table":
		return true
	}
	return false
}

// localLinkDensity is the share of a block's text that sits inside links.
func localLinkDensity(node *html.Node) float64 {
	total, linked := localTextAndLinkDensity(node, false)
	if total == 0 {
		return 0
	}
	return float64(linked) / float64(total)
}

func localTextAndLinkDensity(node *html.Node, inLink bool) (int, int) {
	total, linked := 0, 0
	var walk func(*html.Node, bool)
	walk = func(current *html.Node, linkedNow bool) {
		if current.Type == html.ElementNode && localDroppedElement(current) {
			return
		}
		if localNodeHidden(current) {
			return
		}
		link := linkedNow || current.Data == "a"
		if current.Type == html.TextNode {
			length := localRuneLength(current.Data)
			total += length
			if link {
				linked += length
			}
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child, link)
		}
	}
	walk(node, inLink)
	return total, linked
}

// localInsideDataTable reports whether a node sits within a table that holds data
// rather than layout.
func localInsideDataTable(node *html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type == html.ElementNode && parent.Data == "table" {
			return true
		}
	}
	return false
}

// localInsideCode reports whether a node sits within a code sample, which is
// three levels up at most: a fenced listing nests a div or two.
func localInsideCode(node *html.Node) bool {
	depth := 0
	for parent := node.Parent; parent != nil && depth < 3; parent = parent.Parent {
		if parent.Type == html.ElementNode && (parent.Data == "code" || parent.Data == "pre") {
			return true
		}
		depth++
	}
	return false
}

// localInsideArticle reports whether a node sits within an <article>. A listing
// page puts each entry's title and date in that entry's header, so the element
// is content there rather than the site banner.
func localInsideArticle(node *html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type == html.ElementNode && parent.Data == "article" {
			return true
		}
	}
	return false
}

// localVisuallyHiddenNames are the class and id names a page uses to hide text
// from sight while keeping it for readers of the markup. Every one of them is a
// library convention rather than a site's own choice: VitePress and Bootstrap
// write visually-hidden, Tailwind writes sr-only, WordPress writes
// screen-reader-text, and Drupal writes element-invisible.
var localVisuallyHiddenNames = []string{
	"visuallyhidden", "sronly", "screenreadertext", "assistivetext",
	"elementinvisible",
}

// localVisuallyHiddenSuffix is the one suffix a convention carries as a name of
// its own. Bootstrap publishes its skip link as visually-hidden-focusable, the
// class that shows the hidden text once it takes focus. Sites do name their own
// helpers after a convention, with sr-only-note or visually-hidden-caption, and
// a label under such a class is ordinary text, so only these two forms match.
const localVisuallyHiddenSuffix = "focusable"

// localVisuallyHiddenNamed reports whether a node's class or id is one of the
// conventions that hides text. A field is compared whole after its separators
// are removed, so visually-hidden and visuallyhidden read the same. The part
// before a colon names a state or a breakpoint rather than the class, so
// md:sr-only is read as sr-only. Tailwind writes focus:not-sr-only beside
// sr-only rather than instead of it: not-sr-only names the shown state, so the
// paired sr-only is what matches here.
func localVisuallyHiddenNamed(node *html.Node) bool {
	for _, attr := range node.Attr {
		if attr.Key != "class" && attr.Key != "id" {
			continue
		}
		for _, field := range strings.Fields(strings.ToLower(attr.Val)) {
			if index := strings.LastIndex(field, ":"); index >= 0 {
				field = field[index+1:]
			}
			joined := strings.NewReplacer("-", "", "_", "").Replace(field)
			for _, name := range localVisuallyHiddenNames {
				if joined == name || joined == name+localVisuallyHiddenSuffix {
					return true
				}
			}
		}
	}
	return false
}

// localSkipLink reports whether a node is the accessibility skip link a page
// ships ahead of its banner: an anchor that is kept out of sight until it takes
// focus and whose href is a bare fragment. Reading it as content put "Skip to
// content" ahead of sunoaki.net's page title.
//
// Both halves are required. The naming alone covers the icon-only control whose
// accessible name is its only label, and the fragment alone covers every
// contents entry; only a hidden anchor whose href is a bare fragment is the skip
// link. A contents list is the page's own structure and is exempt: a page may
// ship its entries hidden behind an off-canvas toggle, and its entries are what
// a reader uses to move around the document.
func localSkipLink(node *html.Node) bool {
	if node.Data != "a" || !localVisuallyHiddenNamed(node) {
		return false
	}
	href := strings.TrimSpace(localAttrValue(node, "href"))
	if !strings.HasPrefix(href, "#") || len(href) == 1 {
		return false
	}
	return !localInsideKeptNav(node)
}

// localNodeHidden reports whether a page keeps this subtree out of sight. A page
// ships its own text for readers who cannot see the rendered result: a browser
// upgrade notice, a login dialog and a cookie bar all sit in the markup with
// display:none until a script shows them. Reading them as content puts a
// warning about the visitor's browser into an answer about the page.
func localNodeHidden(node *html.Node) bool {
	if node.Type != html.ElementNode {
		return false
	}
	if localSkipLink(node) {
		return true
	}
	for _, attr := range node.Attr {
		switch attr.Key {
		case "hidden":
			return true
		case "aria-hidden":
			if strings.EqualFold(strings.TrimSpace(attr.Val), "true") {
				return true
			}
		case "style":
			// A style attribute holds declarations, so the value is compared with
			// its spaces and case removed rather than matched as written.
			normalized := strings.ToLower(strings.NewReplacer(" ", "", "\t", "", "\n", "").Replace(attr.Val))
			// visibility:hidden reads the same way to a visitor as display:none:
			// the subtree keeps its space on the page but nothing in it is shown.
			if strings.Contains(normalized, "display:none") || strings.Contains(normalized, "visibility:hidden") {
				return true
			}
		}
	}
	return false
}

// localContentLeafElements are the elements that hold a phrase rather than a
// block, so they never compete for the page's container. A span, a link or a
// paragraph is part of a container, not one.
var localContentLeafElements = map[string]bool{
	"span": true, "a": true, "em": true, "strong": true, "b": true, "i": true,
	"small": true, "code": true, "img": true, "br": true, "hr": true, "label": true,
	"input": true, "select": true, "textarea": true, "option": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"p": true, "li": true, "dt": true, "dd": true, "pre": true, "table": true,
	"thead": true, "tbody": true, "tfoot": true, "tr": true, "td": true, "th": true,
}

// localHoldsHeading reports whether a node holds a heading of its own that says
// something. A heading is what a listing entry is: its title. Navigation, a
// share bar and a comment list have none — a page may ship an empty heading in a
// nav wrapper for its own layout, and that must not save the nav from being
// pruned.
func localHoldsHeading(node *html.Node) bool {
	if node.Type == html.ElementNode && len(node.Data) == 2 && node.Data[0] == 'h' &&
		node.Data[1] >= '1' && node.Data[1] <= '6' {
		return len(strings.TrimSpace(localNodeText(node))) >= localHeadingMinChars
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if localHoldsHeading(child) {
			return true
		}
	}
	return false
}
