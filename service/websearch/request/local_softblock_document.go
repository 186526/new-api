package request

import (
	"bytes"
	"strings"

	"golang.org/x/net/html"
)

// localDocumentShape is what a page's markup says about itself, read from the
// document before the extractor prunes any chrome. It is the evidence the
// soft-block score uses that the rendering cannot carry: the extractor drops
// `<form>` as chrome, and it chooses one container, so a hidden dialog or a
// tutorial's sample form is gone by the time the page is text.
type localDocumentShape struct {
	// credential: a visible password field. A field inside a hidden subtree or a
	// code sample is neither shown to the reader nor filled by them.
	credential bool
	// payload: the bytes inside `<script>` and `<style>`. A gate is a challenge
	// program wrapped around a caption; a page whose text is in its labels has
	// markup in attributes instead, which is not payload.
	payload int
}

// readLocalDocumentShape measures a parsed document. Hidden subtrees and code
// samples are skipped, because neither is what a visitor is asked to fill in or
// read as prose.
func readLocalDocumentShape(doc *html.Node) localDocumentShape {
	if doc == nil {
		return localDocumentShape{}
	}
	var shape localDocumentShape
	var walk func(node *html.Node, hidden bool)
	walk = func(node *html.Node, hidden bool) {
		if node.Type == html.ElementNode {
			if localNodeHidden(node) || localSampleElement(node) {
				return
			}
			switch node.Data {
			case "script", "style":
				shape.payload += localTextBytes(node)
			case "input":
				if !hidden && localInputAsksForCredential(node) {
					shape.credential = true
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child, hidden)
		}
	}
	walk(doc, false)
	return shape
}

// payloadShareOf reports the share of markup that the page's scripts and styles
// hold.
func payloadShareOf(shape localDocumentShape, markup int) float64 {
	if markup == 0 {
		return 0
	}
	return float64(shape.payload) / float64(markup)
}

// localTextBytes is the size of the text a node holds.
func localTextBytes(node *html.Node) int {
	total := 0
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.TextNode {
			total += len(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return total
}

// localSampleElement reports whether a node holds a code sample rather than the
// page's own content. A tutorial teaches a login form by showing one, and the
// `<input>` inside its `<pre>` is not a field the reader can fill.
func localSampleElement(node *html.Node) bool {
	switch node.Data {
	case "pre", "code", "textarea", "template":
		return true
	}
	return false
}

// localInputAsksForCredential reports whether an input element is where a
// credential is entered: a password field, or a field a browser fills from the
// credential store.
func localInputAsksForCredential(node *html.Node) bool {
	if strings.EqualFold(strings.TrimSpace(localAttrValue(node, "type")), "password") {
		return true
	}
	for _, token := range strings.Fields(strings.ToLower(localAttrValue(node, "autocomplete"))) {
		switch token {
		case "current-password", "new-password", "one-time-code":
			return true
		}
	}
	return false
}

// localHoldsChallengePayload reports whether the markup carries Cloudflare's
// challenge artifacts. The markers are matched against the raw bytes rather than
// the rendering, because the script that challenges the visitor is exactly what
// the extractor drops.
func localHoldsChallengePayload(markup []byte) bool {
	return localHoldsAnyMarker(markup, localChallengeMarkers)
}

// localHoldsScoredChallengeMarker reports whether the markup embeds a Turnstile
// widget, which is one finding of the score rather than a verdict.
func localHoldsScoredChallengeMarker(markup []byte) bool {
	return localHoldsAnyMarker(markup, localScoredChallengeMarkers)
}

func localHoldsAnyMarker(markup []byte, markers []string) bool {
	lowered := bytes.ToLower(markup)
	for _, marker := range markers {
		if bytes.Contains(lowered, []byte(marker)) {
			return true
		}
	}
	return false
}
