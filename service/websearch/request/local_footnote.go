package request

import (
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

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
