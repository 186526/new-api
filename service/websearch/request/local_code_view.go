package request

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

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
func writeLocalCodeLines(out *strings.Builder, node *html.Node, base *url.URL) {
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
	out.WriteString(fence + localCodeLanguage(node) + "\n")
	out.WriteString(code)
	out.WriteString("\n" + fence)
	ensureLocalBlankLine(out)
}
