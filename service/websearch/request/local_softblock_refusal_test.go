package request

import (
	"net/url"
	"strings"
	"testing"
)

// A refusal page is an answer the edge served in place of the document. It writes
// one ordinary sentence under a heading that looks like any other, so the score
// that reads a page's own writing fires nothing: the sentence keeps too many
// letters for gateWordsOnly, the heading turns structureless off, and the phrase
// is not in the title the way a gate's is. The two shapes below are the ones the
// rule reads instead.
//
// The controls are the pages that write the same words as their subject. A help
// page about permission errors and a documentation page that quotes the refusal
// both carry the sentence, and both have to be served: telling a refusal from a
// page about one is the whole difficulty, and the title is where it is decided.
func TestLocalFetchReadsARefusalFromItsTitleAndReference(t *testing.T) {
	refusals := []struct {
		name   string
		page   string
		reason string
	}{
		{
			name: "akamai denial",
			page: `<html><head><title>Access Denied</title></head><body>` +
				`<h1>Access Denied</h1>` +
				`<p>You don't have permission to access "http://www.example.test/" on this server.</p>` +
				`<p>Reference #18.add4ce17.1797340327.53a42678</p></body></html>`,
			reason: "refusal",
		},
		{
			name: "cloudflare 1020",
			page: `<html><head><title>Attention Required! | Cloudflare</title></head><body>` +
				`<h1>Sorry, you have been blocked</h1>` +
				`<p>You are unable to access example.test</p>` +
				`<p>Cloudflare Ray ID: 8f2a05b1ce9d7a41</p></body></html>`,
			reason: "refusal",
		},
		{
			name: "dgp style waf",
			page: `<html><head><title>Request blocked</title></head><body>` +
				`<p>This request was blocked by the Web Application Firewall.</p>` +
				`<p>Request ID: 1234567890</p></body></html>`,
			reason: "refusal",
		},
		{
			name: "anubis proof of work",
			page: `<html><head><title>Making sure you're not a bot!</title></head><body>` +
				`<h1>Making sure you're not a bot!</h1>` +
				`<p>We are checking your browser before letting you through.</p>` +
				`<script id="anubis_challenge" type="application/json">{}</script></body></html>`,
			reason: "Anubis",
		},
	}
	for _, refusal := range refusals {
		t.Run(refusal.name, func(t *testing.T) {
			_, err := extractLocalHTML([]byte(refusal.page), mustParseTestURL(t, "https://example.test/"))
			if err == nil {
				t.Fatalf("the refusal was served as the document:\n%.300s", refusal.page)
			}
			reason, blocked := FetchBlocked(err)
			if !blocked {
				t.Fatalf("err = %v, want a blocked answer", err)
			}
			if !strings.Contains(reason, refusal.reason) {
				t.Fatalf("the refusal does not name %q: %q", refusal.reason, reason)
			}
		})
	}

	served := []struct{ name, page string }{
		{
			name: "a help page about permission errors",
			page: `<html><head><title>Fix permission errors</title></head><body>` +
				`<article><h1>Fix permission errors</h1>` +
				`<p>If the server answers "You don't have permission to access this folder", check the ` +
				`folder's ACL and the account the service runs under.</p>` +
				`<p>Then retry the upload.</p></article></body></html>`,
		},
		{
			name: "a documentation page that quotes the refusal",
			page: `<html><head><title>Understanding Access Denied errors</title></head><body>` +
				`<article><h1>Understanding Access Denied</h1>` +
				`<p>The server answers Access Denied when the ACL refuses the request.</p>` +
				`<p>A Reference number in the footer lets support trace the request.</p>` +
				`</article></body></html>`,
		},
		{
			name: "an ordinary article",
			page: `<html><head><title>How CDNs work</title></head><body>` +
				`<article><h1>How CDNs work</h1>` +
				`<p>An edge answers from the location nearest the visitor.</p>` +
				`<p>The origin keeps the canonical copy.</p></article></body></html>`,
		},
	}
	for _, page := range served {
		t.Run(page.name, func(t *testing.T) {
			extracted, err := extractLocalHTML([]byte(page.page), mustParseTestURL(t, "https://example.test/"))
			if err != nil {
				t.Fatalf("a page that writes about a refusal was refused: %v", err)
			}
			if len([]rune(extracted.Content)) < 40 {
				t.Fatalf("the page rendered %d characters, so it is not the shape this case is about",
					len([]rune(extracted.Content)))
			}
		})
	}
}

// The two halves are each load-bearing. A refusal title with no identifier is a
// page about the refusal, and an identifier under an ordinary title is a page that
// quotes one, so removing either list has to redden this test.
func TestLocalFetchRefusalRuleNeedsBothHalves(t *testing.T) {
	const refusal = `<html><head><title>Access Denied</title></head><body>` +
		`<h1>Access Denied</h1>` +
		`<p>You don't have permission to access this server.</p>` +
		`<p>Reference #18.add4ce17</p></body></html>`
	if _, err := extractLocalHTML([]byte(refusal), mustParseTestURL(t, "https://example.test/")); err == nil {
		t.Fatal("the refusal was served, so the rule does not fire on its own shape")
	}

	const titled = `<html><head><title>Access Denied</title></head><body>` +
		`<h1>Access Denied</h1>` +
		`<p>You don't have permission to access this server.</p>` +
		`<p>Ask the owner to grant your account access, then reload the page.</p></body></html>`
	if _, err := extractLocalHTML([]byte(titled), mustParseTestURL(t, "https://example.test/")); err != nil {
		t.Fatalf("a refusal title without an identifier was refused: %v", err)
	}

	const quoted = `<html><head><title>Troubleshooting CDN errors</title></head><body>` +
		`<article><h1>Troubleshooting CDN errors</h1>` +
		`<p>When the edge blocks you it shows a Reference number such as Reference #18.add4ce17.</p>` +
		`<p>Read the number to support and they can trace it.</p></article></body></html>`
	if _, err := extractLocalHTML([]byte(quoted), mustParseTestURL(t, "https://example.test/")); err != nil {
		t.Fatalf("a page quoting an identifier under its own title was refused: %v", err)
	}
}

func mustParseTestURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return parsed
}
