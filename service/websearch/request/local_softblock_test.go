package request

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
)

// serveGatePage answers one page with the given status and content type, which
// is what a recorded capture does and what a target that refuses this fetch
// returns.
func serveGatePage(t *testing.T, status int, contentType, page string) (localRequester, string, func()) {
	t.Helper()
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(page))
	}))
	return localRequesterFor(server), server.URL, server.Close
}

// A 200 challenge is a gate, not the page. Every rule below detects a different
// shape of the same answer: the gate's own sentence, a login wall whose only
// heading asks for a credential, and a caption wrapped in a script payload.
func TestLocalFetchReportsAGateAsBlockedContent(t *testing.T) {
	filler := strings.Repeat("function t(e){return e.split('').reverse().join('')} ", 400)
	cases := []struct {
		name string
		page string
	}{
		{
			name: "cloudflare interstitial",
			page: `<html><head><title>Just a moment...</title>` +
				`<script>` + filler + `</script></head><body>` +
				`<h1>Checking your browser before accessing example.test.</h1></body></html>`,
		},
		{
			name: "login wall",
			page: `<html><head><title>Sign in</title></head><body><main>` +
				`<h1>Sign in</h1><p>Email</p><p>Password</p></main></body></html>`,
		},
		{
			name: "domestic waf",
			page: `<html><head><title>安全验证</title>` +
				`<script>` + filler + `</script></head><body>` +
				`<div>环境异常，请完成验证</div></body></html>`,
		},
		{
			name: "caption under a script payload",
			page: `<html><head><title>nowsecure.nl</title>` +
				`<style>` + strings.Repeat("body{margin:0}", 600) + `</style></head>` +
				`<body><main><h2>NOWSECURE</h2><h3>by nodriver</h3></main>` +
				`<script>` + filler + `</script></body></html>`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", testCase.page)
			defer closeServer()

			_, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
			if err == nil {
				t.Fatal("a 200 gate was served as the page")
			}
			// The answer is an empty page rather than a gateway fault, so the
			// caller that releases the reservation for an empty page still does.
			if !errors.Is(err, abstract.ErrEmptyContent) {
				t.Fatalf("err = %v, want it to wrap %v", err, abstract.ErrEmptyContent)
			}
			reason, blocked := FetchBlocked(err)
			if !blocked || strings.TrimSpace(reason) == "" {
				t.Fatalf("the refusal names no reason: blocked=%v reason=%q", blocked, reason)
			}
			// The gate's own words must not travel as the report either.
			if strings.Contains(reason, filler[:20]) || strings.Contains(reason, "function t(e)") {
				t.Fatalf("the reason carries the page's script: %q", reason)
			}
		})
	}
}

// The gate phrase is the page's own sentence, not the page's subject. A
// documentation page that quotes a challenge inside a code sample is content,
// and a page that says "sign in" above prose of its own is a page with a link.
func TestLocalFetchKeepsAPageThatQuotesAGate(t *testing.T) {
	prose := strings.Repeat("The gateway answers a challenge with its own interstitial page. ", 30)
	cases := []struct {
		name string
		page string
	}{
		{
			name: "a challenge quoted in a code sample",
			page: `<html><body><article><h1>How Cloudflare challenges work</h1>` +
				`<p>` + prose + `</p>` +
				"<pre><code>HTTP/1.1 200 OK\n&lt;h1&gt;Just a moment...&lt;/h1&gt;\n</code></pre>" +
				`</article></body></html>`,
		},
		{
			name: "a sign-in heading above an article",
			page: `<html><body><article><h1>Sign in</h1><p>` + prose + `</p>` +
				`<p>` + prose + `</p></article></body></html>`,
		},
		{
			name: "a short page with little markup",
			page: `<html><body><article><h1>Changelog</h1>` +
				`<p>Version 1.2 fixes the fetch timeout.</p></article></body></html>`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", testCase.page)
			defer closeServer()

			upstream, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
			if err != nil {
				t.Fatalf("an ordinary page was refused: %v", err)
			}
			if _, blocked := FetchBlocked(err); blocked {
				t.Fatal("an ordinary page was reported as blocked")
			}
			if strings.TrimSpace(string(upstream.Body)) == "" {
				t.Fatal("the page answered no content")
			}
		})
	}
}

// A target that answers non-2xx reports that status, and the status survives the
// error the cache and the relay layers wrap it in. It is the answer a fetch
// contract relays to the model, so it has to read as the target's refusal.
func TestLocalFetchReportsTheTargetStatus(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(fmt.Sprintf("%d", status), func(t *testing.T) {
			requester, target, closeServer := serveGatePage(t, status, "text/html; charset=utf-8",
				`<html><body><h1>Not here</h1></body></html>`)
			defer closeServer()

			_, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
			if err == nil {
				t.Fatalf("a %d target answered content", status)
			}
			got, answered := FetchAnswerStatus(err)
			if !answered || got != status {
				t.Fatalf("status = %d (answered %v), want %d", got, answered, status)
			}
			if reason, blocked := FetchBlocked(err); blocked {
				t.Fatalf("an HTTP refusal was reported as a gate: %q", reason)
			}
		})
	}
}

// A guard placed only on a test helper is not a guard: the exported part of the
// local fetch is what Fetch calls, so the file pins that part directly. The body
// below is the recorded Turnstile gate in miniature: one caption under a large
// script payload.
func TestLocalExtractRefusesTheRecordedGateShape(t *testing.T) {
	gate := []byte(`<html><head><title>nowsecure.nl</title>` +
		`<style>` + strings.Repeat(".content{position:relative;display:grid}", 400) + `</style></head>` +
		`<body><main><h2>NOWSECURE</h2><h3>by nodriver</h3>` +
		`<div class="cf-turnstile" data-sitekey="3x00000000000000000000FF"></div></main>` +
		`<script>` + strings.Repeat("!function(t,e){e(t.window)}(this,function(e){});", 500) + `</script>` +
		`</body></html>`)
	pageURL, err := url.Parse("https://nowsecure.nl/")
	if err != nil {
		t.Fatal(err)
	}

	page, err := ExtractLocalHTML(gate, pageURL)
	if err == nil {
		t.Fatalf("the extractor served the gate as a %d-character page", len(page.Content))
	}
	if !errors.Is(err, abstract.ErrEmptyContent) {
		t.Fatalf("err = %v, want it to wrap %v", err, abstract.ErrEmptyContent)
	}
	// The gate's words and its script name must not reach the answer or the report.
	for _, leaked := range []string{"NOWSECURE", "nodriver", "cf-turnstile", "!function"} {
		if strings.Contains(err.Error(), leaked) {
			t.Fatalf("the rejection carries %q: %v", leaked, err)
		}
	}
}

// A page that answers 200 with content is served, which is the other half of the
// guard: a detector that refuses everything would pass the test above.
func TestLocalExtractServesAnOrdinaryPage(t *testing.T) {
	page := []byte(`<html><head><title>An article</title></head><body><article>` +
		`<h1>An article</h1><p>` + strings.Repeat("This is the body of the page. ", 40) + `</p>` +
		`</article></body></html>`)
	pageURL, err := url.Parse("https://example.test/article")
	if err != nil {
		t.Fatal(err)
	}

	got, err := ExtractLocalHTML(page, pageURL)
	if err != nil {
		t.Fatalf("an ordinary page was refused: %v", err)
	}
	if got.Title != "An article" || !strings.Contains(got.Content, "This is the body of the page.") {
		t.Fatalf("page = %+v, want the article", got)
	}
}
func localFetchCacheKey(target string) string {
	limit := websearch_setting.Get().LocalFetchMaxBytes
	return CacheKeyFor(websearch_setting.ProviderLocal, fmt.Sprintf("%d\x00%s", limit, strings.TrimSpace(target)))
}

// The cache key separates the pages a fetch must not confuse, and today it
// separates two addresses that differ only by their fragment. The fragment names
// a place inside one document, so the browser sends the same request for both and
// the target answers the same bytes twice: the second read is the first one's
// page. Dropping it is the cache-key change M89 owns; until it lands this test
// pins the current shape so a later edit cannot silently widen or narrow it.
func TestLocalFetchCacheKeyShape(t *testing.T) {
	page := localFetchCacheKey("https://example.test/page")

	if got := localFetchCacheKey("  https://example.test/page  "); got != page {
		t.Fatal("surrounding whitespace changed the key")
	}
	if got := localFetchCacheKey("https://example.test/other"); got == page {
		t.Fatal("two different pages produced the same key")
	}
	if got := localFetchCacheKey("https://example.test/page#section"); got == page {
		t.Fatal("the fragment is dropped already; delete this case and record the new shape")
	}
}
