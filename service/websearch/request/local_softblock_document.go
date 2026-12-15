package request

import (
	"strings"
	"unicode"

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
	// prose: the letters of the page's own writing — its paragraphs and list items
	// outside every form, link, code sample and hidden subtree. A login wall writes
	// nothing beside its form, so the form is its content; a page that explains the
	// sign-in writes the explanation here and shows the field beside it.
	prose int
	// proseBeforeCredentialForm: the same letters, counted only up to the first
	// form that asks for a credential. A page that introduces its field writes the
	// introduction there; the wall puts the heading above the form and writes
	// nothing between them. The live github.com/login measures 0 (its only
	// paragraphs sit in the footer under the form), while the measured pages that
	// explain a sign-in measure 76 to 158.
	proseBeforeCredentialForm int
	// markers: the orchestration the edge loads into the answer it serves while it
	// decides about a visitor, and the widget a site embeds.
	markers localMarkupMarkers
}

// readLocalDocumentShape measures a parsed document. Hidden subtrees and code
// samples are skipped, because neither is what a visitor is asked to fill in or
// read as prose.
func readLocalDocumentShape(doc *html.Node) localDocumentShape {
	if doc == nil {
		return localDocumentShape{}
	}
	var shape localDocumentShape
	// reachedCredentialForm says whether the walk has passed a form that asks for a
	// credential. The prose before it is what tells a page that introduces its
	// field from a wall that shows the field alone.
	reachedCredentialForm := false
	var walk func(node *html.Node, blocked, prose bool)
	walk = func(node *html.Node, blocked, prose bool) {
		if node.Type == html.ElementNode {
			if localNodeHidden(node) || localSampleElement(node) {
				return
			}
			switch node.Data {
			case "script", "style":
				shape.payload += localTextBytes(node)
			case "input":
				// A wall's field sits inside its form, which is why the form does not
				// block this one reading.
				if localInputAsksForCredential(node) {
					shape.credential = true
				}
			case "form":
				if !blocked && localFormAsksForCredential(node) {
					reachedCredentialForm = true
				}
				blocked = true
			case "svg", "noscript", "a":
				blocked = true
			case "p", "li":
				prose = true
			}
		}
		if node.Type == html.TextNode && prose && !blocked {
			letters := localLetters(node.Data)
			shape.prose += letters
			if !reachedCredentialForm {
				shape.proseBeforeCredentialForm += letters
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child, blocked, prose)
		}
	}
	walk(doc, false, false)
	shape.markers = readLocalMarkupMarkers(doc)
	return shape
}

// localFormAsksForCredential reports whether a form holds a field a visitor
// enters a credential into.
func localFormAsksForCredential(form *html.Node) bool {
	var walk func(node *html.Node) bool
	walk = func(node *html.Node) bool {
		if node.Type == html.ElementNode {
			if localNodeHidden(node) || localSampleElement(node) {
				return false
			}
			if node.Data == "input" && localInputAsksForCredential(node) {
				return true
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if walk(child) {
				return true
			}
		}
		return false
	}
	return walk(form)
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

// localMarkupMarkers is what the document's markup carries: the orchestration of
// the answer an edge serves while it decides about a visitor, and the widget a
// site embeds.
type localMarkupMarkers struct {
	// orchestration names the edge whose challenge program the markup carries, or
	// is empty when it carries none.
	orchestration string
	// turnstile: the markup embeds a Turnstile widget.
	turnstile bool
}

// The two orchestrations the rules name. Each is measured on the answer its edge
// serves while it decides, and on no page the edge serves after that.
const (
	localOrchestrationCloudflare = "cloudflare"
	localOrchestrationAnubis     = "anubis"
)

// readLocalMarkupMarkers reads the marker sets from a parsed document, once. The
// markers are not read from the raw bytes: an article that teaches the challenge
// quotes it, and a measured scraping guide (216,682 bytes) carries nine
// `_cf_chl_opt` occurrences, every one inside `<pre>` or `<code>`, so matching the
// bytes refused a page of prose. A code sample and the address of a link are
// skipped instead — the same guide links the orchestration script from its prose —
// while a `<script>` element's text and attributes stay, because that is where the
// answer an edge serves carries the orchestration. The script that challenges the
// visitor is exactly what the extractor drops, so the document, not the rendering,
// is what these are read from.
func readLocalMarkupMarkers(doc *html.Node) localMarkupMarkers {
	text := strings.ToLower(localMarkerText(doc))
	var markers localMarkupMarkers
	switch {
	case localHoldsAnyMarker(text, localChallengeMarkers):
		markers.orchestration = localOrchestrationCloudflare
	case localHoldsAnyMarker(text, localAnubisChallengeMarkers):
		markers.orchestration = localOrchestrationAnubis
	}
	markers.turnstile = localHoldsAnyMarker(text, localScoredChallengeMarkers)
	return markers
}

// localHoldsAnyMarker reports whether the read text contains one of the markers.
// The text is already lowercased, so a marker is written in lower case.
func localHoldsAnyMarker(text string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// localMarkerText joins what a document says through its markup: every text node,
// and every attribute value except a link's address. A code sample's subtree is
// left out whole, since a page that teaches the challenge writes it there.
func localMarkerText(doc *html.Node) string {
	if doc == nil {
		return ""
	}
	var out strings.Builder
	var walk func(node *html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && localSampleElement(node) {
			return
		}
		switch node.Type {
		case html.TextNode:
			out.WriteString(node.Data)
		case html.ElementNode:
			for _, attr := range node.Attr {
				// A link's address is where the reader is sent, not what the page
				// says: the measured guide links the orchestration script from a
				// sentence about it.
				if node.Data == "a" && attr.Key == "href" {
					continue
				}
				out.WriteString(attr.Val)
				out.WriteByte('\n')
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return out.String()
}

// localLetters is how many letters and digits a text node holds, which is what
// every measured bound in the soft-block rules counts.
func localLetters(text string) int {
	count := 0
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			count++
		}
	}
	return count
}
