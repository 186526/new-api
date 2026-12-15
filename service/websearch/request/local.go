package request

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/websearch_setting"

	"github.com/andybalholm/brotli"
	"golang.org/x/net/html"
)

const (
	localFetchTimeout    = 20 * time.Second
	localExtractMaxChars = 400_000
	// localExtractMinChars is the floor a chosen container must hold. It keeps a
	// headline or a teaser from being taken for the page.
	localExtractMinChars = 120
	// localExtractMinStandalone is the size at which a container is answered on
	// its own even under the quarter share test. It still has to hold 24% of the
	// body: one card of an index, a trailing note, a licence block and a comments
	// section all clear it on size alone, and each of them would otherwise stand
	// for the page.
	localExtractMinStandalone = 400
	// localExtractMinStandaloneShare is the share of the body, in percent, that a
	// container at or above localExtractMinStandalone must still hold. A fifth
	// let through the 20%-24% window, where a five-card index or a post beside a
	// comments section answered with that one block; the recorded jxnews page
	// holds its article at 24.7% of the body, so the floor sits just under it and
	// the CJK fixture clears it by 0.36 of a point.
	localExtractMinStandaloneShare = 24
	// localExtractMinPageShare divides the page's text to give the share a
	// container must hold. A container that carries less is a block of the page
	// rather than the page, and the whole body is rendered instead.
	localExtractMinPageShare = 4
	// localHeadingMinChars is the least text a heading must hold to count as one.
	// A page ships empty headings in nav wrappers for its own layout.
	localHeadingMinChars = 2
)

// localBrowserUserAgent is the desktop Chrome string the fetch sends by default.
// A crawler user agent is refused outright by some sites (163.com answers 403 to
// any agent naming a tool and 200 to a browser), while a plain browser string
// asks for the same page a reader would get.
const localBrowserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36"

// localRequestHeaders are the headers a browser sends ahead of the body. The
// Accept list prefers HTML because the extractor parses it, and the encoding
// list is what the fetch decodes itself in readLocalBody.
var localRequestHeaders = [][2]string{
	{"Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,text/plain;q=0.8,*/*;q=0.7"},
	{"Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8"},
	{"Accept-Encoding", "gzip, deflate, br"},
	{"Upgrade-Insecure-Requests", "1"},
}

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

// localNameTokens splits a class or id into the tokens a name check reads. An
// attribute value holds several classes separated by spaces, and a class itself
// uses - and _ between words.
func localNameTokens(value string) []string {
	var tokens []string
	for _, field := range strings.Fields(strings.ToLower(value)) {
		for _, token := range strings.FieldsFunc(field, func(r rune) bool {
			return r == '-' || r == '_'
		}) {
			if token != "" {
				tokens = append(tokens, token)
			}
		}
	}
	return tokens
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

// localFootnoteReference reports whether an anchor is a footnote reference,
// which is a fragment link written inside a raised run: the page's own
// "jump to the note" marker, <sup><a href="#fn1">1</a></sup>. Every other
// fragment link stays on the page the reader already has, so it is written as
// text; this one is the only address the marker has, and dropping it left the
// number glued to the word it follows.
//
// A raised anchor is not enough on its own: a page raises a "back to top" link
// and writes its chemical subscripts the same way, and keeping those wrote
// <sup>[top](#top)</sup> where the reader wants a word. The marker itself has to
// look like one, either in its own text (a digit, or a bracketed marker) or in
// the fragment it points at (a note, a reference, a citation).
//
// A footnote marker is raised, never lowered, so a lowered run is not one: a
// page writes a chemical formula's subscript that way, and its target is the
// page's own element rather than a note.
func localFootnoteReference(node *html.Node, href string) bool {
	if !strings.HasPrefix(href, "#") || len(href) < 2 {
		return false
	}
	if !localFootnoteMarkerText(node) && !localFootnoteTarget(href) {
		return false
	}
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type == html.ElementNode && parent.Data == "sup" {
			return true
		}
	}
	// A page may also write the reference the other way round, with the
	// superscript inside the anchor.
	return findFirstLocalNode(node, "sup") != nil
}

// localFootnoteMarkerText reports whether an anchor's own label is the marker a
// footnote carries: a number, or a number in brackets or parentheses.
func localFootnoteMarkerText(node *html.Node) bool {
	marker := strings.TrimSpace(localNodeText(node))
	marker = strings.Trim(marker, "[]()")
	if marker == "" {
		return false
	}
	for _, r := range marker {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// localFootnoteTarget reports whether a fragment names the note a reference
// points at. A page that numbers its notes writes #fn1 or #cite_note-1, and the
// names are the ones a citation tool emits.
func localFootnoteTarget(href string) bool {
	fragment := strings.ToLower(strings.TrimPrefix(href, "#"))
	for _, name := range []string{"note", "ref", "fn", "cite", "footnote"} {
		if strings.Contains(fragment, name) {
			return true
		}
	}
	return false
}

// localMathContainerClasses are the class tokens the renderers publish on the
// element that wraps a formula: KaTeX wraps the sample in katex, around it for a
// block in katex-display, and MediaWiki wraps the MathML and its image fallback
// in mwe-math-element.
//
// The token is matched whole rather than as a fragment. Only the outer element
// of a sample carries a source: KaTeX's html half is named katex-html and is the
// glyph-by-glyph copy a browser paints, and a page that names a demo grid
// katex-examples holds no formula at all, so a class merely containing a
// renderer's name is not a formula.
//
// MathJax is not named here. A MathJax 2 frame holds painted glyphs and no
// source, and its source is the math/tex script beside it, which
// localFormulaSource reads on its own; MathJax 3's container is matched by tag.
var localMathContainerClasses = []string{"katex", "katex-display", "mwe-math-element"}

// localMathContainer reports whether an element wraps a formula a page math
// renderer produced, so its annotation is read instead of its per-glyph markup.
func localMathContainer(node *html.Node) bool {
	if node.Type != html.ElementNode {
		return false
	}
	switch node.Data {
	case "math", "mjx-container":
		return true
	}
	for _, field := range strings.Fields(strings.ToLower(localAttrValue(node, "class"))) {
		for _, name := range localMathContainerClasses {
			if field == name {
				return true
			}
		}
	}
	return false
}

// localFormulaSource reads the TeX a rendered formula was built from and whether
// the page marked it as display math. The second answer is false when the element
// holds no formula at all.
//
// The TeX is the only readable half of a rendered formula: the MathML beside it
// spells the sample out element by element, and the annotation repeats the
// source, so reading the subtree as text wrote the formula twice, in pieces.
func localFormulaSource(node *html.Node) (source string, display bool, ok bool) {
	if node.Type != html.ElementNode {
		return "", false, false
	}
	// A hidden formula contributes nothing, the same as any other hidden subtree.
	// The check sits here because both callers ask for a formula before they ask
	// whether the node is hidden, and a renderer hides its own machinery: KaTeX
	// hides the html half from assistive tech, and MathJax 2 keeps its
	// [MathJax] placeholder in a hidden preview span beside the real source.
	if localNodeHidden(node) {
		return "", false, false
	}
	if node.Data == "script" {
		// MathJax 2 keeps the source of a formula in a script the browser never
		// runs: type="math/tex", with "; mode=display" for a block. The script
		// element rule deletes every other script.
		kind := strings.ToLower(strings.TrimSpace(localAttrValue(node, "type")))
		if !strings.HasPrefix(kind, "math/tex") {
			return "", false, false
		}
		return normalizeLocalTex(localTextContent(node)), strings.Contains(kind, "mode=display"), true
	}
	if !localMathContainer(node) {
		return "", false, false
	}
	display = localMathDisplay(node)
	if annotation := localTexAnnotation(node); annotation != "" {
		return normalizeLocalTex(annotation), display, true
	}
	// MediaWiki's own parser keeps the source beside the rendered formula rather
	// than inside it: the math element carries the original wikitext in a
	// data-mw JSON attribute as body.extsrc, and no annotation or alttext at all.
	if source := localDataMWTex(node); source != "" {
		return normalizeLocalTex(source), display, true
	}
	if math := findFirstLocalNode(node, "math"); math != nil {
		if alt := strings.TrimSpace(localAttrValue(math, "alttext")); alt != "" {
			return normalizeLocalTex(alt), display, true
		}
	}
	// A formula built only of presentation markup carries no TeX source, so the
	// text its markup spells out is all there is. The annotations are skipped:
	// they are the same formula again in another notation.
	//
	// A container that spells out no text holds no formula this reader can use.
	// MediaWiki writes an image fallback in place of the MathML when a page's math
	// rendering is set to images, when a proxy strips the MathML, or on an old
	// revision, and the image's alt carries the source. Answering here would
	// consume the wrapper and lose both, so the wrapper is left to the ordinary
	// walk, whose image rule writes the fallback with its alt.
	fallback := localMathFallbackText(node)
	if collapseLocalSpace(fallback) == "" {
		return "", false, false
	}
	return fallback, display, true
}

// localMathDisplay reports whether a formula is display math rather than part of
// a sentence. KaTeX puts a display sample inside a katex-display wrapper, MathML
// says display="block" on the math element, and MathJax 3 says display="true" on
// its container or writes the wrapper's class as display.
func localMathDisplay(node *html.Node) bool {
	switch strings.ToLower(strings.TrimSpace(localAttrValue(node, "display"))) {
	case "block", "true":
		return true
	}
	// KaTeX marks a display sample with a wrapper of its own rather than an
	// attribute, and the wrapper is an ancestor of the mathml half.
	for current := node; current != nil; current = current.Parent {
		if current.Type != html.ElementNode {
			break
		}
		if strings.Contains(strings.ToLower(localAttrValue(current, "class")), "katex-display") {
			return true
		}
	}
	return false
}

// localDataMWTex reads the TeX MediaWiki keeps beside a rendered formula. Its
// parser writes the source into the data-mw JSON attribute of the math element as
// body.extsrc, and writes neither an annotation nor an alttext, so a Wikipedia
// page would otherwise answer with its presentation markup.
//
// The value is read from the JSON rather than searched as text: the attribute also
// carries templates and parameters whose strings are not the formula.
func localDataMWTex(node *html.Node) string {
	raw := localAttrValue(node, "data-mw")
	if raw == "" {
		// The parser writes the attribute on the math element, and a wrapper may
		// hold it instead. A container without a math child carries neither, and
		// asking the absent child for its attribute is what panicked the fetch.
		if math := findFirstLocalNode(node, "math"); math != nil {
			raw = localAttrValue(math, "data-mw")
		}
	}
	if raw == "" {
		return ""
	}
	var payload struct {
		Body struct {
			ExtSrc string `json:"extsrc"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Body.ExtSrc)
}

// localTexAnnotation returns the TeX source a MathML formula carries. The
// convention is an annotation whose encoding names TeX; Wikipedia, KaTeX and
// MathJax all write application/x-tex.
func localTexAnnotation(node *html.Node) string {
	var found string
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if found != "" || current.Type != html.ElementNode {
			return
		}
		if current.Data == "annotation" &&
			strings.Contains(strings.ToLower(localAttrValue(current, "encoding")), "tex") {
			found = strings.TrimSpace(localTextContent(current))
			return
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return found
}

// localMathFallbackText reads a formula that carries no TeX source as the text
// its presentation markup spells out, skipping the annotations that repeat the
// formula in another notation.
func localMathFallbackText(node *html.Node) string {
	var out strings.Builder
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.ElementNode {
			switch current.Data {
			case "annotation", "annotation-xml":
				return
			}
		}
		if localNodeHidden(current) {
			return
		}
		if current.Type == html.TextNode {
			out.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return out.String()
}

// localTextContent joins the text nodes directly inside an element. An
// annotation holds its TeX as text and nothing else, and whitespace inside it is
// part of the source, so it is not folded.
func localTextContent(node *html.Node) string {
	var out strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			out.WriteString(child.Data)
		}
	}
	return out.String()
}

// normalizeLocalTex drops the wrapper a page adds around its TeX source. A page
// that renders through MediaWiki writes {\displaystyle ...} around every sample,
// which is display layout rather than part of the formula.
func normalizeLocalTex(tex string) string {
	tex = strings.TrimSpace(tex)
	for {
		if !strings.HasPrefix(tex, "{\\displaystyle ") || !strings.HasSuffix(tex, "}") {
			return tex
		}
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(tex, "{\\displaystyle "), "}"))
		if !localBracesBalanced(inner) {
			return tex
		}
		tex = inner
	}
}

// localBracesBalanced reports whether a TeX source opens and closes the same
// number of groups, which is what makes removing its outer group safe.
func localBracesBalanced(tex string) bool {
	depth := 0
	for _, r := range tex {
		switch r {
		case '{':
			depth++
		case '}':
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0
}

// writeLocalFormula writes a formula as the TeX it was rendered from. Inline math
// stays in the sentence and display math becomes a block of its own. The markdown
// is always one line, so a formula inside a heading, a link label or a table cell
// writes the same shape as one in a paragraph.
func writeLocalFormula(out *strings.Builder, source string, display bool) {
	if display {
		ensureLocalBlankLine(out)
		out.WriteString(localFormulaMarkdown(source, display))
		ensureLocalBlankLine(out)
		return
	}
	out.WriteString(localFormulaMarkdown(source, display))
}

// localFormulaMarkdown is the single-line form of a formula. A source holding a
// dollar sign or a line break cannot sit inside a math delimiter — it would end
// the span early or break the line — so it is written as inline code, which keeps
// every character and stays on one line.
func localFormulaMarkdown(source string, display bool) string {
	source = collapseLocalSpace(source)
	if source == "" {
		return ""
	}
	if strings.ContainsAny(source, "$`") {
		return localCodeSpan(source)
	}
	if display {
		return "$$" + source + "$$"
	}
	return "$" + source + "$"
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

// localCodeLineWrapper reports whether an element is one line of a code sample
// whose line break is carried by the wrapper rather than by a br.
//
// Shiki and GitHub's highlighter write a span class="line" per line, and some
// highlighters copy that name onto a div or use the older "line-content". The
// name decides, because no other element of a sample is a line on its own.
func localCodeLineWrapper(node *html.Node) bool {
	if node.Type != html.ElementNode || !localInsideCodeSample(node) {
		return false
	}
	for _, field := range strings.Fields(strings.ToLower(localAttrValue(node, "class"))) {
		switch field {
		case "line", "line-content", "code-line":
			return true
		}
	}
	return false
}

// localLineNumberCells are the class fragments a highlighter writes on the
// column that holds a code sample's line numbers: Prism's line-numbers plugin
// writes line-numbers-rows, Pygments writes linenos around a linenodiv, and a
// page that builds the column by hand writes line-number.
var localLineNumberCells = []string{"line-numbers-rows", "line-number", "linenodiv", "linenos"}

// localLineNumberCell reports whether an element is the line-number column of a
// code sample rather than part of the sample. A reader copies the code, not its
// gutter, and the numbers reached the fenced block as a run of digits.
//
// The rule reads the element's own class or data-line-number attribute, which is
// the convention every highlighter follows, so no page is named here. Two halves
// must agree: the element must name itself a gutter, and it must hold no letters
// — a column of digits, or the empty span Prism writes per row. The second half
// is what keeps a sample's own wrapper from being taken for its gutter, since a
// wrapper named line-numbers holds the code too.
//
// Shiki names neither: it writes the number as the row's data-line attribute and
// nothing in the text, so the rule does not see it and does not need to. The line
// itself is separated by the line-wrapper rule (localCodeLineWrapper), which is
// why the data-line shape answers the code without its numbers. A test pins both
// rules: the four attributed shapes go red when this rule is disabled, and the
// data-line case is written minified, the way Shiki writes it, so it goes red when
// the wrapper rule is disabled.
func localLineNumberCell(node *html.Node) bool {
	if node.Type != html.ElementNode {
		return false
	}
	_, hasLineNumber := localAttrValuePresent(node, "data-line-number")
	if !hasLineNumber && !localLineNumberNamed(node) {
		return false
	}
	if !localNearCodeSample(node) {
		return false
	}
	if hasLineNumber {
		return true
	}
	return !localHoldsLetter(node)
}

// localNearCodeSample reports whether a numbered element is a code sample's
// gutter. Two layouts carry one: the sample's own markup holds the numbers, which
// is where Shiki, Prism and GitHub put their row numbers, or the sample's table
// puts the code in a cell beside them, which is what Pygments writes.
//
// Only those relations are asked. Asking every ancestor whether its subtree held a
// sample read a whole table once per cell, so a page that named a large table's
// every cell a gutter held the extractor for minutes; the walk here stops at the
// row and reads one neighbouring cell.
func localNearCodeSample(node *html.Node) bool {
	for current := node; current != nil; current = current.Parent {
		if current.Type != html.ElementNode {
			continue
		}
		switch current.Data {
		case "pre", "code":
			return true
		case "td", "th":
			return localRowHoldsCodeSample(current)
		}
		if localSiblingIsCodeSample(current) {
			return true
		}
	}
	return false
}

// localSiblingIsCodeSample reports whether the element beside a node is a code
// sample, which is how a highlighter without a table lays its gutter out.
func localSiblingIsCodeSample(node *html.Node) bool {
	for sibling := node.PrevSibling; sibling != nil; sibling = sibling.PrevSibling {
		if sibling.Type != html.ElementNode {
			continue
		}
		if sibling.Data == "pre" || sibling.Data == "code" {
			return true
		}
		break
	}
	for sibling := node.NextSibling; sibling != nil; sibling = sibling.NextSibling {
		if sibling.Type != html.ElementNode {
			continue
		}
		if sibling.Data == "pre" || sibling.Data == "code" {
			return true
		}
		break
	}
	return false
}

// localRowHoldsCodeSample reports whether the cell beside a numbered cell holds a
// code sample. The gutter and the code are neighbours in one row, so only the
// adjacent cells are read rather than the whole row or the table around it.
func localRowHoldsCodeSample(cell *html.Node) bool {
	for sibling := cell.PrevSibling; sibling != nil; sibling = sibling.PrevSibling {
		if sibling.Type != html.ElementNode {
			continue
		}
		if localHoldsCodeSample(sibling) {
			return true
		}
		break
	}
	for sibling := cell.NextSibling; sibling != nil; sibling = sibling.NextSibling {
		if sibling.Type != html.ElementNode {
			continue
		}
		if localHoldsCodeSample(sibling) {
			return true
		}
		break
	}
	return false
}

// localHoldsCodeSample reports whether a subtree contains a pre or a code element.
func localHoldsCodeSample(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if child.Data == "pre" || child.Data == "code" || localHoldsCodeSample(child) {
			return true
		}
	}
	return false
}

// localLineNumberNamed reports whether an element's class names a line-number
// column. A highlighter may prefix the name with its own, so a suffix counts.
func localLineNumberNamed(node *html.Node) bool {
	class := strings.ToLower(localAttrValue(node, "class"))
	if class == "" {
		return false
	}
	for _, field := range strings.Fields(class) {
		for _, name := range localLineNumberCells {
			if field == name || strings.HasSuffix(field, "-"+name) {
				return true
			}
		}
	}
	return false
}

// localHoldsLetter reports whether a subtree's text holds a letter, which is what
// tells a gutter of digits from a block of code.
func localHoldsLetter(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			for _, r := range child.Data {
				if unicode.IsLetter(r) {
					return true
				}
			}
			continue
		}
		if child.Type == html.ElementNode && localHoldsLetter(child) {
			return true
		}
	}
	return false
}

// localInsideCodeSample reports whether a node sits within a pre or a code
// element, which is where a numbered row is a line number.
func localInsideCodeSample(node *html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type != html.ElementNode {
			continue
		}
		if parent.Data == "pre" || parent.Data == "code" {
			return true
		}
	}
	return false
}

// localAttrValuePresent reports an attribute the page wrote, even with an empty
// value, which is how a row carries data-line-number.
func localAttrValuePresent(node *html.Node, key string) (string, bool) {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val, true
		}
	}
	return "", false
}

// localDroppedElement reports whether a node is chrome rather than body text.
// A header or footer inside an article is the article's own, so it is kept: the
// page-level one is the banner that localInsideArticle rejects. A nav is kept
// only when it names the page's own table of contents or pagination.
func localDroppedElement(node *html.Node) bool {
	if !droppedElements[node.Data] {
		return false
	}
	if node.Data == "header" || node.Data == "footer" {
		return !localInsideArticle(node)
	}
	if node.Data == "nav" {
		return !localNavKept(node)
	}
	// A table of contents is usually wrapped in an aside of its own, and it is
	// the page's structure rather than site chrome, so the wrapper stays. An
	// aside that wraps an article is the page's own layout too: kernel.org puts
	// its whole front page in <aside id="featured">, and dropping the wrapper
	// took the article with it. An aside already inside an article is not the
	// page's layout: a related-posts widget holds article snippets in one, and
	// rendering it appends the teasers to the post body.
	if node.Data == "aside" && (localHoldsKeptNav(node) ||
		((localHoldsElement(node, "article") || localHoldsElement(node, "main")) && !localInsideArticle(node)) ||
		localAsideIsACallout(node)) {
		return false
	}
	return true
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

var whitespaceRun = regexp.MustCompile(`[ \t\f\v]+`)

var blankLineRun = regexp.MustCompile(`\n{3,}`)

// localFetchStatusError reports a target that answered with a non-2xx status.
// It is a typed value so the relay layer can answer with that status instead of
// folding a bad URL and an unreachable host into the same gateway error.
type localFetchStatusError struct {
	URL        string
	StatusCode int
}

func (e localFetchStatusError) Error() string {
	return fmt.Sprintf("websearch: fetch %s answered %d", e.URL, e.StatusCode)
}

// FetchAnswerStatus reports the status a fetched target answered with, which a
// caller relays to its own client so a missing page is not reported as a gateway
// fault. It reports false for every other failure, including a host that could
// not be reached.
func FetchAnswerStatus(err error) (int, bool) {
	var answered localFetchStatusError
	if errors.As(err, &answered) {
		return answered.StatusCode, true
	}
	return 0, false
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

// localRequester reads a page in-process. It serves fetches only: it has no
// upstream to ask for a search, so Search refuses instead of faking one.
//
// It caches nothing of its own: a locally fetched page goes through the same
// cache and concurrency merge as every other provider's answer, which lives in
// Forward, keyed on the request this requester builds in Fetch.
type localRequester struct {
	// client overrides the SSRF-protected client, which a test needs because the
	// package-level one is built at startup and is nil before InitHttpClient.
	client *http.Client
}

func init() {
	Register(localRequester{})
}

func (localRequester) Name() string { return websearch_setting.ProviderLocal }

// Native reports nothing: a local fetch answers no client document itself, the
// local parser lifts the body out of what this requester extracted.
func (localRequester) Native() []abstract.Contract { return nil }

// Search refuses because the in-process fetcher has no search half.
func (localRequester) Search(context.Context, abstract.ChannelContext, Query) (Upstream, error) {
	return Upstream{}, notSent(abstract.ErrUnsupportedChannel)
}

// Fetch reads the target itself and returns the extracted text as its body, so
// the local parser can hand it to the caller as a Page.Content.
//
// The page goes through the same cache and concurrency merge as an upstream
// answer, and the cache stores the whole page: the range a caller asks for is
// sliced out of the entry after it is read, so turning to the next part of a
// page never reads the source again. The key is the extraction mode rather than
// the URL alone, because the same document read under another limit, another
// user agent or without its link appendix is another answer.
func (r localRequester) Fetch(ctx context.Context, channel abstract.ChannelContext, query Query) (Upstream, error) {
	mode := localFetchMode{
		limit:     websearch_setting.Get().LocalFetchMaxBytes,
		userAgent: localUserAgent(),
		keepLinks: query.WantsLinks(),
	}
	target := localFetchTarget(query.URL)
	key := CacheKeyFor(websearch_setting.ProviderLocal, mode.cacheKey(target))
	entry, cached, err := forwardCached(ctx, forwardSubject("", target), key, CacheTTL(false, channel.Settings.WebSearchFetchCacheTTLSeconds), func(ctx context.Context) (forwardEntry, error) {
		page, err := r.extractMode(ctx, target, mode)
		if err != nil {
			return forwardEntry{}, err
		}
		// The title is stored beside the body, so a cache hit answers with the
		// title the page was read with instead of losing it.
		return forwardEntry{
			StatusCode:  http.StatusOK,
			ContentType: "text/markdown; charset=utf-8",
			Body:        []byte(page.Content),
			Title:       page.Title,
		}, nil
	})
	if err != nil {
		return Upstream{}, err
	}
	if query.Offset <= 0 && query.MaxChars <= 0 {
		// The whole page is the answer, so it is handed over as the cache holds it:
		// converting it to a string and back would copy a page this call does not
		// slice, which is every caller that predates paging.
		return Upstream{
			Family:     websearch_setting.ProviderLocal,
			StatusCode: entry.StatusCode,
			Body:       entry.Body,
			Title:      entry.Title,
			Cached:     cached,
		}, nil
	}
	sliced := pagedPage(localPage{Title: entry.Title, Content: string(entry.Body)}, query.Offset, query.MaxChars)
	return Upstream{
		Family:     websearch_setting.ProviderLocal,
		StatusCode: entry.StatusCode,
		Body:       []byte(sliced.Content),
		Title:      sliced.Title,
		Cached:     cached,
	}, nil
}

// localFetchMode is everything one local fetch's answer depends on beyond the
// address it reads: the read limit, the user agent the request names itself
// with, and whether the page keeps its link appendix.
//
// It is also the cache key. A page read under a different user agent is a
// different document — a site that refuses the browser default answers the
// operator's agent with its own page — and the appendix is joined into the body
// before the cache write, so it cannot be dropped afterwards.
type localFetchMode struct {
	limit     int
	userAgent string
	keepLinks bool
}

func (mode localFetchMode) cacheKey(target string) string {
	return fmt.Sprintf("%d\x00%s\x00%t\x00%s", mode.limit, mode.userAgent, mode.keepLinks, target)
}

// localFetchTarget is the address a fetch reads and caches. A bare #fragment is
// dropped because it names a place inside the same document: two anchors of one
// page are one page, and reading them separately asked the source for the same
// bytes twice and stored them under two keys.
//
// The address is also what the request itself sends, since the extractor writes
// the URL it parsed, so the key names the bytes that were asked for.
func localFetchTarget(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return strings.TrimSpace(raw)
	}
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String()
}

// FetchPageText reads one page for a caller that is not a fetch contract, which
// today is the search path filling result snippets. It goes through Fetch rather
// than extract so the page shares the fetch cache: a snippet request and a later
// client fetch of the same page read one entry.
func FetchPageText(ctx context.Context, channel abstract.ChannelContext, target string) (string, error) {
	upstream, err := localRequester{}.Fetch(ctx, channel, Query{
		Contract: abstract.ContractMoonshotFetch,
		URL:      target,
	})
	if err != nil {
		return "", err
	}
	return string(upstream.Body), nil
}

func (r localRequester) httpClient() *http.Client {
	if r.client != nil {
		return r.client
	}
	// The target is arbitrary, client-supplied input, so the dialer must refuse
	// loopback and private addresses; without this a fetch would reach whatever
	// this server can.
	if client := service.GetSSRFProtectedHTTPClient(); client != nil {
		return client
	}
	return &http.Client{Timeout: localFetchTimeout}
}

// extract reads one page under the caller's read limit and keeps the page's link
// appendix, which is what every caller that predates paging receives. It is the
// entry the eval corpus and the transport tests replay, and it resolves the user
// agent from the settings for the moment it runs.
func (r localRequester) extract(ctx context.Context, target string, limit int64) (localPage, error) {
	return r.extractMode(ctx, target, localFetchMode{
		limit: int(limit), userAgent: localUserAgent(), keepLinks: true,
	})
}

// extractMode reads one page under an explicit fetch mode. The mode is what the
// cache key names, so the page stored is the page that mode asked for.
func (r localRequester) extractMode(ctx context.Context, target string, mode localFetchMode) (localPage, error) {
	parsed, err := url.Parse(strings.TrimSpace(target))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return localPage{}, notSent(fmt.Errorf("websearch: invalid fetch url: %q", target))
	}

	callCtx, cancel := context.WithTimeout(ctx, localFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return localPage{}, notSent(err)
	}
	for _, header := range localRequestHeaders {
		req.Header.Set(header[0], header[1])
	}
	// The agent is mode.userAgent rather than a fresh read of the settings, so the
	// page that is stored is the page this mode's key names.
	req.Header.Set("User-Agent", mode.userAgent)

	resp, err := r.httpClient().Do(req)
	if err != nil {
		return localPage{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// The status is carried as a typed value rather than folded into the
		// message: a caller tells "this page does not exist" from "this host
		// cannot be reached" only by the status, and both used to read as one
		// gateway error.
		return localPage{}, localFetchStatusError{URL: parsed.String(), StatusCode: resp.StatusCode}
	}

	body, err := readLocalBody(resp, int64(mode.limit))
	if err != nil {
		return localPage{}, err
	}

	// A redirect moves the document somewhere else, and its own relative links,
	// images and title suffix are relative to where it ended up rather than to
	// what was asked for. The client follows redirects and records the address it
	// finished at, which is the page's own.
	finalURL := parsed
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL
	}
	contentType := resp.Header.Get("Content-Type")
	switch localMediaKindOf(common.MediaTypeOf(contentType)) {
	case localMediaHTML:
		return extractLocalDocument(localTrimCappedBody(decodeLocalHTML(body, contentType), len(body), int64(mode.limit)), finalURL, mode.keepLinks)
	case localMediaText:
		text := capLocalText(string(localTrimCappedBody(decodeLocalText(body, contentType), len(body), int64(mode.limit))))
		if strings.TrimSpace(text) == "" {
			return localPage{}, abstract.ErrEmptyContent
		}
		return localPage{Content: text}, nil
	default:
		return localPage{}, fmt.Errorf("%w: %s", abstract.ErrUnsupportedContentType, common.MediaTypeOf(contentType))
	}
}

// localMediaKind is how the extractor reads a body: as markup to parse, or as
// the document's own text.
type localMediaKind int

const (
	// localMediaUnknown is a body the extractor cannot read, such as an image or a
	// PDF.
	localMediaUnknown localMediaKind = iota
	localMediaHTML
	localMediaText
)

// localTextMediaTypes are the media types whose body is the document's text. A
// document served as JSON, XML, a feed, a CSV export or a YAML file is the page
// itself, and answering that the type is unsupported told a reader the URL had no
// readable content when the whole document was there.
var localTextMediaTypes = map[string]bool{
	"text/plain": true, "text/markdown": true, "text/x-markdown": true,
	"application/json": true, "text/json": true,
	"application/xml": true, "text/xml": true,
	"application/rss+xml": true, "application/atom+xml": true,
	"application/x-yaml": true, "application/yaml": true,
	"text/yaml": true, "text/x-yaml": true,
	"text/csv": true, "text/tab-separated-values": true,
}

// localMediaKindOf reports how a body of the media type is read. An empty type is
// HTML: a page that names none is served by a server that left the header to Go's
// sniffing, and every such page is markup.
func localMediaKindOf(mediaType string) localMediaKind {
	switch {
	case mediaType == "text/html" || mediaType == "application/xhtml+xml" || mediaType == "":
		return localMediaHTML
	case localTextMediaTypes[mediaType]:
		return localMediaText
	// The same documents served under a +json, +xml or +yaml suffix are read the
	// same way; the suffix is the type's own statement that it is a structured
	// document rather than an image or an archive. An API description served as
	// application/openapi+yaml is the document a reader asked for.
	case strings.HasSuffix(mediaType, "+json"), strings.HasSuffix(mediaType, "+xml"),
		strings.HasSuffix(mediaType, "+yaml"), strings.HasSuffix(mediaType, "+yml"):
		return localMediaText
	}
	return localMediaUnknown
}

// localPage is one page the in-process fetcher read: its body rendered as
// markdown, and the document title the body no longer carries.
type localPage struct {
	Title   string
	Content string
}

// localUserAgent is the agent the fetch names itself with. An operator value
// replaces the browser default, which is the only way to reach a site that
// refuses this one.
func localUserAgent() string {
	if agent := strings.TrimSpace(websearch_setting.Get().LocalFetchUserAgent); agent != "" {
		return agent
	}
	return localBrowserUserAgent
}

// readLocalBody reads the response body up to limit bytes after undoing the
// Content-Encoding the fetch asked for. Go's transport only decompresses a
// response it negotiated itself, so a request that sets Accept-Encoding gets the
// compressed bytes. The limit is applied after decompression: capping the
// compressed size would stop a large page far short of its text.
//
// Decompression is bounded at both ends. The decoded limit is the page ceiling the
// caller asked for, and the wire ceiling stops a compressed body from being pulled
// in without end: a deflate stream of empty blocks expands to nothing while it
// consumes bytes, so the decoded limit alone does not bound what the decoder
// reads. The decoders are closed on every path, since a flate window is live
// memory until then.
func readLocalBody(resp *http.Response, limit int64) ([]byte, error) {
	body, closers, err := localContentBody(resp, limit)
	if err != nil {
		return nil, err
	}
	defer localCloseDecoders(closers)
	// The limit is a byte count, so a body cut there can hold the first half of a
	// multi-byte character. The cut is repaired by the caller once the charset is
	// known: trimming here ran before the decode and shortened a body in another
	// encoding, where the same bytes are a whole character.
	return io.ReadAll(io.LimitReader(body, limit))
}

// localMaxEncodingLayers is the most Content-Encoding layers one response may
// name. A browser sends the body folded at most twice, and every layer is another
// full decode pass over the page: a response naming the same encoding a hundred
// times would otherwise make the fetch do that work a hundred times over.
const localMaxEncodingLayers = 4

// localMaxWireBytes is the ceiling on the compressed bytes read from the network
// for a page of limit decoded bytes. A page of text compresses well, so the ceiling
// only stops a body whose decoder consumes input without producing output.
func localMaxWireBytes(limit int64) int64 {
	if limit <= 0 {
		return 1 << 20
	}
	return 4*limit + 1<<20
}

// localContentEncodings splits a Content-Encoding value into its layers, in the
// order the server applied them. An absent or empty value names no encoding.
func localContentEncodings(header string) []string {
	var encodings []string
	for _, field := range strings.Split(header, ",") {
		if field = strings.TrimSpace(field); field != "" {
			encodings = append(encodings, field)
		}
	}
	return encodings
}

// localOpenDecoder opens one Content-Encoding layer. It is a variable so a test
// can watch the chain release the layers it opened, which a real decoder does not
// report.
var localOpenDecoder = localDecompress

// localContentBody wraps the response body with one decoder per Content-Encoding
// layer. The body's own reader is capped at the wire ceiling first, so the cap
// applies to what any decoder pulls through it. On failure the layers opened so
// far are released before the error is returned.
func localContentBody(resp *http.Response, limit int64) (io.Reader, []io.ReadCloser, error) {
	encodings := localContentEncodings(resp.Header.Get("Content-Encoding"))
	if len(encodings) > localMaxEncodingLayers {
		return nil, nil, fmt.Errorf("websearch: decode body: %d content encodings, at most %d are read",
			len(encodings), localMaxEncodingLayers)
	}
	body := io.Reader(io.LimitReader(resp.Body, localMaxWireBytes(limit)))
	closers := make([]io.ReadCloser, 0, len(encodings))
	// A response may name several encodings, each applied in turn; they are
	// undone from the last one backwards.
	for index := len(encodings) - 1; index >= 0; index-- {
		decoded, err := localOpenDecoder(encodings[index], body)
		if err != nil {
			localCloseDecoders(closers)
			return nil, nil, fmt.Errorf("websearch: decode %s body: %w", encodings[index], err)
		}
		closers = append(closers, decoded)
		body = decoded
	}
	return body, closers, nil
}

// localCloseDecoders releases the decoders of a body, outermost first, which is
// the reverse of the order they were wrapped in: the last layer opened reads
// through the layers opened before it, so it is the first to go. A closed flate
// reader drops its window and dictionary instead of keeping them until the next
// collection.
func localCloseDecoders(closers []io.ReadCloser) {
	for index := len(closers) - 1; index >= 0; index-- {
		_ = closers[index].Close()
	}
}

// localTrimCappedBody repairs the cut on a decoded body. Only a body the limit
// actually stopped is cut: a shorter one was read whole and is left alone, which
// is why the trim runs after the decode rather than before it — the last bytes of
// a GBK body are a whole character, and trimming the raw bytes shortened a body
// that was not cut at all.
//
// Two cuts are repaired, because the caller reaches here after the body was
// decoded. A UTF-8 body still holds the bytes the limit stopped on, so the partial
// rune is dropped. A body in another encoding holds a replacement character where
// its last, incomplete unit was: the decoder substitutes rather than reports, so
// an odd-length UTF-16 body and a GBK body cut between "测"'s two bytes both
// decoded to "a" plus U+FFFD before this ran. That character is the decoder's
// answer to the cut rather than the page's text, so it is dropped too.
func localTrimCappedBody(decoded []byte, read int, limit int64) []byte {
	if int64(read) < limit {
		return decoded
	}
	return localTrimDecodedTail(localTrimPartialRune(decoded))
}

// localTrimPartialRune drops a byte sequence the byte limit cut in half. It runs
// on a body already decoded to UTF-8, so the incomplete tail is a character the
// limit split rather than one the page wrote.
func localTrimPartialRune(body []byte) []byte {
	for cut := 1; cut <= utf8.UTFMax && cut <= len(body); cut++ {
		tail := body[len(body)-cut:]
		if utf8.RuneStart(tail[0]) {
			if utf8.FullRune(tail) {
				return body
			}
			return body[:len(body)-cut]
		}
	}
	return body
}

// localReplacementRune is U+FFFD in UTF-8, which is what a charset decoder writes
// for a unit it cannot decode.
var localReplacementRune = []byte("\uFFFD")

// localTrimDecodedTail drops a trailing replacement character, the decoder's
// answer to a unit the limit cut. Only the tail is removed: one inside the text is
// the page's own.
func localTrimDecodedTail(decoded []byte) []byte {
	return bytes.TrimSuffix(decoded, localReplacementRune)
}

// localUnsupportedEncodingError reports a Content-Encoding the fetch has no
// decoder for. The bytes are left undecoded rather than handed on: a compressed
// body parsed as markup is binary in the answer, and the page's own text is not
// in it. It is classed as a body the fetcher cannot read, which is what a caller
// already answers for an image or an archive.
type localUnsupportedEncodingError struct {
	Encoding string
}

func (e localUnsupportedEncodingError) Error() string {
	return fmt.Sprintf("websearch: unsupported content type: the body is %q encoded and cannot be read", e.Encoding)
}

func (e localUnsupportedEncodingError) Unwrap() error { return abstract.ErrUnsupportedContentType }

// localDecompress wraps a reader with the decoder of one Content-Encoding. The
// caller closes what it gets back. An encoding the fetch asked for is decoded; one
// it did not ask for is reported, since nothing else can read those bytes.
func localDecompress(encoding string, body io.Reader) (io.ReadCloser, error) {
	switch name := strings.ToLower(strings.TrimSpace(encoding)); name {
	case "", "identity":
		return io.NopCloser(body), nil
	case "gzip", "x-gzip":
		return gzip.NewReader(body)
	case "deflate":
		// The header calls the encoding deflate, which the standard says is zlib
		// and which many servers still send as a raw stream. The two-byte zlib
		// header has to check out for the first reading; otherwise the bytes are
		// taken as raw deflate.
		buffered := bufio.NewReader(body)
		head, _ := buffered.Peek(2)
		if len(head) == 2 && head[0]&0x0f == 8 && (int(head[0])<<8|int(head[1]))%31 == 0 {
			return zlib.NewReader(buffered)
		}
		return flate.NewReader(buffered), nil
	case "br":
		// A brotli reader holds no resource to release, so its close is a no-op.
		return localBrotliReader{brotli.NewReader(body)}, nil
	default:
		return nil, localUnsupportedEncodingError{Encoding: name}
	}
}

// localBrotliReader gives the brotli reader the close every decoder in the chain
// offers, so the chain is closed the same way whichever encodings it holds.
type localBrotliReader struct {
	*brotli.Reader
}

func (localBrotliReader) Close() error { return nil }

// extractLocalHTML turns a page into markdown, keeping the page's link
// appendix, which is what every caller of the in-process fetcher received before
// the appendix became optional.
func extractLocalHTML(body []byte, pageURL *url.URL) (localPage, error) {
	return extractLocalDocument(body, pageURL, true)
}

// extractLocalDocument turns a page into markdown. The extractor is deliberately
// small: it drops the elements that never hold an article body, picks the
// densest container the page marks as one, removes the named chrome blocks
// inside it, and renders the text of what remains.
//
// keepLinks decides whether the page's link appendix is written. A caller that
// asked for the body alone skips collecting the links as well as writing them,
// because a scan of every anchor is work whose result is then discarded.
func extractLocalDocument(body []byte, pageURL *url.URL, keepLinks bool) (localPage, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return localPage{}, fmt.Errorf("websearch: parse html: %w", err)
	}

	// The title is read from the document, before any subtree is chosen or
	// pruned: <title> sits in <head>, which is never part of the body.
	title := localDocumentTitle(doc, pageURL)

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
	// The page's own shape is read from the parsed tree before any chrome is
	// pruned, which is what the shape describes: a `<form>` is chrome the extractor
	// drops, and the credential field it holds exists only in the markup. The score
	// is handed the rendering before the link appendix is written, because the
	// appendix writes `## Links` and `## Site navigation` of its own and a rule that
	// counts headings over the finished page counts the appendix.
	shape := readLocalDocumentShape(doc)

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
	// A challenge or a login wall answers 200 and puts the real page behind a
	// script this extractor never runs, so what it renders is the gate's own
	// caption. The guard sits in this function because it is the one step both
	// the fetch and a replay of the stages meet, so the two cannot disagree
	// about the same bytes.
	if reason, blocked := localSoftBlock(localPageFacts{
		page:      localPage{Title: title, Content: rendered},
		markup:    body,
		structure: shape,
	}); blocked {
		return localPage{}, localSoftBlockError{URL: localBaseURL(pageURL), Reason: reason}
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
	content := capLocalTextKeepingTail(rendered, appendix)
	if content == "" {
		return localPage{}, abstract.ErrEmptyContent
	}
	return localPage{Title: title, Content: content}, nil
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

// localContentLinksHref reports whether the rendered body already links this
// address. The match runs to the closing parenthesis so a body link to ".../ab"
// does not stand in for the sidebar's ".../a".
func localContentLinksHref(content, href string) bool {
	return strings.Contains(content, "]("+href+")")
}

// localMaxAppendedLinks bounds the appendix. A page's full link set is a site
// map; the first forty in document order are the entries a reader is looking for.
const localMaxAppendedLinks = 40

// localMaxAppendedTables bounds how many tables the extractor writes beside the
// article. A repository page carries one listing; the cap keeps a page that
// spreads its data over a dozen layouts from filling the answer with grids.
const localMaxAppendedTables = 3

// localMaxAppendedTableRows bounds the rows one table may add, header included.
// It is sized to a repository's root listing, which is the table this rule
// exists for: the roots of rust-lang/rust, kubernetes/kubernetes and torvalds/linux
// carry 38, 36 and 42 rows, so a smaller ceiling would show a truncation marker at
// the top of the very page a reader most wants. Sixty-four leaves room for a
// sixty-three-entry listing, and a blog's comment grid is data too: nothing
// structural separates it from a listing, so the row budget below is what keeps a
// long grid from deciding the answer's size.
const localMaxAppendedTableRows = 64

// localMaxAppendedTableBudget bounds the rows every appended table adds together.
// Three tables at the per-table ceiling would otherwise add more than a typical
// article, and the ceiling is a property of the answer rather than of one table: a
// page whose side data is longer than this is summarised rather than answered in
// full. It is the per-table ceiling rounded up to a little over two whole tables.
const localMaxAppendedTableBudget = 160

// localTableMinRows is the row count at which a table is data rather than a
// block of the page's layout. One row is a badge strip or a single-cell spacer
// grid, which localIsLayoutTable already rejects for its own reasons; two rows
// are a spec table or a one-entry release list, which is content. The header row
// counts, because a grid is what its rows make together.
const localTableMinRows = 2

// localMaxScannedLinks bounds collection. The scan stops once it has this many
// candidates, which leaves room for the forty the appendix keeps after the links
// the body already carries are removed.
const localMaxScannedLinks = 300

// localSkippedLinkPrefixes never point at a page: a fragment stays on this one,
// and the other two open a client rather than a document.
var localSkippedLinkPrefixes = []string{"#", "javascript:", "mailto:", "tel:"}

// localCollectedLink is one link of the appendix.
type localCollectedLink struct {
	Text string
	Href string
}

// localLinkGroups are the page's links split by where they sit: the ones outside
// the page's chrome, which are the links the page itself offers, and the ones
// inside it, which are the site's menu, sidebar and footer. The split is what
// lets the appendix show the two apart instead of one flat list.
type localLinkGroups struct {
	Page   []localCollectedLink
	Chrome []localCollectedLink
}

// collectLocalLinks gathers the page's links, one per absolute address, in the
// two groups described by localLinkGroups. The text is the anchor's own text; a
// card whose only label is an image takes the image's alt.
//
// The links outside the page's chrome are collected first, and the ones inside
// it only with what is left of the budget. Document order alone spends the whole
// allowance on the header: github.com/sunoaki/vpp links its site navigation 85
// times ahead of the repository's file table, so the appendix of a repository
// page listed Copilot, Actions and Enterprises and not one file.
//
// The chrome answer is carried down the walk rather than asked of every anchor.
// Asking localInsideDropped per anchor made collection superlinear: it walks the
// ancestors and an <aside> ancestor scans its whole subtree, so a page with a
// few thousand archived links beside its article cost O(anchors × subtree) and
// two passes of it. Asking it once per element, and only while the answer is
// still no, is what keeps the walk linear.
func collectLocalLinks(doc *html.Node, base *url.URL, limit int) localLinkGroups {
	bodyLinks := make([]localCollectedLink, 0, limit)
	chromeLinks := make([]localCollectedLink, 0, limit)
	bodySeen := make(map[string]bool, limit)
	chromeSeen := make(map[string]bool, limit)
	var walk func(*html.Node, bool)
	walk = func(node *html.Node, inChrome bool) {
		if node.Type == html.ElementNode && localNodeHidden(node) {
			return
		}
		if node.Type == html.ElementNode && node.Data == "a" {
			// An anchor is never chrome itself, so it takes its container's answer.
			// Each bucket stops at the budget: nothing past it can be appended.
			if inChrome {
				if len(chromeLinks) < limit {
					chromeLinks = appendLocalLink(chromeLinks, chromeSeen, node, base)
				}
			} else if len(bodyLinks) < limit {
				bodyLinks = appendLocalLink(bodyLinks, bodySeen, node, base)
			}
			// An anchor holds no anchor, and its own text is already read.
			return
		}
		if !inChrome && node.Type == html.ElementNode && localDroppedElement(node) {
			inChrome = true
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child, inChrome)
		}
	}
	walk(doc, false)

	// The two buckets are merged with the dedupe the two passes used to share, so
	// an address the body already carries is not collected a second time as a
	// chrome link. Each bucket keeps its own order and its own budget: the groups
	// are what the appendix shows apart, so the chrome's share must not thin the
	// page's links. The appendix applies its total budget when it renders them.
	seen := make(map[string]bool, 2*limit)
	return localLinkGroups{
		Page:   mergeLocalLinks(bodyLinks, seen, limit),
		Chrome: mergeLocalLinks(chromeLinks, seen, limit),
	}
}

// mergeLocalLinks appends the addresses of one bucket that no earlier bucket
// carries, up to the budget.
func mergeLocalLinks(collected []localCollectedLink, seen map[string]bool, limit int) []localCollectedLink {
	links := make([]localCollectedLink, 0, len(collected))
	for _, link := range collected {
		if len(links) >= limit {
			break
		}
		if seen[link.Href] {
			continue
		}
		seen[link.Href] = true
		links = append(links, link)
	}
	return links
}

// appendLocalLink records one anchor as an appendix entry. An address the
// appendix never carries — a fragment, a script call, a mail address, an anchor
// with no label at all — adds nothing.
func appendLocalLink(links []localCollectedLink, seen map[string]bool, node *html.Node, base *url.URL) []localCollectedLink {
	href := strings.TrimSpace(localAttrValue(node, "href"))
	if href == "" || localLinkSkipped(href) {
		return links
	}
	text := strings.TrimSpace(localNodeText(node))
	if text == "" {
		text = localImageAlt(node)
	}
	resolved := resolveLocalHref(href, base)
	if text == "" || resolved == "" || seen[resolved] {
		return links
	}
	seen[resolved] = true
	return append(links, localCollectedLink{Text: text, Href: resolved})
}

func localLinkSkipped(href string) bool {
	lowered := strings.ToLower(href)
	for _, prefix := range localSkippedLinkPrefixes {
		if strings.HasPrefix(lowered, prefix) {
			return true
		}
	}
	return false
}

// localImageSource reports whether an image's src is a usable address. A lazy
// loader parks an inline placeholder there and keeps the real address in
// srcset or data-lazy-src, so the inline source is no address at all.
func localImageSource(src string) bool {
	return src != "" && !strings.HasPrefix(strings.ToLower(src), "data:")
}

// localImageAddress resolves the address an image actually loads from.
//
// A lazy loader leaves src empty, or parks an inline placeholder there, and
// keeps the real address in the attribute its own script named: data-src,
// data-lazy-src, data-original, data-actualsrc, or the first entry of srcset.
// Reading src alone turned those images into nothing, and a page of them into a
// page with no pictures.
//
// An address with no scheme is resolved against the page; a data: URI is a
// placeholder wherever it sits and names no file.
func localImageAddress(node *html.Node, base *url.URL) string {
	for _, key := range localImageAddressKeys {
		raw := strings.TrimSpace(localAttrValue(node, key))
		if localImageSource(raw) {
			return resolveLocalHref(raw, base)
		}
	}
	if candidate := localSrcsetAddress(localAttrValue(node, "srcset")); candidate != "" {
		return resolveLocalHref(candidate, base)
	}
	return ""
}

// localImageAddressKeys are the attributes a lazy loader writes the real address
// into, in the order their loaders are common. src goes first: a page that wrote
// it holds the address a browser shows before any script runs.
var localImageAddressKeys = []string{
	"src", "data-src", "data-lazy-src", "data-original", "data-actualsrc",
}

// localSrcsetAddress picks the address a srcset offers. The list is
// "url descriptor, url descriptor"; the first entry is the smallest candidate,
// and the address is all that is taken from it.
func localSrcsetAddress(srcset string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(srcset), ",")
	fields := strings.Fields(first)
	if len(fields) == 0 {
		return ""
	}
	if !localImageSource(fields[0]) {
		return ""
	}
	return fields[0]
}

// localImageAlt is the label of an anchor that holds an image and no text.
func localImageAlt(node *html.Node) string {
	image := findFirstLocalNode(node, "img")
	if image == nil {
		return ""
	}
	return collapseLocalSpace(strings.TrimSpace(localAttrValue(image, "alt")))
}

// localNavigationHeading names the group the site's own links sit under. The
// appendix's first group has no heading of its own: it continues the section
// `## Links` opened, so the page's links read as the page's and the navigation
// reads as something else.
const localNavigationHeading = "### Site navigation"

// renderLocalLinkAppendix writes the links the body does not already carry, the
// page's own links first and the site's navigation under a heading of its own. A
// page whose body links everything it has needs no appendix, and so does a page
// with no links.
//
// The split is what collectLocalLinks already knows: a blog index put its
// categories, tag cloud, archive years and footer credits in one flat list with
// the links to its posts, and a reader could not tell which entries were the
// page.
func renderLocalLinkAppendix(groups localLinkGroups, content string) string {
	page, navigation := missingLocalLinks(groups, content)
	if len(page) == 0 && len(navigation) == 0 {
		return ""
	}
	// The appendix is one budget, spent on the page's own links first: a site
	// map's chrome must not crowd out the entries the page itself offers, which
	// is the same rule collection already applies to the two buckets.
	budget := localMaxAppendedLinks
	shownPage := page
	if len(shownPage) > budget {
		shownPage = shownPage[:budget]
	}
	budget -= len(shownPage)
	shownNavigation := navigation
	if len(shownNavigation) > budget {
		shownNavigation = shownNavigation[:budget]
	}
	// Every entry the budget left out is counted, whichever group it is in. A
	// truncated navigation group that lost its whole section reports its loss
	// beside the page's own, because the appendix is one list and a marker that
	// counts only part of what is missing reads as a complete one.
	droppedPage := len(page) - len(shownPage)
	droppedNavigation := len(navigation) - len(shownNavigation)

	var out strings.Builder
	if len(shownPage) > 0 {
		pageMarker := droppedPage
		if len(shownNavigation) == 0 {
			pageMarker += droppedNavigation
			droppedNavigation = 0
		}
		out.WriteString("## Links\n\n")
		writeLocalLinkBullets(&out, shownPage, pageMarker)
	}
	if len(shownNavigation) > 0 {
		// A page whose own links are all already in the body has no first group.
		// Writing `## Links` and then nothing under it would open a section the
		// reader looks to for entries, so the navigation heading takes its place.
		if len(shownPage) > 0 {
			out.WriteString("\n" + localNavigationHeading + "\n\n")
		} else {
			out.WriteString("## Site navigation\n\n")
		}
		writeLocalLinkBullets(&out, shownNavigation, droppedNavigation)
	}
	return strings.TrimRight(out.String(), "\n")
}

// missingLocalLinks keeps the links the rendered body does not already carry,
// split by the group each belongs to. A label two links share is told apart by
// the address each one goes to, so a reader sees that the category 随笔 and the
// post 随笔 are two targets rather than a duplicate. The labels are counted
// across every collected link, not only the appended ones: the post 随笔 is
// rendered in the body as a heading, and the category 随笔 below it would read
// as the same entry written twice.
func missingLocalLinks(groups localLinkGroups, content string) (page, navigation []localCollectedLink) {
	// The count is taken before the body's own links are removed, because those
	// are the ones a label in the appendix may still be mistaken for.
	counted := make(map[string]int, len(groups.Page)+len(groups.Chrome))
	for _, link := range groups.Page {
		counted[link.Text]++
	}
	for _, link := range groups.Chrome {
		counted[link.Text]++
	}

	// The target each shared label carries is resolved across both groups, since
	// two links of one label may sit in different ones.
	all := append(append([]localCollectedLink{}, groups.Page...), groups.Chrome...)
	targets := localLinkTargets(all, counted)

	missing := func(links []localCollectedLink, offset int) []localCollectedLink {
		var kept []localCollectedLink
		for index, link := range links {
			if localContentLinksHref(content, link.Href) {
				continue
			}
			if target := targets[offset+index]; counted[link.Text] > 1 {
				link.Text = link.Text + " (" + escapeLocalLinkLabel(target) + ")"
			}
			kept = append(kept, link)
		}
		return kept
	}
	return missing(groups.Page, 0), missing(groups.Chrome, len(groups.Page))
}

// writeLocalLinkBullets writes one group of the appendix. truncated counts the
// entries its budget left out, so a summarised list never reads as a whole one.
func writeLocalLinkBullets(out *strings.Builder, links []localCollectedLink, truncated int) {
	for _, link := range links {
		out.WriteString("- [" + link.Text + "](" + link.Href + ")\n")
	}
	if truncated > 0 {
		out.WriteString(fmt.Sprintf("- … %d more links\n", truncated))
	}
}

// localLinkTargets names the target each link leads to, for the ones that share a
// label with another link. Two links whose targets still read the same once the
// query and the fragment are dropped carry the whole address instead, because a
// pagination strip's `Next?page=1` and `Next?page=2` are two pages of the
// listing and would otherwise both read as "/list".
func localLinkTargets(links []localCollectedLink, counted map[string]int) []string {
	targets := make([]string, len(links))
	groups := make(map[string][]int, len(links))
	for index, link := range links {
		targets[index] = localLinkLabelTarget(link.Href)
		if counted[link.Text] > 1 {
			groups[targets[index]] = append(groups[targets[index]], index)
		}
	}
	for _, indexes := range groups {
		if len(indexes) < 2 {
			continue
		}
		for _, index := range indexes {
			targets[index] = links[index].Href
		}
	}
	return targets
}

// localLinkLabelEscaper keeps a label the appendix writes from ending the link
// text early. A bracket closes it, and the extension refuses the text when the
// parens it holds are unbalanced, so those are escaped too. The backslash goes
// first, so a path that already holds one is not read as the start of an escape.
var localLinkLabelEscaper = strings.NewReplacer(
	`\`, `\\`,
	"[", `\[`,
	"]", `\]`,
	"(", `\(`,
	")", `\)`,
)

// escapeLocalLinkLabel writes text that sits inside the brackets of a markdown
// link, where an unescaped bracket or paren ends the label.
func escapeLocalLinkLabel(text string) string {
	return localLinkLabelEscaper.Replace(text)
}

// localLinkLabelTarget names the target an address leads to, which is what tells
// two links of the same label apart: a category and a post both called 随笔 read
// as "/categories/随笔/" and "/post/essays/".
//
// The path is written as the site names it rather than as the address encodes
// it, so a Chinese category reads in Chinese. url.Parse decodes the path already,
// and decoding it a second time would turn a path's literal %25 into %. The query
// and the fragment are left out: the two entries differ by the page they open,
// and a fragment is not a page. An address with no path is the site's front page,
// which the host names.
func localLinkLabelTarget(href string) string {
	parsed, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return href
	}
	path := parsed.Path
	if path == "" || path == "/" {
		return parsed.Host
	}
	return path
}

// collectLocalTablesBesideTheBody gathers the data tables the chosen container
// leaves out, in document order.
//
// A repository landing page keeps two things a reader wants: the README inside
// its <article>, and the listing of the files in a table beside it. Picking the
// article by density is what makes the README win over the repository chrome,
// and it also threw the table away — a fetch of github.com/sunoaki/vpp answered
// with the README and no file listing at all.
//
// The rule is structural, so it reads no class name and no host: a table whose
// subtree is not inside the chosen container, that holds a real grid rather than
// a page layout, and that is not page chrome, is data the page carries
// separately from the body. The link appendix is no substitute for it: a table
// row is a name, a message and a date, not a link.
func collectLocalTablesBesideTheBody(doc *html.Node, roots []*html.Node, base *url.URL) []*html.Node {
	var tables []*html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if len(tables) >= localMaxAppendedTables {
			return
		}
		if node.Type == html.ElementNode && localNodeHidden(node) {
			return
		}
		if node.Type == html.ElementNode && node.Data == "table" && localKeepsTableBesideTheBody(node, roots, base) {
			tables = append(tables, node)
			// A table inside a table is the layout of the outer one.
			return
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return tables
}

// localKeepsTableBesideTheBody reports whether a table holds data every chosen
// container leaves out. A table inside any one of them is that container's own
// data and is written by its walk; collecting it again would write it twice.
func localKeepsTableBesideTheBody(table *html.Node, roots []*html.Node, base *url.URL) bool {
	for _, root := range roots {
		if localInsideNode(table, root) {
			return false
		}
	}
	// A table the extractor drops is chrome: it sits in a nav or a footer, or the
	// page named the block around it as one.
	if localInsideDropped(table) || localInsideChromeNamed(table, roots) {
		return false
	}
	if localIsLayoutTable(table) {
		return false
	}
	return len(localTableRows(table, base)) >= localTableMinRows
}

// localInsideNode reports whether a node is the given node or sits within it.
func localInsideNode(node, ancestor *html.Node) bool {
	for current := node; current != nil; current = current.Parent {
		if current == ancestor {
			return true
		}
	}
	return false
}

// localInsideChromeNamed reports whether a node sits within a block its class or
// id names as chrome. The named-chrome rule prunes inside the article, and a
// table beside it is held to the same reading: a grid inside a block named
// "sidebar" is the page's sidebar, not its data.
//
// The page's own wrapper is not that block. A wrapper holding both the article
// and the table describes where the two sit, so a page whose layout is named
// "nav-layout" keeps its listing.
func localInsideChromeNamed(node *html.Node, roots []*html.Node) bool {
	for current := node.Parent; current != nil; current = current.Parent {
		if current.Type != html.ElementNode || current.Data == "body" || current.Data == "html" {
			return false
		}
		for _, root := range roots {
			if localInsideNode(root, current) {
				return false
			}
		}
		if localChromeNamed(current) {
			return true
		}
	}
	return false
}

// appendLocalTables writes the tables kept beside the body. They go after the
// body because the article is what the reader came for, and each one keeps its
// own markdown grid.
//
// Two ceilings apply: one table keeps at most localMaxAppendedTableRows rows, and
// all of them together at most localMaxAppendedTableBudget. Either ceiling that
// bites writes how many rows it left out, so a summarised grid never reads as a
// complete one.
func appendLocalTables(out *strings.Builder, tables []*html.Node, base *url.URL) {
	budget := localMaxAppendedTableBudget
	for _, table := range tables {
		if budget <= 0 {
			return
		}
		// Collection already applied localTableMinRows, so every table here is data.
		rows := localTableRows(table, base)
		room := localMaxAppendedTableRows
		if budget < room {
			room = budget
		}
		truncated := 0
		if len(rows) > room {
			truncated = len(rows) - room
			rows = rows[:room]
		}
		budget -= len(rows)
		ensureLocalBlankLine(out)
		writeLocalTableRows(out, rows)
		if truncated > 0 {
			out.WriteString(fmt.Sprintf("| … %d more rows |\n", truncated))
		}
		ensureLocalBlankLine(out)
	}
}

// findLocalContentRoots picks the containers that hold the page's text. A page
// marks several: www.debian.org has six <article> elements, all of them one-line
// news headings, so taking the first one returns a headline instead of the page
// and taking the densest one returns the one entry that grew a paragraph. Every
// article that carries an article's worth of text is answered, in document
// order, and the chrome inside each is pruned as it would be for one.
//
// An <article> that holds a large share of the page wins over the densest
// container. github.com puts the repository chrome in <main> and the README in
// <article class="markdown-body">; the chrome is denser, so density alone picked
// it and the answer held "Latest commit" instead of the README.
//
// The body is what a page whose containers all come up short falls back to, so
// it is never a candidate here: its density always exceeds any child's, and
// choosing it by density would make the fallback unreachable.
func findLocalContentRoots(doc *html.Node) []*html.Node {
	var best *html.Node
	bestDensity := 0
	// articles collects every <article> in document order, with its density. The
	// chosen ones are read from it after the walk.
	var articles []localRootCandidate
	// hidden is the densest candidate sitting inside a dropped wrapper. Some
	// pages wrap their whole body in one — an ASP.NET <form runat="server">, an
	// <aside> used as the main column — and the wrapper is all walkLocalMarkdown
	// would need to descend through if nothing better qualifies.
	var hidden *html.Node
	hiddenDensity := 0
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && localContentCandidate(node) {
			density := localContentDensity(node)
			if localInsideDropped(node) {
				if density > hiddenDensity {
					hidden, hiddenDensity = node, density
				}
			} else {
				if density > bestDensity {
					best, bestDensity = node, density
				}
				if node.Data == "article" {
					articles = append(articles, localRootCandidate{node: node, density: density})
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)

	// The page's body text is the yardstick for a short container: a page of
	// 2292 characters whose containers are all small still has a body to fall
	// back to, while a page whose container holds a quarter of the text is the
	// page.
	pageBody := findFirstLocalNode(doc, "body")
	pageDensity := 0
	if pageBody != nil {
		pageDensity = localContentDensity(pageBody)
	}
	// A container is the page when it is large enough to stand on its own, or when
	// it is smaller but carries most of the document. The share test is the one
	// that keeps a short page whole: a sponsor banner of 162 characters beside a
	// 404 message is a block, and taking it would answer with advertising.
	//
	// The share is measured against the whole body, so a container holding the
	// article of a news page shares it with the masthead, the app strip and the
	// footer. On a CJK page the body is short in runes, which puts the article
	// just under the quarter and served the whole page instead: div.main of
	// jxnews.com.cn holds 561 runes of a 2,274-rune body, 24.7%, and the quarter
	// falls 1.3% short of it. A container at localExtractMinStandalone therefore
	// gets a 24% floor instead of the quarter, which is the same rule moved down
	// by a point: it still asks for a real share, and a single index card or a
	// trailing note cannot stand for the page.
	//
	// A share of the body's non-link text would separate the article from a list
	// better in principle, and was measured against the recorded jxnews page: its
	// div.main holds 15 of the body's 362 non-link runes, 4.1%, because almost
	// every rune of that page sits inside a link. Any non-link threshold that
	// keeps a listing page whole rejects that article, so the total-share floor
	// is the rule that holds both.
	enough := func(density int) bool {
		if density < localExtractMinChars {
			return false
		}
		if density >= localExtractMinStandalone {
			return density*100 >= pageDensity*localExtractMinStandaloneShare
		}
		return density*localExtractMinPageShare >= pageDensity && density*10 >= pageDensity*6
	}
	// An article is the page when it carries a real share of the densest container
	// beside it, which is the rule the single-article case already used: the
	// densest article wins over the container holding it and its chrome. Read over
	// every article instead of the one, a page that marks its entries as articles
	// keeps them all rather than the one that happens to hold the most text.
	//
	// A thread measures its posts as one list instead. On a forum, an issue page or
	// a question page the opening post is the dense one and each answer runs to a
	// few lines, so weighing an answer alone against the opening post put every
	// answer under the gate and served the question with none of the replies. The
	// siblings that share a parent are the discussion, and the gate is applied to
	// their combined text. Membership is the extractor's own text floor rather than
	// the gate, so a one-line note in the list does not ride in on the posts around
	// it, and a run that does not qualify falls back to the per-article rule.
	groups := localArticleGroups(articles)
	kept := make(map[*html.Node][]*html.Node, len(articles))
	inGroup := make(map[*html.Node]bool, len(articles))
	for _, group := range groups {
		members := localQualifyArticleGroup(group, enough, bestDensity)
		if len(members) == 0 {
			continue
		}
		// The run is answered at its first kept member, which is where it stands in
		// document order.
		kept[members[0]] = members
		for _, member := range members {
			if member != members[0] {
				inGroup[member] = true
			}
		}
	}
	qualifying := make([]*html.Node, 0, len(articles))
	for _, article := range articles {
		if inGroup[article.node] {
			continue
		}
		if members, ok := kept[article.node]; ok {
			for _, node := range members {
				// A member nested in a root already chosen would be written twice.
				if localInsideQualifyingRoot(node, qualifying) {
					continue
				}
				qualifying = append(qualifying, node)
			}
			continue
		}
		if !enough(article.density) {
			continue
		}
		if bestDensity > 0 && article.density*10 < bestDensity*4 {
			continue
		}
		// An article nested in another is that article's section rather than a
		// second one, and rendering both writes its text twice.
		if localInsideQualifyingRoot(article.node, qualifying) {
			continue
		}
		qualifying = append(qualifying, article.node)
	}
	if len(qualifying) > 0 {
		return qualifying
	}
	if best != nil && enough(bestDensity) {
		return []*html.Node{best}
	}
	// Nothing outside a dropped wrapper holds the page, which means the wrapper
	// is the page's layout rather than its chrome. Rendering the body would stop
	// at the same wrapper and answer with nothing.
	if hidden != nil && enough(hiddenDensity) {
		return []*html.Node{hidden}
	}
	if pageBody != nil {
		return []*html.Node{pageBody}
	}
	return []*html.Node{doc}
}

// localRootCandidate is one container the walk found, with the density it was
// scored by.
type localRootCandidate struct {
	node    *html.Node
	density int
}

// localArticleGroups splits the page's articles into runs of adjacent siblings.
// A run shares a parent and no element stands between its members, which is how
// a discussion list is written: one <article> per post, all of them children of
// the same container. An article nested inside another starts a run of its own,
// because its parent is the post rather than the list.
func localArticleGroups(articles []localRootCandidate) [][]localRootCandidate {
	groups := make([][]localRootCandidate, 0, len(articles))
	open := make(map[*html.Node]int, len(articles))
	for _, article := range articles {
		parent := article.node.Parent
		if index, ok := open[parent]; ok && localAdjacentSibling(groups[index][len(groups[index])-1].node, article.node) {
			groups[index] = append(groups[index], article)
			continue
		}
		groups = append(groups, []localRootCandidate{article})
		if parent != nil {
			open[parent] = len(groups) - 1
		}
	}
	return groups
}

// localAdjacentSibling reports whether no element stands between two siblings,
// so the pair is one run of the list rather than two lists with a block apart.
func localAdjacentSibling(previous, current *html.Node) bool {
	for node := current.PrevSibling; node != nil; node = node.PrevSibling {
		if node == previous {
			return true
		}
		if node.Type == html.ElementNode {
			return false
		}
	}
	return false
}

// localQualifyArticleGroup decides whether a run of sibling articles is one
// discussion, and which members of it the reader gets.
//
// The gate is applied to the run's combined text rather than to each member,
// because a reply is short by nature and a thread's opening post is not: the
// 40% rule read over the members alone dropped every answer and served the
// question with none of the replies. Membership is a different question, and it
// stays the extractor's absolute floor rather than the group's share: a card or
// a headline in the same run holds a line, and riding in on the neighbour's
// density would put it back in the answer. The run has to hold at least two such
// members, or there is no list and the single-article rule already covers it.
func localQualifyArticleGroup(group []localRootCandidate, enough func(int) bool, bestDensity int) []*html.Node {
	members := make([]localRootCandidate, 0, len(group))
	combined := 0
	for _, member := range group {
		if member.density < localExtractMinChars {
			continue
		}
		members = append(members, member)
		combined += member.density
	}
	if len(members) < 2 {
		return nil
	}
	if !enough(combined) {
		return nil
	}
	if bestDensity > 0 && combined*10 < bestDensity*4 {
		return nil
	}
	nodes := make([]*html.Node, 0, len(members))
	for _, member := range members {
		nodes = append(nodes, member.node)
	}
	return nodes
}

// localInsideQualifyingRoot reports whether a node sits inside one of the roots
// already chosen.
func localInsideQualifyingRoot(node *html.Node, roots []*html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		for _, root := range roots {
			if parent == root {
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

// localInsideDropped reports whether a node sits within an element the extractor
// drops. Such a node is never the page's container: a sidebar's innermost list
// can hold more text than the article, and picking it answers with the site menu.
func localInsideDropped(node *html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type == html.ElementNode && localDroppedElement(parent) {
			return true
		}
	}
	return false
}

// localContentCandidate reports whether a node could hold the page's body at
// all. Any element that holds blocks qualifies: a page is free to name its
// wrapper anything, and 186526.xyz does — its body sits in
// <app><contents><group><card>. What is excluded is the elements that never hold
// a body, the elements the extractor drops, and the leaves that hold a phrase.
func localContentCandidate(node *html.Node) bool {
	switch node.Data {
	case "html", "head", "body", "title", "meta", "link":
		return false
	}
	if droppedElements[node.Data] || localContentLeafElements[node.Data] {
		return false
	}
	for _, attr := range node.Attr {
		if attr.Key == "role" {
			role := strings.ToLower(strings.TrimSpace(attr.Val))
			if role == "main" || role == "article" || role == "navigation" {
				return true
			}
		}
	}
	return true
}

// localContentContainer reports whether a node can be the page's container. A
// candidate inside a dropped wrapper is not one: the sidebars and menus those
// wrappers hold would compete with the article. findLocalContentRoot keeps such
// a candidate as a last resort, since some pages wrap their whole body in one.
func localContentContainer(node *html.Node) bool {
	return localContentCandidate(node) && !localInsideDropped(node)
}

// localContentDensity counts the characters a container contributes, ignoring
// the elements that never carry the body. Link text counts for less because a
// list of links is what a navigation block looks like.
//
// The count is in runes. A page of Chinese holds three bytes a character, so a
// byte count read a 120-character paragraph as 360 and made every threshold the
// extractor documents mean three times its stated size there.
func localContentDensity(node *html.Node) int {
	density := 0
	var walk func(*html.Node, bool)
	walk = func(current *html.Node, inLink bool) {
		if current.Type == html.ElementNode && localDroppedElement(current) {
			return
		}
		if localNodeHidden(current) {
			return
		}
		link := inLink || current.Data == "a"
		if current.Type == html.TextNode {
			length := localRuneLength(current.Data)
			if link {
				length /= 2
			}
			density += length
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child, link)
		}
	}
	walk(node, false)
	return density
}

func renderLocalNode(out *strings.Builder, node *html.Node, base *url.URL) {
	walkLocalMarkdown(out, node, base, "")
}

// walkLocalMarkdown writes one node and its children as markdown. Block elements
// end with a blank line so the next block starts on its own paragraph.
//
// link carries the target of an anchor the subtree sits in. A listing entry links
// its whole card, so the anchor wraps a heading instead of holding a phrase; the
// blocks then render as blocks and each one keeps the link.
func walkLocalMarkdown(out *strings.Builder, node *html.Node, base *url.URL, link string) {
	if node.Type == html.ElementNode {
		// A rendered formula is answered by its source before the element rules
		// run: the mathml half of a KaTeX sample is markup no reader can use, and
		// a MathJax 2 sample is a script, which the element rule deletes.
		if source, display, ok := localFormulaSource(node); ok {
			writeLocalFormula(out, source, display)
			return
		}
		if localLineNumberCell(node) {
			return
		}
	}
	if node.Type == html.ElementNode && localDroppedElement(node) {
		return
	}
	if localNodeHidden(node) {
		return
	}

	switch node.Type {
	case html.TextNode:
		out.WriteString(localLinkText(collapseLocalText(node.Data), link))
		return
	case html.CommentNode, html.DoctypeNode:
		return
	}

	writeChildNodes := func() {
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walkLocalMarkdown(out, child, base, link)
		}
	}
	writeChildNodesWithLink := func(target string) {
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walkLocalMarkdown(out, child, base, target)
		}
	}

	switch node.Data {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(node.Data[1] - '0')
		ensureLocalBlankLine(out)
		out.WriteString(strings.Repeat("#", level) + " ")
		writeLocalHeading(out, node, base, link)
		ensureLocalBlankLine(out)
	case "p":
		ensureLocalBlankLine(out)
		writeChildNodes()
		ensureLocalBlankLine(out)
	case "br":
		out.WriteString("\n")
	case "hr":
		ensureLocalBlankLine(out)
		out.WriteString("---")
		ensureLocalBlankLine(out)
	case "li":
		writeLocalListItem(out, node, base, link, "- ", 0)
	case "ul", "ol", "menu":
		ensureLocalBlankLine(out)
		writeLocalList(out, node, base, link, 0)
		ensureLocalBlankLine(out)
	case "blockquote":
		ensureLocalBlankLine(out)
		var inner strings.Builder
		writeLocalChildren(&inner, node, base, link)
		for _, line := range strings.Split(strings.TrimSpace(inner.String()), "\n") {
			out.WriteString("> " + line + "\n")
		}
		ensureLocalBlankLine(out)
	case "pre":
		ensureLocalBlankLine(out)
		// The text is taken verbatim: localNodeText folds whitespace, which put a
		// REPL transcript's every line on one line. The indentation and the line
		// breaks are the code.
		code := strings.Trim(localRawText(node), "\n")
		fence := localCodeFence(code)
		out.WriteString(fence + localCodeLanguage(node) + "\n")
		out.WriteString(code)
		out.WriteString("\n" + fence)
		ensureLocalBlankLine(out)
	case "code":
		// A code element inside a pre never reaches this branch: the pre writes
		// its subtree verbatim. Reaching it means the code is inline, which is what
		// marks a field name, a flag or a call in a sentence.
		text := collapseLocalSpace(strings.TrimSpace(localNodeText(node)))
		if text == "" {
			return
		}
		out.WriteString(localCodeSpan(text))
	case "strong", "b":
		writeLocalEmphasis(out, node, base, link, "**")
	case "em", "i":
		writeLocalEmphasis(out, node, base, link, "*")
	case "del", "s", "strike":
		writeLocalEmphasis(out, node, base, link, "~~")
	case "sup", "sub":
		// Markdown has no superscript or subscript, so the element is written as
		// itself: markdown keeps inline HTML, and dropping the tag lost which half
		// of an exponent or a footnote marker the text was. A footnote marker is a
		// raised anchor, and the anchor branch below keeps its fragment, so the
		// marker reads as <sup>[1](#fn1)</sup> rather than as a digit glued to the
		// word it follows.
		var inner strings.Builder
		writeLocalChildren(&inner, node, base, link)
		text := strings.TrimSpace(inner.String())
		if text == "" {
			return
		}
		out.WriteString("<" + node.Data + ">" + text + "</" + node.Data + ">")
	case "a":
		href := localAttrValue(node, "href")
		target := link
		// A fragment link moves within this page, so it is normally written as
		// text. Inside a table of contents it is the entry's only address, and the
		// page is where the reader already is: writing it as a link keeps the
		// section list usable. A footnote marker is the same case one step down:
		// the fragment is its whole purpose, and dropping it glued "word1" where
		// the page wrote "word" and a raised 1.
		switch {
		case localFootnoteReference(node, href):
			target = href
		case strings.HasPrefix(href, "#") && len(href) > 1 && localInsideKeptNav(node):
			target = href
		case href != "" && !strings.HasPrefix(href, "#") && !strings.HasPrefix(href, "javascript:") && !strings.HasPrefix(href, "mailto:"):
			target = resolveLocalHref(href, base)
		}
		label := strings.TrimSpace(localNodeText(node))
		switch {
		// A card links an image and nothing else: its only text is the image's
		// alt. Dropping the anchor lost the card's target, so the image is written
		// as a link to it.
		case label == "":
			if image := findFirstLocalNode(node, "img"); image != nil && !localNodeHidden(image) {
				alt := collapseLocalSpace(strings.TrimSpace(localAttrValue(image, "alt")))
				if address := localImageAddress(image, base); address != "" {
					out.WriteString(localLinkText("!["+alt+"]("+address+")", target))
				}
			}
			return
		// A listing entry links its whole card, so the anchor holds a heading and
		// a date rather than a phrase. Writing that as one link label glued the
		// title and the date together; the blocks are rendered as blocks instead,
		// and each block keeps the link.
		case localHoldsBlockElement(node):
			writeChildNodesWithLink(target)
		case target == "":
			out.WriteString(label)
		default:
			out.WriteString(localLinkText(label, target))
		}
	case "img":
		// A lazy loader parks an inline placeholder in src and keeps the real
		// address in data-src or srcset, so the address is resolved from every
		// attribute a loader writes rather than from src alone.
		alt := collapseLocalSpace(strings.TrimSpace(localAttrValue(node, "alt")))
		if address := localImageAddress(node, base); address != "" {
			out.WriteString("![" + alt + "](" + address + ")")
			return
		}
		// A placeholder with no other address has no picture behind it. The alt is
		// the page's own label for what sits there, so it is written as text: the
		// image form with an empty address is a broken image, and dropping the
		// label lost the caption.
		if alt != "" {
			out.WriteString(alt)
		}
	case "table":
		ensureLocalBlankLine(out)
		// A table is a layout device on many pages, not a data grid. Rendering the
		// whole of news.ycombinator.com as one turned its front page into a single
		// `| --- |` row holding every story, so a layout table is walked as blocks.
		if localIsLayoutTable(node) {
			writeChildNodes()
		} else {
			writeLocalTable(out, node, base)
		}
		ensureLocalBlankLine(out)
	case "thead", "tbody", "tfoot", "caption", "colgroup", "col":
		// A data table writes its own rows and never walks into these; reaching
		// this branch means the table is a layout table, where they are only
		// groupings to descend through. Swallowing them emptied news.ycombinator.com,
		// whose whole page sits inside one tbody.
		writeChildNodes()
	case "tr", "td", "th":
		// A row or cell reaches this branch only inside a layout table, where each
		// one is a block of the page rather than a column of a grid.
		ensureLocalBlankLine(out)
		writeChildNodes()
		ensureLocalBlankLine(out)
	case "div", "section", "article", "main", "header", "footer", "aside",
		"figure", "figcaption", "dl", "dt", "dd", "details", "summary", "address",
		"fieldset", "legend", "nav", "contents", "group", "card", "app":
		// A container separates what it holds into blocks. Without this a listing
		// entry rendered as one line: "标题 10月 27, 2026 阅读时长: 3 分钟分类".
		ensureLocalBlankLine(out)
		writeLocalContainerChildren(out, node, base, link)
		ensureLocalBlankLine(out)
	default:
		writeChildNodes()
	}
}

func writeLocalChildren(out *strings.Builder, node *html.Node, base *url.URL, link string) {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		walkLocalMarkdown(out, child, base, link)
	}
}

// writeLocalHeading writes the content of a heading as one line. A listing page
// titles each entry with a link, and the heading holds words beside that anchor
// rather than only the anchor, so walking the children keeps every address while
// folding the heading's whitespace into single spaces. Reading the subtree as one
// text run instead wrote the title and dropped the link: blog.186526.xyz's index
// lost its way to every post.
func writeLocalHeading(out *strings.Builder, node *html.Node, base *url.URL, link string) {
	var rendered strings.Builder
	writeLocalChildren(&rendered, node, base, link)
	out.WriteString(strings.TrimSpace(collapseLocalSpace(rendered.String())))
}

// writeLocalContainerChildren writes the children of a block container, keeping
// one anchor from running into the one beside it. A container's layout may
// separate a row of links by CSS alone, so the source holds no whitespace between
// them: blog.186526.xyz's pagination strip is the live example, and it came out as
// "1[2](…)[3](…)[4](…)", which reads as one word.
//
// Only two anchors are separated. The rule reads the element and the writer's
// tail, not a tag or a class name, and it leaves text beside an anchor as written:
// prose runs across inline elements without spaces by design, and a comma after a
// link must stay attached to it. An anchor that writes nothing — the disabled
// pagination button holding only an icon — is skipped when the neighbour is
// decided, so the anchors on either side of it are separated by their own rule.
func writeLocalContainerChildren(out *strings.Builder, node *html.Node, base *url.URL, link string) {
	anchorBefore := false
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		anchor := child.Type == html.ElementNode && child.Data == "a"
		if anchor && anchorBefore && localEndsFlush(out) {
			out.WriteString(" ")
		}
		before := out.Len()
		walkLocalMarkdown(out, child, base, link)
		if out.Len() > before {
			anchorBefore = anchor
		}
	}
}

// localEndsFlush reports whether the last thing written ends a word, which is
// where a separator is needed. A run of whitespace, or a line break a block
// child ended with, already separates what comes next.
func localEndsFlush(out *strings.Builder) bool {
	text := out.String()
	if text == "" {
		return false
	}
	switch text[len(text)-1] {
	case ' ', '\t', '\n':
		return false
	}
	return true
}

// localLinkText writes text as a markdown link when it has a target. Text that
// is only whitespace is written as is: an anchor around a card holds the spaces
// between its children, and linking those produced an empty "[](...)".
func localLinkText(text, target string) string {
	label := strings.TrimSpace(text)
	if label == "" {
		// A text node holding only whitespace is the separation between two
		// inline elements; dropping it glued "10月 27, 2026" to "阅读时长".
		return " "
	}
	if target == "" {
		// Text outside a link keeps the spaces HTML puts between inline nodes.
		return text
	}
	// The spaces around a label are kept: two inline nodes that HTML separates
	// with whitespace would otherwise be written as "Nov11".
	leading := ""
	if strings.HasPrefix(text, " ") {
		leading = " "
	}
	trailing := ""
	if strings.HasSuffix(text, " ") {
		trailing = " "
	}
	return leading + "[" + label + "](" + target + ")" + trailing
}

// writeLocalList writes a list's items at the column it is given. An ordered list
// numbers them, and a list inside an item is written at that item's own text
// column, so markdown reads it as the item's list rather than as its siblings'.
//
// Every line is written once, at the column the caller asked for: the nesting is
// carried down as a column rather than re-indented on the way back out, so a page
// that nests to the parser's limit costs one pass over its body.
func writeLocalList(out *strings.Builder, node *html.Node, base *url.URL, link string, column int) {
	number := 0
	// lastMarker is the marker of the item a continuation follows. A list with no
	// item before it falls back to the marker its first item would carry.
	lastMarker := "- "
	if node.Data == "ol" {
		lastMarker = strconv.Itoa(localListStart(node)) + ". "
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && child.Data == "li" {
			number++
			marker := "- "
			if node.Data == "ol" {
				marker = strconv.Itoa(localListStart(node)+number-1) + ". "
			}
			writeLocalListItem(out, child, base, link, marker, column)
			lastMarker = marker
			continue
		}
		// A page puts a paragraph or a div between its items as well as the item
		// elements, and a script or a template writes nothing. The scratch buffer
		// is written out rather than dropped: a paragraph inside the list is the
		// reader's text.
		//
		// Inside a nested list the paragraph lines up with the text of the item it
		// follows, the way an item's own continuation lines do. Written at the
		// marker's column instead, it sat left of that text, and markdown read it as
		// the end of the nested list.
		//
		// A top-level list's continuation stays flush left: that is the column the
		// page's own text sits at, and indenting it by the marker's width would make
		// the whole answer depend on which list happened to come first.
		var scratch strings.Builder
		walkLocalMarkdown(&scratch, child, base, link)
		indent := ""
		if column > 0 {
			indent = strings.Repeat(" ", column+len(lastMarker))
		}
		writeLocalListContinuation(out, scratch.String(), indent)
	}
}

// writeLocalListContinuation writes what a list element holds beside its items.
// It is not a numbered item, so it carries no marker; it sits under the list it
// belongs to, at the same indent an item's own text has.
//
// A fenced sample keeps its own columns and its own blank lines: the indentation
// is the code, and the list's own blank line is what separates the sample from
// the paragraph after it. Trimming every line to fit the item's column flattened
// a sample pasted between two steps, and skipping the empty lines ran the code
// together.
func writeLocalListContinuation(out *strings.Builder, text, indent string) {
	fence := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			out.WriteString(indent + line + "\n")
			if trimmed == fence {
				fence = ""
			}
			continue
		}
		if run, _, ok := localFenceLine(trimmed); ok {
			fence = run
			out.WriteString(indent + trimmed + "\n")
			continue
		}
		if trimmed == "" {
			out.WriteString("\n")
			continue
		}
		out.WriteString(indent + trimmed + "\n")
	}
}

// localListStart reads an ordered list's first number. A list the page started
// at 5 is numbered from 5, and a value it did not write, or wrote badly, starts
// at 1 as a browser does.
func localListStart(node *html.Node) int {
	start, err := strconv.Atoi(strings.TrimSpace(localAttrValue(node, "start")))
	if err != nil || start < 1 {
		return 1
	}
	return start
}

// writeLocalListItem writes one list item under its marker, in document order: a
// list inside the item is written where the page put it, at the item's own text
// column, and the text on either side of it keeps its place.
//
// The marker belongs to the item's first line of text, so the children are
// written in runs: a run of children that are not lists is rendered first and
// then written out, and a list is written between two runs. A fence opened in one
// run stays open in the next, and the text after a list is set off by a blank
// line, because markdown would otherwise read it as a continuation of the list's
// last item.
func writeLocalListItem(out *strings.Builder, node *html.Node, base *url.URL, link, marker string, column int) {
	indent := strings.Repeat(" ", column)
	content := indent + strings.Repeat(" ", len(marker))
	fence := ""
	first := true
	after := false
	var run strings.Builder
	writeContinuation := func(line string) {
		if after {
			// A blank line ends the nested list, so the text after it reads as the
			// item's own continuation rather than as the list's last entry.
			out.WriteString("\n")
			after = false
		}
		out.WriteString(content + line + "\n")
	}
	flush := func() {
		text := strings.TrimRight(run.String(), " \t\n")
		run.Reset()
		if strings.TrimSpace(text) == "" {
			return
		}
		// A fenced code block inside the item is carried through verbatim: its own
		// indentation is the code, and a snippet pasted under a numbered step keeps
		// every space the page gave it.
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if fence != "" {
				out.WriteString(content + line + "\n")
				if trimmed == fence {
					fence = ""
				}
				continue
			}
			if ticks, _, ok := localFenceLine(trimmed); ok {
				fence = ticks
				if first {
					out.WriteString(indent + marker + trimmed + "\n")
					first = false
					continue
				}
				writeContinuation(trimmed)
				continue
			}
			if trimmed == "" {
				continue
			}
			if first {
				out.WriteString(indent + marker + trimmed + "\n")
				first = false
				continue
			}
			writeContinuation(trimmed)
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && (child.Data == "ul" || child.Data == "ol" || child.Data == "menu") {
			flush()
			// A fence a run opened and did not close would take the list into the
			// sample: markdown reads the item's markers as code and the list is gone.
			// The sample is closed here so the list is written after it, at its own
			// column.
			if fence != "" {
				out.WriteString(content + fence + "\n")
				fence = ""
			}
			if first {
				// An item that starts with a list has no text of its own, so the
				// marker stands alone and markdown nests the list under it.
				out.WriteString(indent + marker + "\n")
				first = false
			}
			writeLocalList(out, child, base, link, len(content))
			after = true
			continue
		}
		walkLocalMarkdown(&run, child, base, link)
	}
	flush()
}

// localIsLayoutTable reports whether a table lays the page out rather than
// holding data.
//
// A grid balances its columns, so no single cell of a row holds most of the
// row's text. news.ycombinator.com nests a three-column table per story whose
// cells are a rank digit, an empty vote arrow and the title: judging by column
// count alone made every story a `| --- |` row. A table nesting another table is
// a layout wrapper too, since the outer one exists to place the inner one.
func localIsLayoutTable(node *html.Node) bool {
	// A grid past localMaxTableGridCells is walked as blocks whatever its cells
	// hold. The writer pays one cell per column of every row, so expanding such a
	// table is the page choosing the allocation rather than the table's own shape.
	if localTableExceedsGrid(node) {
		return true
	}
	// A sample's gutter is the sample's own layout: the code sits in one cell and
	// its line numbers in the cell beside, so the table places the code rather
	// than spreading data across columns. A grid would put the numbers in a
	// column of their own, which is what a Pygments sample with a heading row
	// answered before this check.
	if localHoldsCodeGutter(node) {
		return true
	}
	// A heading row marks a real grid whatever its cells hold. The nested-table
	// case cannot be read from the rows collected below, so it is asked of the
	// subtree: a data table never holds a table of its own.
	if localHoldsElement(node, "th") {
		return false
	}
	rows := localTableTextRows(node)
	if len(rows) == 0 {
		return true
	}
	width := 0
	for _, row := range rows {
		columns := 0
		for _, cell := range row {
			columns += cell.Colspan
		}
		if columns > width {
			width = columns
		}
	}
	// One column is never a grid: the table exists to stack blocks, which is how
	// news.ycombinator.com wraps its whole page.
	if width <= 1 {
		return true
	}
	for _, row := range rows {
		if localRowIsLayout(row) {
			return true
		}
	}
	return false
}

// localRuneLength reports the characters a text node holds, with the leading and
// trailing whitespace the source left around it discounted. It is the unit every
// density and length threshold in this file is stated in.
func localRuneLength(text string) int {
	return utf8.RuneCountInString(strings.TrimSpace(text))
}

// localMaxTableGridCells bounds how many cells the table writer may expand.
//
// The grid is one line per row, each line holding one entry per column of the
// widest row, so the writer's cost is rows x width and the page states both
// factors: a 2 MiB page of 4000 one-cell rows under one 4000-cell row measured
// 19.6 GiB on this branch and 12.2 GiB on master. A merged cell made it worse,
// because expanding a colspan widens the row and every row then pays the widest
// one. Real data tables are far below this: kernel.org's release list is 30 rows
// of five columns, and even a large listing stays in the thousands.
const localMaxTableGridCells = 1 << 18

// localTableExceedsGrid reports whether expanding a table would ask for more than
// localMaxTableGridCells entries. It counts the rows and the widest row's columns
// before the writer allocates anything, so the decision costs no grid.
func localTableExceedsGrid(node *html.Node) bool {
	rows, columns := 0, 0
	var walk func(*html.Node) bool
	walk = func(current *html.Node) bool {
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			if child.Type != html.ElementNode {
				continue
			}
			switch child.Data {
			case "tr":
				rows++
				width := 0
				for cell := child.FirstChild; cell != nil; cell = cell.NextSibling {
					if cell.Type == html.ElementNode && (cell.Data == "td" || cell.Data == "th") {
						width += localTableSpan(cell, "colspan")
					}
				}
				if width > columns {
					columns = width
				}
				if rows*columns > localMaxTableGridCells {
					return true
				}
			case "thead", "tbody", "tfoot":
				if walk(child) {
					return true
				}
			}
		}
		return false
	}
	return walk(node)
}

// localRowIsLayout reports a row whose text sits in one cell while the rest stay
// near-empty, which is a column of the page rather than one line of a grid.
//
// Two cells that both hold text are a label and a value, which is what a
// two-column data table without a heading row looks like: a version and a date,
// a flag and its meaning. Those are data however much longer one side is, so the
// ratio test needs an empty cell beside the long one before it may read a row as
// a column of the layout.
func localRowIsLayout(row []localTableCell) bool {
	columns := 0
	for _, cell := range row {
		columns += cell.Colspan
	}
	if columns <= 1 {
		return false
	}
	total, largest, nonEmpty, empty := 0, 0, 0, 0
	for _, cell := range row {
		size := localRuneLength(cell.Text)
		total += size
		if size > largest {
			largest = size
		}
		if size > 0 {
			nonEmpty++
		} else {
			empty++
		}
	}
	if nonEmpty <= 1 {
		return true
	}
	return empty > 0 && largest*10 >= total*8
}

// localHoldsCodeGutter reports whether a subtree holds the line-number column of
// a code sample. A sample written as a table puts the gutter in a cell beside the
// code, so the table is the sample's layout rather than a grid of data.
func localHoldsCodeGutter(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if localLineNumberCell(child) || localHoldsCodeGutter(child) {
			return true
		}
	}
	return false
}

// localHoldsElement reports whether a subtree contains an element of the tag.
func localHoldsElement(node *html.Node, tag string) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			if child.Data == tag {
				return true
			}
			if localHoldsElement(child, tag) {
				return true
			}
		}
	}
	return false
}

// localRawText joins the text of a subtree unchanged, which is what a code block
// needs: localNodeText folds every newline and run of spaces into one space.
//
// A block starts a line and a wrapper's own opening starts nothing: a sample's
// line breaks sit either in a br, in a block per line, or in an inline wrapper
// per line, and only the first of those is the sample's own text. Writing a break
// at every block's opening left a blank line above each line of code.
func localRawText(node *html.Node) string {
	var out strings.Builder
	// startsLine tracks whether the next line-writing element opens a line, so
	// the check does not re-read the builder's whole contents at each one.
	startsLine := true
	beginLine := func() {
		if !startsLine {
			out.WriteString("\n")
			startsLine = true
		}
	}
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.ElementNode && localDroppedElement(current) {
			return
		}
		if current.Type == html.ElementNode && localLineNumberCell(current) {
			return
		}
		if localNodeHidden(current) {
			return
		}
		switch current.Type {
		case html.TextNode:
			if current.Data != "" {
				out.WriteString(current.Data)
				startsLine = strings.HasSuffix(current.Data, "\n")
			}
		case html.ElementNode:
			switch current.Data {
			case "br":
				out.WriteString("\n")
				startsLine = true
			case "p", "div", "li", "tr":
				beginLine()
			default:
				if localCodeLineWrapper(current) {
					beginLine()
				}
			}
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return out.String()
}

// localTableCell is one cell of a data table: its content already rendered as
// markdown, and how many columns and rows it covers.
type localTableCell struct {
	Text    string
	Colspan int
	Rowspan int
}

// writeLocalTable renders a table as markdown rows. www.kernel.org puts its
// whole release list inside one, and the default branch joined every cell into a
// single line, which lost both the columns and the row boundaries.
func writeLocalTable(out *strings.Builder, node *html.Node, base *url.URL) {
	writeLocalTableRows(out, localTableRows(node, base))
}

// writeLocalTableRows renders rows already collected, which the appendix path
// needs because it keeps a bounded prefix of them.
func writeLocalTableRows(out *strings.Builder, rows [][]localTableCell) {
	grid := localTableGrid(rows)
	if len(grid) == 0 {
		return
	}
	width := 0
	for _, row := range grid {
		if len(row) > width {
			width = len(row)
		}
	}
	for index, row := range grid {
		out.WriteString("|")
		for column := 0; column < width; column++ {
			cell := ""
			if column < len(row) {
				cell = row[column]
			}
			out.WriteString(" " + cell + " |")
		}
		out.WriteString("\n")
		// The separator after the first row is what makes a reader treat the
		// block as a table rather than as a paragraph of pipes.
		if index == 0 {
			out.WriteString("|")
			for column := 0; column < width; column++ {
				out.WriteString(" --- |")
			}
			out.WriteString("\n")
		}
	}
}

// localTableGrid places every cell of a table at the column it covers. Markdown
// has no merged cells, so a cell spanning columns is written once and padded
// with the empty cells it covers, and the rows a rowspan covers below its own
// leave those columns empty. Without this a spanned header row held fewer cells
// than its data rows, and every value under it sat one column to the left.
func localTableGrid(rows [][]localTableCell) [][]string {
	grid := make([][]string, 0, len(rows))
	// covered counts, per column, the rows after this one that a cell started
	// above still covers.
	var covered []int
	for _, row := range rows {
		line := make([]string, 0, len(row)+len(covered))
		column := 0
		// skipCovered writes the empty cells a rowspan from an earlier row holds.
		skipCovered := func() {
			for column < len(covered) && covered[column] > 0 {
				line = append(line, "")
				column++
			}
		}
		for _, cell := range row {
			skipCovered()
			line = append(line, cell.Text)
			// The columns this cell covers are its own text plus the empty cells
			// the merge stands for.
			for span := 1; span < cell.Colspan; span++ {
				line = append(line, "")
			}
			if cell.Rowspan > 1 {
				if end := column + cell.Colspan; end > len(covered) {
					covered = append(covered, make([]int, end-len(covered))...)
				}
				for offset := 0; offset < cell.Colspan; offset++ {
					covered[column+offset] = cell.Rowspan
				}
			}
			column += cell.Colspan
		}
		skipCovered()
		for index := range covered {
			if covered[index] > 0 {
				covered[index]--
			}
		}
		grid = append(grid, line)
	}
	return grid
}

// localTableTextRows collects a table's rows for the layout decision, reading
// each cell as text instead of rendering it.
//
// The decision only asks how the text is spread across the columns, so a cell
// that holds a table contributes that table's words and nothing more. Rendering
// the cell as markdown made the decision walk the inner table's rows, which asked
// the decision again one level down: a page nesting N tables cost 2^N. A cell
// holding a table is therefore read as text here, and localTableRows renders it
// once when the writer runs.
func localTableTextRows(node *html.Node) [][]localTableCell {
	var rows [][]localTableCell
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			if child.Type != html.ElementNode {
				continue
			}
			switch child.Data {
			case "tr":
				var cells []localTableCell
				for cell := child.FirstChild; cell != nil; cell = cell.NextSibling {
					if cell.Type != html.ElementNode || (cell.Data != "td" && cell.Data != "th") {
						continue
					}
					// A cell holding a sample's line numbers says nothing about how
					// the text is spread, so it is not a column of the grid.
					text := ""
					if !localLineNumberCell(cell) {
						text = localNodeText(cell)
					}
					cells = append(cells, localTableCell{
						Text:    text,
						Colspan: localTableSpan(cell, "colspan"),
						Rowspan: localTableSpan(cell, "rowspan"),
					})
				}
				rows = append(rows, cells)
			case "thead", "tbody", "tfoot":
				walk(child)
			}
		}
	}
	walk(node)
	return rows
}

// localTableRows collects the cells of each row in document order, descending
// through the grouping elements a table may wrap its rows in.
func localTableRows(node *html.Node, base *url.URL) [][]localTableCell {
	var rows [][]localTableCell
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			if child.Type != html.ElementNode {
				continue
			}
			switch child.Data {
			case "tr":
				rows = append(rows, localTableCells(child, base))
			case "thead", "tbody", "tfoot":
				walk(child)
			}
		}
	}
	walk(node)
	return rows
}

// localTableCells renders each cell of a row as one line of markdown. The cell
// is rendered as markdown rather than read as text, because a cell holding a
// version link or a file name in code is the case a data table exists for, and
// reading the subtree as text dropped both.
func localTableCells(row *html.Node, base *url.URL) []localTableCell {
	var cells []localTableCell
	for child := row.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode || (child.Data != "td" && child.Data != "th") {
			continue
		}
		cells = append(cells, localTableCell{
			Text:    localTableCellText(child, base),
			Colspan: localTableSpan(child, "colspan"),
			Rowspan: localTableSpan(child, "rowspan"),
		})
	}
	return cells
}

// localTableCellText writes one cell as the single line a grid cell is. The
// escapes keep the cell's pipes from ending it early.
func localTableCellText(cell *html.Node, base *url.URL) string {
	var rendered strings.Builder
	writeLocalChildren(&rendered, cell, base, "")
	return strings.ReplaceAll(collapseLocalSpace(rendered.String()), "|", "\\|")
}

// localMaxTableCellSpan bounds a merged cell. The page states its own colspan and
// rowspan and the grid allocates one entry per covered column, so an unbounded
// value is an allocation the page chooses: colspan="2000000" asked for 377 MiB
// and colspan=MaxInt64 failed the make outright. Markdown has no merged cells, so
// the padding a merge wider than this writes is a row of pipes nobody reads.
const localMaxTableCellSpan = 32

// localTableSpan reads a cell's colspan or rowspan. A value the page wrote as
// something other than a positive count spans one cell, which is what a browser
// does with it. A span past localMaxTableCellSpan is clamped: the grid allocates
// one entry per covered column, so the page would otherwise choose its size.
func localTableSpan(cell *html.Node, key string) int {
	span, err := strconv.Atoi(strings.TrimSpace(localAttrValue(cell, key)))
	if err != nil || span < 1 {
		return 1
	}
	if span > localMaxTableCellSpan {
		return localMaxTableCellSpan
	}
	return span
}

// ensureLocalBlankLine keeps blocks one blank line apart without stacking
// separators.
func ensureLocalBlankLine(out *strings.Builder) {
	text := out.String()
	if text == "" {
		return
	}
	if !strings.HasSuffix(text, "\n\n") {
		if strings.HasSuffix(text, "\n") {
			out.WriteString("\n")
		} else {
			out.WriteString("\n\n")
		}
	}
}

func findFirstLocalNode(node *html.Node, tag string) *html.Node {
	if node.Type == html.ElementNode && node.Data == tag {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findFirstLocalNode(child, tag); found != nil {
			return found
		}
	}
	return nil
}

// localNodeText joins the text of a subtree, skipping the elements the extractor
// drops so a heading never reads a script body.
//
// A rendered formula contributes its TeX source rather than its markup: the
// glyph elements beside the source spell the same formula out again, and the
// MathML half repeats itself in the annotation.
func localNodeText(node *html.Node) string {
	if node == nil {
		return ""
	}
	var out strings.Builder
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.ElementNode {
			if source, display, ok := localFormulaSource(current); ok {
				if formula := localFormulaMarkdown(source, display); formula != "" {
					out.WriteString(" " + formula + " ")
				}
				return
			}
		}
		if current.Type == html.ElementNode && localDroppedElement(current) {
			return
		}
		if localNodeHidden(current) {
			return
		}
		if current.Type == html.TextNode {
			out.WriteString(collapseLocalText(current.Data))
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return collapseLocalSpace(out.String())
}

func localAttrValue(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

// resolveLocalHref turns a link into an absolute address. A protocol-relative
// address (//cdn.example/x.png) resolves against the base, and an address that
// is already absolute is normalized rather than returned as written.
func resolveLocalHref(href string, base *url.URL) string {
	parsed, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return href
	}
	if parsed.IsAbs() {
		return parsed.String()
	}
	if base == nil {
		return href
	}
	return base.ResolveReference(parsed).String()
}

// collapseLocalText keeps inline whitespace meaningful but folds runs of spaces,
// which is what HTML itself does with them.
func collapseLocalText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ReplaceAll(text, "\n", " ")
	return whitespaceRun.ReplaceAllString(text, " ")
}

func collapseLocalSpace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// renderLocalMarkdown turns the renderer's raw output into markdown a reader
// shows as structure rather than as text. Three things made the raw output read
// badly: a line kept the indentation it had in the source, which markdown turns
// into a code block at four columns; runs of spaces between two nodes stayed in
// the line; and an empty block left three or more newlines. Fenced code blocks
// are passed through untouched, since their indentation is the code.
//
// A line a list wrote keeps its indent: that indentation is what makes a nested
// list sit under its item, so it is folded only past the marker rather than
// trimmed off. Every other line is trimmed as before.
func renderLocalMarkdown(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	fence := ""
	blanks := 0
	// contentColumns is the stack of text columns the open list items put their
	// content at, outermost first. A list line at a column closes every deeper item
	// and opens its own, so a line indented to a column on the stack belongs to the
	// item at that column and keeps its indent; a line at no such column is
	// ordinary text and is trimmed, or markdown would read it as a code block.
	contentColumns := []int{}
	// openColumn closes every item deeper than the line's own column and records
	// the column the line's item puts its text at.
	openColumn := func(indent, textColumn int) {
		for len(contentColumns) > 0 && contentColumns[len(contentColumns)-1] > indent {
			contentColumns = contentColumns[:len(contentColumns)-1]
		}
		contentColumns = append(contentColumns, textColumn)
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if fence == "" {
			if run, _, ok := localFenceLine(trimmed); ok {
				fence = run
				out = append(out, trimLocalLineEnd(line))
				blanks = 0
				continue
			}
		} else if trimmed == fence {
			fence = ""
			out = append(out, trimLocalLineEnd(line))
			continue
		}
		if fence != "" {
			out = append(out, strings.TrimRight(line, " \t"))
			continue
		}
		if trimmed == "" {
			blanks++
			if blanks > 1 {
				continue
			}
			out = append(out, "")
			continue
		}
		blanks = 0
		// A list line opens the item's text column. A line holding nothing but a
		// marker still opens it: a list-first item is written with its marker alone
		// and the text after the sub-list set at that column, and a page's "- " as
		// the placeholder for "no value" opens a column nothing else uses.
		if indent, marker := localListLine(line); marker != "" {
			markerText := strings.TrimSpace(marker)
			// The trimmed form of a marker-only line lost the space the marker was
			// written with, so it is compared against the marker without that space.
			if trimmed == markerText {
				openColumn(indent, indent+len(marker))
				out = append(out, line[:indent]+markerText)
				continue
			}
			if strings.HasPrefix(trimmed, marker) {
				rest := trimmed[len(marker):]
				openColumn(indent, indent+len(marker))
				out = append(out, line[:indent]+marker+whitespaceRun.ReplaceAllString(rest, " "))
				// A fence opens on the marker line when the item's first child is a
				// code sample. Its body keeps the indentation the sample was written
				// with, and the matching close ends it.
				if run, _, ok := localFenceLine(rest); ok {
					fence = run
					blanks = 0
				}
				continue
			}
		}
		if indent := countLeadingSpaces(line); localContentColumn(contentColumns, indent) {
			out = append(out, line[:indent]+whitespaceRun.ReplaceAllString(trimmed, " "))
			continue
		}
		contentColumns = contentColumns[:0]
		out = append(out, whitespaceRun.ReplaceAllString(trimmed, " "))
	}
	for len(out) > 0 && out[0] == "" {
		out = out[1:]
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

// localContentColumn reports whether an indented line continues an open list item.
// Only a line indented to exactly a column such an item put its text at counts; a
// deeper indent is a code block and a shallower one is text.
func localContentColumn(columns []int, indent int) bool {
	for index := len(columns) - 1; index >= 0; index-- {
		if columns[index] == indent {
			return true
		}
	}
	return false
}

// localListLine reads a list line: how many columns its marker is indented by,
// and the marker itself. The marker is indented to the text column of the item
// that holds it, which is what writeLocalList writes; a line indented with no
// marker is not a list line and its indent is trimmed like any other.
//
// A top-level marker sits at column zero and is still a list line: its item's
// text starts one marker further right, and that column is what the item's
// continuation lines are indented to.
func localListLine(line string) (indent int, marker string) {
	indent = countLeadingSpaces(line)
	rest := line[indent:]
	if strings.HasPrefix(rest, "- ") || strings.HasPrefix(rest, "* ") {
		return indent, rest[:2]
	}
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits > 0 && strings.HasPrefix(rest[digits:], ". ") {
		return indent, rest[:digits+2]
	}
	return 0, ""
}

// countLeadingSpaces reports the columns a line is indented by.
func countLeadingSpaces(line string) int {
	indent := 0
	for indent < len(line) && line[indent] == ' ' {
		indent++
	}
	return indent
}

// trimLocalLineEnd removes the trailing whitespace a fence line kept without
// touching the indentation a nested list needs.
func trimLocalLineEnd(line string) string {
	return strings.TrimRight(line, " \t")
}

// localFenceLine reads a fence line: a run of at least three backticks, and the
// language written after it. It reports the run as written so the matching close
// is compared whole, because a fence longer than the run inside the block is what
// keeps a code sample holding three backticks from ending it.
//
// A run followed by more backticks is not a fence. CommonMark forbids a backtick
// in a backtick fence's info string, so a run of three followed by a word and
// then two more backticks is a paragraph that starts with an inline span, not a
// block: reading it as a fence left the block open and swallowed the rest of the
// document.
func localFenceLine(line string) (run, language string, ok bool) {
	ticks := 0
	for ticks < len(line) && line[ticks] == '`' {
		ticks++
	}
	if ticks < 3 {
		return "", "", false
	}
	info := strings.TrimSpace(line[ticks:])
	if strings.Contains(info, "`") {
		return "", "", false
	}
	return line[:ticks], info, true
}

// localCodeFence picks the fence a code block is written with: three backticks,
// or one more than the longest run the code itself holds. A block containing a
// run of three would close its own fence, and everything after it would render as
// prose.
func localCodeFence(code string) string {
	longest := 0
	run := 0
	for _, r := range code {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
			continue
		}
		run = 0
	}
	if longest < 3 {
		return "```"
	}
	return strings.Repeat("`", longest+1)
}

// localCodeLanguage reads the language a code block names. A highlighter writes
// it into the class of the pre or of the code inside it, as language-go,
// lang-go, highlight-source-go or go (hljs, Prism and Rouge each add their own),
// and a page may put it in data-lang instead.
func localCodeLanguage(node *html.Node) string {
	candidates := []*html.Node{node}
	if code := findFirstLocalNode(node, "code"); code != nil {
		candidates = append(candidates, code)
	}
	// A highlighter may write the class on a wrapper around the sample instead of
	// on the pre: Rouge holds its wrapper in language-ruby and GitHub in
	// highlight-source-ruby, and the pre then carries only the highlighter's own
	// class.
	for ancestor, depth := node.Parent, 0; ancestor != nil && depth < 3; ancestor, depth = ancestor.Parent, depth+1 {
		if ancestor.Type != html.ElementNode || !localLanguageWrapperElement(ancestor.Data) {
			break
		}
		candidates = append(candidates, ancestor)
	}
	for _, candidate := range candidates {
		if language := localLanguageFromName(localAttrValue(candidate, "class")); language != "" {
			return language
		}
		if language := localLanguageFromName(localAttrValue(candidate, "data-lang")); language != "" {
			return language
		}
	}
	return ""
}

// localLanguagePrefixes are the class-name prefixes a highlighter writes ahead of
// the language itself, and the names that are the whole class when a sample has
// no language.
var localLanguagePrefixes = []string{
	"language-", "lang-", "highlight-source-", "highlight-", "brush:", "hljs-",
}

// localLanguageToken keeps a declared language name only when it is a plain
// token. The name is page-controlled text that goes straight after the opening
// fence, so a backtick or a space in it would end the fence early and let the
// page's markup swallow the rest of the document.
func localLanguageToken(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' ||
			r == '+' || r == '#' || r == '-' || r == '_' || r == '.' {
			continue
		}
		return ""
	}
	return name
}

// localLanguageWrapperElement reports whether an element wraps a code sample
// rather than holding one of its own, so a highlighter's class on it names the
// sample's language.
func localLanguageWrapperElement(name string) bool {
	switch name {
	case "div", "figure", "section":
		return true
	}
	return false
}

// localLanguageClassNames are the classes that only ever mean "this is a code
// sample", so they name no language and are skipped.
var localLanguageClassNames = map[string]bool{
	"highlight": true, "hljs": true, "code": true, "codehilite": true,
	"prettyprint": true, "linenums": true, "sourcecode": true, "syntax": true,
	"prism": true, "rouge": true, "language": true, "lang": true,
}

// localLanguageFromName reads the language out of a class list or a data-lang
// value. The first field that names one wins, so a sample tagged both
// "hljs" and "language-go" answers go.
func localLanguageFromName(value string) string {
	for _, field := range strings.Fields(value) {
		lowered := strings.ToLower(field)
		if localLanguageClassNames[lowered] {
			continue
		}
		for _, prefix := range localLanguagePrefixes {
			if strings.HasPrefix(lowered, prefix) {
				if name := localLanguageToken(strings.TrimPrefix(lowered, prefix)); name != "" {
					return name
				}
			}
		}
	}
	// A bare class such as "go" or "python" is the language when nothing else in
	// the attribute says what it is.
	for _, field := range strings.Fields(value) {
		lowered := strings.ToLower(field)
		if !localLanguageClassNames[lowered] && localKnownLanguage(lowered) {
			return lowered
		}
	}
	return ""
}

// localKnownLanguage names the languages a highlighter class may hold bare. The
// list exists so a layout class ("line-numbers") is not read as the language,
// because a bare name only counts when it is one a sample is written in.
var localKnownLanguage = func(name string) bool {
	switch name {
	case "go", "golang", "python", "py", "javascript", "js", "typescript", "ts",
		"jsx", "tsx", "json", "yaml", "yml", "toml", "xml", "html", "css", "scss",
		"sass", "less", "sql", "bash", "sh", "shell", "zsh", "fish", "powershell",
		"ps1", "dockerfile", "docker", "makefile", "make", "cmake", "c", "cpp",
		"c++", "csharp", "c#", "cs", "java", "kotlin", "kt", "swift", "rust", "rs",
		"ruby", "rb", "php", "perl", "lua", "r", "scala", "elixir", "erlang",
		"haskell", "ocaml", "clojure", "dart", "julia", "zig", "nim", "v", "nix",
		"protobuf", "proto", "graphql", "diff", "patch", "ini", "conf", "nginx",
		"apache", "markdown", "md", "latex", "tex", "plaintext", "text", "console",
		"terminal", "vim", "emacs":
		return true
	}
	return false
}

// localCodeSpan writes inline code. A span holding a backtick is wrapped in one
// more backtick than the longest run inside it, which is the only way markdown
// keeps the backtick as code rather than as the end of the span.
func localCodeSpan(text string) string {
	longest := 0
	run := 0
	for _, r := range text {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
			continue
		}
		run = 0
	}
	if longest == 0 {
		return "`" + text + "`"
	}
	ticks := strings.Repeat("`", longest+1)
	// CommonMark trims one space from each end only when the span starts and ends
	// with one, so a span itself beginning or ending with a backtick needs the
	// spacing to keep that backtick inside the span.
	if strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") {
		return ticks + " " + text + " " + ticks
	}
	return ticks + text + ticks
}

// writeLocalEmphasis writes a subtree inside a markdown emphasis marker. The
// marker is trimmed off its own line breaks first, because a block element inside
// a span writes one and emphasis cannot cross one.
func writeLocalEmphasis(out *strings.Builder, node *html.Node, base *url.URL, link, marker string) {
	var inner strings.Builder
	writeLocalChildren(&inner, node, base, link)
	text := strings.TrimSpace(collapseLocalSpace(inner.String()))
	if text == "" {
		return
	}
	// The marker is written around the text only, and the spaces beside the
	// element stay outside it: markdown does not read "** text**" as emphasis.
	leading := ""
	if strings.HasPrefix(inner.String(), " ") {
		leading = " "
	}
	trailing := ""
	if strings.HasSuffix(inner.String(), " ") {
		trailing = " "
	}
	out.WriteString(leading + marker + text + marker + trailing)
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

// localHoldsBlockElement reports whether a node holds an element that starts a
// block. An anchor holding one is a card around an entry rather than a phrase
// inside a sentence, so its children are rendered as blocks.
func localHoldsBlockElement(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		switch child.Data {
		case "div", "section", "article", "header", "footer", "p",
			"h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "li", "table", "pre", "figure":
			return true
		}
	}
	return false
}
