package request

import (
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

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

var whitespaceRun = regexp.MustCompile(`[ \t\f\v]+`)

var blankLineRun = regexp.MustCompile(`\n{3,}`)

// localRuneLength reports the characters a text node holds, with the leading and
// trailing whitespace the source left around it discounted. It is the unit every
// density and length threshold across the extractor's files is stated in.
func localRuneLength(text string) int {
	return utf8.RuneCountInString(strings.TrimSpace(text))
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
