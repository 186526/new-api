package request

import (
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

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
		// A code viewer that writes one element per line is a code sample held in
		// divs rather than in a pre. Rendering each div as a block put a blank line
		// between every line of the sample; the lines are joined into the one fenced
		// block the sample is.
		if localCodeLineContainer(node) {
			writeLocalCodeLines(out, node, base)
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
