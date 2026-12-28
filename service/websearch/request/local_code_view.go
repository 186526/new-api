package request

import (
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// An incomplete view is evidence for a raw download, never a complete source file.
type localFileView struct {
	block      *html.Node
	name       string
	language   string
	source     string
	incomplete bool
}

func detectLocalFileView(doc *html.Node, address *url.URL) (localFileView, bool) {
	root := findFirstLocalNode(doc, "body")
	if root == nil {
		return localFileView{}, false
	}
	scan := fileViewScan{}
	var segment string
	if address != nil && address.Path != "" && !strings.HasSuffix(address.Path, "/") {
		segment = path.Base(address.Path)
		scan.name = localViewFilename(segment)
	}
	scan.visit(root)
	if scan.rejected {
		return localFileView{}, false
	}
	if scan.name == "" {
		scan.name = localViewLabel(localDocumentTitle(doc, address))
	}
	// A download action by itself can belong to a landing page.
	if scan.block == nil && scan.name == "" && !scan.incomplete {
		return localFileView{}, false
	}
	if scan.name == "" && scan.raw {
		scan.name = segment
	}
	if scan.block == nil {
		return localFileView{name: scan.name, incomplete: true}, scan.raw && scan.name != ""
	}
	language := localCodeLanguage(scan.block)
	if scan.name == "" {
		hint := localFileLanguage(localFileView{source: scan.text, language: language}, "")
		if hint == "" && (scan.numbers.count < 2 || scan.numbers.gap) {
			return localFileView{}, false
		}
		scan.name = segment
	}
	if scan.numbers.count > 0 && scan.numbers.count > strings.Count(scan.text, "\n")+1 {
		scan.incomplete = true
	}
	return localFileView{
		block: scan.block, name: scan.name, language: language, source: scan.text,
		incomplete: scan.incomplete || scan.numbers.gap || localFilePlaceholder(scan.text),
	}, true
}

// A file viewer has a single code area and file metadata. Article paragraphs,
// a second sample or a comparison must stay with the ordinary Markdown reader.
type fileViewScan struct {
	name       string
	block      *html.Node
	text       string
	numbers    fileLineNumbers
	incomplete bool
	raw        bool
	rejected   bool
}

func localViewLabel(label string) string {
	name := localViewFilename(label)
	if strings.IndexFunc(name, unicode.IsSpace) >= 0 {
		return ""
	}
	return name
}

func localViewFilename(label string) string {
	label = strings.TrimSpace(label)
	if len(label) == 0 || len(label) > maxPagedTitleChars {
		return ""
	}
	name := path.Base(label)
	switch localSourceExtension(name) {
	case ".html", ".htm":
		name = strings.TrimSuffix(name, path.Ext(name))
	}
	if strings.IndexFunc(localSourceExtension(name), unicode.IsLetter) < 0 || strings.ContainsAny(name, "\t\n\r") {
		return ""
	}
	return name
}

func (scan *fileViewScan) visit(node *html.Node) {
	if scan.rejected {
		return
	}
	if node.Type == html.TextNode {
		scan.readLabel(node)
		return
	}
	if node.Type != html.ElementNode || localNodeHidden(node) {
		return
	}
	if scan.skipChrome(node) {
		return
	}
	if localFileDiff(node) {
		scan.rejected = true
		return
	}
	if localFilePartial(node) {
		scan.incomplete = true
	}
	switch node.Data {
	case "a":
		scan.raw = scan.raw || localRawAnchor(node)
		if number := localFilePrefix(node); number > 0 {
			scan.numbers.add(number)
		} else if node.Parent.Data == "td" || node.Parent.Data == "li" {
			scan.rejected = localFileListingLink(node)
		}
		return
	case "h1", "h2", "h3":
		if name := localViewLabel(localNodeText(node)); name != "" {
			// A generic viewer endpoint can have its own extension.
			ext := localSourceExtension(name)
			if scan.name == "" || node.Data == "h1" && (localSourceLanguages[ext] != "" || localMarkdownExtensions[ext]) {
				scan.name = name
			}
		} else if node.Data != "h1" || localInsideArticle(node) {
			scan.rejected = true
		}
		return
	case "select", "textarea":
		return
	}
	if scan.readArea(node) {
		return
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		scan.visit(child)
	}
}

func (scan *fileViewScan) skipChrome(node *html.Node) bool {
	if node.Data != "header" && node.Data != "div" && node.Data != "section" {
		return droppedElements[node.Data]
	}
	if node.Data != "header" && !localChromeNamed(node) {
		return false
	}
	for child := range node.Descendants() {
		if localRawAnchor(child) && !localNodeHidden(child) {
			scan.raw = true
			break
		}
	}
	return true
}

func localFileListingLink(node *html.Node) bool {
	href := localAttrValue(node, "href")
	return href != "" && !strings.HasPrefix(href, "#") && !strings.HasSuffix(href, "/") && localViewFilename(localNodeText(node)) != ""
}

func (scan *fileViewScan) readLabel(node *html.Node) {
	text := strings.TrimSpace(node.Data)
	if text == "" || text == scan.name {
		return
	}
	if localFilePlaceholder(text) {
		if strings.HasPrefix(strings.ToLower(text), "loading") {
			scan.incomplete = true
		}
		return
	}
	fields := strings.Fields(text)
	for index, field := range fields {
		if index > 0 && (field == "lines" || field == "loc") && strings.IndexFunc(fields[index-1], unicode.IsDigit) >= 0 {
			return
		}
	}
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		switch parent.Data {
		case "p", "li", "article", "blockquote":
			scan.rejected = true
			return
		case "div", "main", "body":
			scan.rejected = len(fields) >= 4 || strings.ContainsAny(text, "。！？")
			return
		case "td", "th":
			return
		}
	}
}

func localFilePlaceholder(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "", "loading", "loading...", "loading…", "loading file...", "loading code...", "file truncated", "show more", "…", "...":
		return true
	}
	return false
}

func localFileDiff(node *html.Node) bool {
	classes := strings.Fields(strings.ToLower(localAttrValue(node, "class")))
	return slices.Contains(classes, "diff") || slices.Contains(classes, "diff-table") || slices.Contains(classes, "language-diff")
}

func localFilePartial(node *html.Node) bool {
	for _, key := range []string{"aria-busy", "data-truncated", "data-folded"} {
		if value, present := localAttrValuePresent(node, key); present && value != "false" {
			return true
		}
	}
	for _, class := range strings.Fields(localAttrValue(node, "class")) {
		switch class {
		case "truncated", "folded", "collapsed-lines", "line-fold", "expand-lines":
			return true
		}
	}
	return false
}

// localCodeLineContainer reports whether an element holds a code sample laid out
// one element per line, which is how a code viewer renders a file outside a pre.
//
// GitHub's file view writes each line as a div carrying `id="LC<n>"`, and the
// rows sit inside a container of their own; rendering that as blocks put a blank
// line between every line of the sample. The rule reads the convention the
// viewer writes — a line id, or a class naming the line container — rather than
// the page, and it is asked only of an element outside a pre, where a line
// element is already handled.
func localCodeLineContainer(node *html.Node) bool {
	if node.Type != html.ElementNode || node.Data == "pre" || node.Data == "code" {
		return false
	}
	if localInsideCodeSample(node) {
		return false
	}
	if localNamedCodeLines(node) {
		return true
	}
	lines := 0
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if !localCodeLineElement(child) {
			return false
		}
		lines++
	}
	return lines >= 2
}

// localNamedCodeLines reports whether an element names itself a container of
// code lines.
func localNamedCodeLines(node *html.Node) bool {
	for _, field := range strings.Fields(strings.ToLower(localAttrValue(node, "class"))) {
		switch field {
		case "react-code-lines", "code-lines", "blob-code-lines":
			return true
		}
	}
	return false
}

// localCodeLineElement reports whether an element is one line of a sample: a
// source line id, or a class the viewer writes per line.
func localCodeLineElement(node *html.Node) bool {
	if id := localAttrValue(node, "id"); id != "" && (strings.HasPrefix(id, "LC") || strings.HasPrefix(id, "line-")) {
		return true
	}
	for _, field := range strings.Fields(strings.ToLower(localAttrValue(node, "class"))) {
		switch field {
		case "react-code-line-contents", "react-file-line", "code-line", "blob-code":
			return true
		}
	}
	return false
}

// writeLocalCodeLines writes a viewer's line elements as one fenced block. Each
// line keeps its indentation, because that is the sample; the line numbers are
// not part of it and are not read.
func writeLocalCodeLines(out *strings.Builder, node *html.Node) {
	var lines []string
	var collect func(*html.Node)
	collect = func(current *html.Node) {
		if localLineNumberCell(current) {
			return
		}
		if current.Type == html.ElementNode && localCodeLineElement(current) {
			lines = append(lines, strings.TrimRight(localRawText(current), " \t"))
			return
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			collect(child)
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		collect(child)
	}
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return
	}
	code := strings.Join(lines, "\n")
	fence := localCodeFence(code)
	ensureLocalBlankLine(out)
	out.WriteString(fence)
	out.WriteString(localCodeLanguage(node))
	out.WriteByte('\n')
	out.WriteString(code)
	out.WriteByte('\n')
	out.WriteString(fence)
	ensureLocalBlankLine(out)
}
