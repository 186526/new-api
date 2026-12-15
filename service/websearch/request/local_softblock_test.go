package request

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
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
				`<h1>Sign in</h1><form><label>Email <input type="email" autocomplete="username"></label>` +
				`<label>Password <input type="password" autocomplete="current-password"></label>` +
				`<button type="submit">Sign in</button></form></main></body></html>`,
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

// Every rule refuses a page, so the shapes closest to a gate are the ones a rule
// must not fire on. Each case below is a page a real site serves as its document:
// a help page titled with the sign-in request, prose that quotes a gate's own
// sentence, and content that lives outside the text nodes.
func TestLocalFetchServesPagesThatMerelyLookLikeAGate(t *testing.T) {
	article := strings.Repeat("This paragraph belongs to the page itself. ", 12)
	style := `<style>` + strings.Repeat(".a{color:red}", 500) + `</style>`
	svg := `<svg viewBox="0 0 10 10">` + strings.Repeat(`<path d="M0 0 L10 10"/>`, 200) + `</svg>`
	cases := []struct {
		name string
		page string
	}{
		{
			name: "a help page titled with the sign-in request",
			page: `<html><body><h1>Sign in</h1><p>Open the dashboard, choose the workspace, ` +
				`and paste the code the CLI prints. The session lasts one day.</p>` +
				`<p><a href="/docs/cli">CLI reference</a></p></body></html>`,
		},
		{
			name: "a short page whose heading is a sign-in request",
			page: `<html><body><h1>Log in</h1>` +
				`<p>If your password stops working, reset it from the settings page.</p></body></html>`,
		},
		{
			name: "a CJK page whose heading is a sign-in request",
			page: `<html><body><h1>登录</h1><p>忘记密码时，可以在设置页面重置密码。</p></body></html>`,
		},
		{
			name: "a help page titled after login problems",
			page: `<html><body><h1>Login issues</h1>` +
				`<p>Reset your password from the settings page.</p></body></html>`,
		},
		{
			name: "a help page titled after sign-in errors",
			page: `<html><body><h1>Sign in errors</h1>` +
				`<p>Clear the cookie for this site and try again.</p></body></html>`,
		},
		{
			name: "a release note that says the service restarts in a moment",
			page: `<html><body><h1>v1.4.2</h1>` +
				`<p>Wait just a moment while the service restarts after the upgrade.</p></body></html>`,
		},
		{
			name: "a FAQ that quotes a WAF refusal",
			page: `<html><body><h1>FAQ</h1>` +
				`<p>Why does the API say "You have been blocked"? Your key was revoked.</p></body></html>`,
		},
		{
			name: "a deploy notice that says attention is required",
			page: `<html><body><h1>Deploy notice</h1>` +
				`<p>Attention required! Rotate the token before Friday.</p></body></html>`,
		},
		{
			name: "a page that quotes a gate phrase as inline code",
			page: `<html><body><h1>Messages</h1>` +
				`<p>Use the text <code>Sign in to continue</code> for the prompt.</p></body></html>`,
		},
		{
			name: "a short article inside inline styles and an inline svg",
			page: `<html><head><title>Notes</title>` + style + `</head><body>` + svg +
				`<article><h1>Notes</h1><p>` + article + `</p></article></body></html>`,
		},
		{
			name: "an image journal whose text is in alt attributes and captions",
			page: `<html><head><title>Journal</title></head><body><article><h1>Journal</h1>` +
				strings.Repeat(`<figure><img src="/ridge.jpg" alt="A pine ridge above the fog at dawn">`+
					`<figcaption>Morning light on the ridge</figcaption></figure>`, 40) +
				`</article></body></html>`,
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
			if strings.TrimSpace(string(upstream.Body)) == "" {
				t.Fatal("the page answered no content")
			}
		})
	}
}

// A login wall is a page asking for a credential, not a page titled after one.
// The two shapes differ by the field the document holds, which the rendering no
// longer carries, so the wall has to be told from the markup.
func TestLocalExtractTellsAWallFromAPageAboutSigningIn(t *testing.T) {
	wall := []byte(`<html><head><title>Sign in</title></head><body><main>` +
		`<h1>Sign in</h1><form action="/session"><label>Email <input type="email" autocomplete="username"></label>` +
		`<label>Password <input type="password" autocomplete="current-password"></label>` +
		`<button type="submit">Sign in</button></form></main></body></html>`)
	help := []byte(`<html><head><title>Sign in</title></head><body><main>` +
		`<h1>Sign in</h1><p>Open the dashboard, choose the workspace, and paste the code the CLI prints.</p></main></body></html>`)
	pageURL, err := url.Parse("https://example.test/sign-in")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := ExtractLocalHTML(wall, pageURL); err == nil {
		t.Fatal("a page holding a password field was served as the document")
	}
	page, err := ExtractLocalHTML(help, pageURL)
	if err != nil {
		t.Fatalf("a help page titled with the sign-in request was refused: %v", err)
	}
	if !strings.Contains(page.Content, "dashboard") {
		t.Fatalf("the help page answered %q", page.Content)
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

// A gate is not the page, so it must not become the cached answer either. Fetch
// stores an answer only when the read succeeded, so a second fetch of the same
// address reads the target again and is refused again. A gate that had reached
// the cache would come back on the second call as a 200 body holding the gate's
// own words, and that body would be billed as the page.
func TestLocalFetchRefusesAServedGateOnEveryRead(t *testing.T) {
	filler := strings.Repeat("function t(e){return e.split('').reverse().join('')} ", 400)
	gate := `<html><head><title>Just a moment...</title>` +
		`<script>` + filler + `</script></head><body>` +
		`<h1>Checking your browser before accessing example.test.</h1></body></html>`

	var reads atomic.Int32
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(gate))
	}))
	t.Cleanup(server.Close)

	requester := localRequesterFor(server)
	query := Query{URL: server.URL + "/gate"}
	for attempt := 1; attempt <= 2; attempt++ {
		upstream, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, query)
		if err == nil {
			t.Fatalf("fetch %d served the gate as a %d-byte page", attempt, len(upstream.Body))
		}
		if !errors.Is(err, abstract.ErrEmptyContent) {
			t.Fatalf("fetch %d: err = %v, want it to wrap %v", attempt, err, abstract.ErrEmptyContent)
		}
		if _, blocked := FetchBlocked(err); !blocked {
			t.Fatalf("fetch %d: the gate was not reported as blocked: %v", attempt, err)
		}
	}
	if got := reads.Load(); got != 2 {
		t.Fatalf("the target was read %d times, want 2: a cached gate answers the second fetch", got)
	}
}
