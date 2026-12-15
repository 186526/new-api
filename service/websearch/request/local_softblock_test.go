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

	"golang.org/x/net/html"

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

// localGateFiller is the script payload a challenge page carries around its
// caption. It is large enough that any rule weighing markup against text would
// fire on it alone, which is the point: none of the shapes below may be caught by
// one signal, and the payload is the signal every one of them has.
func localGateFiller() string {
	return strings.Repeat("function t(e){return e.split('').reverse().join('')} ", 110)
}

// localCloudflareLoader is the detector script Cloudflare injects into every page
// a site serves through it. It is on the real pages measured (discord.com, a
// Minecraft server list, a twelve-word note) and on the interstitials, so it says
// nothing about which of the two a response is.
func localCloudflareLoader() string {
	return `<script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js?ray=a6a517d45bd61483"></script>`
}

// localCloudflareInterstitial is what the answer Cloudflare serves while it
// decides about a visitor loads, and it is what the real pages do not: the option
// blob the orchestration reads and the `chl_page` script it runs. The three
// interstitials measured (stackoverflow.com, medium.com and a private host) carry
// both; the three documents measured carry neither.
func localCloudflareInterstitial() string {
	return `<script>window._cf_chl_opt = {cFPWv: 'b',cType: 'managed'};</script>` +
		`<script src="/cdn-cgi/challenge-platform/h/b/orchestrate/chl_page/v1?ray=a6a517e348519c94"></script>`
}

// A 200 answer that is a gate must be refused, and each shape below is one a real
// edge serves. The name of each case says which previous attempt at this rule
// served it, so a regression reads as the shape it broke rather than as a test
// name.
//
// Two of them are refused by the challenge marker alone — the Turnstile
// interstitial and Cloudflare's 1020 page carry the orchestration of the answer
// the edge serves — and the rest are refused by two findings agreeing: the 4 KB
// gate is 78% style and says nothing but the phrase, and a login wall is its field
// under its heading.
func TestLocalFetchReportsAGateAsBlockedContent(t *testing.T) {
	style := strings.Repeat(".content{position:relative;display:grid}", 400)
	filler := localGateFiller()
	cases := []struct {
		name string
		why  string
		page string
	}{
		{
			name: "cloudflare interstitial with a footer link",
			why: "a wall or gate carrying one footer link must still be refused: the link " +
				"appendix writes a heading of its own, and counting headings over the " +
				"finished page read that heading as a second one",
			page: `<html><head><title>Just a moment...</title>` +
				`<script>` + filler + `</script></head><body>` +
				`<h1>Checking your browser before accessing example.test.</h1>` +
				`<footer><a href="/contact">Contact</a></footer></body></html>`,
		},
		{
			name: "turnstile interstitial that names itself in a paragraph",
			why: "Cloudflare's current interstitial writes its sentence in the body rather " +
				"than in the title, and renders 175 characters: a rule that needs the phrase " +
				"in the heading, or a page under 400 characters, served and billed it",
			page: `<html><head><title>Just a moment...</title>` +
				`<script src="/cdn-cgi/challenge-platform/h/b/orchestrate/jsch/v1"></script></head>` +
				`<body><main><h1>Verifying you are human. This may take a few seconds.</h1>` +
				`<p>example.test needs to review the security of your connection before proceeding.</p>` +
				`<div id="challenge-stage"><div class="cf-turnstile" data-sitekey="0x4AAAAAAAAjq6WYeRDKmebM"></div></div>` +
				`</main><footer>Performance &amp; security by Cloudflare</footer>` +
				`<script>window._cf_chl_opt={cvId:"3",cType:"managed"};` + filler + `</script></body></html>`,
		},
		{
			name: "cloudflare 1020 block page with its paragraph",
			why: "the 1020 page renders 436 characters and says \"you have been blocked\" in " +
				"its heading: a 400-character bound served it, and the paragraph is the page " +
				"a domestic WAF writes too",
			page: `<html><head><title>Attention Required! | Cloudflare</title></head><body><main>` +
				`<h1>Sorry, you have been blocked</h1>` +
				`<p>You are unable to access example.test because this site is using a security service ` +
				`to protect itself from online attacks. The action you just performed triggered the ` +
				`security solution. There are several actions that could trigger this block including ` +
				`submitting a certain word or phrase, a SQL command or malformed data.</p>` +
				`<p>Cloudflare Ray ID: 8f2a05b1ce9d7a41 &bull; Your IP: 203.0.113.7</p>` +
				`</main><script src="/cdn-cgi/challenge-platform/h/b/orchestrate/jsch/v1"></script></body></html>`,
		},
		{
			name: "gate under 8 KiB of markup",
			why: "a 4.7 KB gate is real: a markup floor of 8 KiB meant no rule could fire on " +
				"it, so the caption was served as the page. Its weight is in <style>, which " +
				"is what the payload share measures",
			page: `<html><head><title>example.test</title><style>` + style + `</style></head><body>` +
				`<div style="display:none">` + strings.Repeat("hidden filler text. ", 180) + `</div>` +
				`<p>Just a moment... checking your browser</p></body></html>`,
		},
		{
			name: "domestic waf that writes one paragraph",
			why: "a 97-byte refusal under a title that names the site: no heading, no payload, " +
				"and the phrase is the whole page",
			page: `<html><head><title>安全</title></head><body><p>环境异常，请完成验证</p></body></html>`,
		},
		{
			name: "domestic waf under a script payload",
			why:  "the same refusal inside a JSONP payload, which is what a CDN-fronted site serves",
			page: `<html><head><title>安全验证</title>` +
				`<script>` + filler + `</script></head><body>` +
				`<div>环境异常，请完成验证</div></body></html>`,
		},
		{
			name: "caption under a script payload",
			why:  "the recorded nowsecure.nl gate: two labels under 180 KB of challenge script",
			page: `<html><head><title>nowsecure.nl</title>` +
				`<style>` + style + `</style></head>` +
				`<body><main><h2>NOWSECURE</h2><h3>by nodriver</h3>` +
				`<div class="cf-turnstile" data-sitekey="3x00000000000000000000FF"></div></main>` +
				`<script>` + filler + `</script></body></html>`,
		},
		{
			name: "login wall holding a visible password field",
			why:  "the field is what a wall asks for; the heading above it is not a signal on its own",
			page: `<html><head><title>Sign in</title></head><body><main>` +
				`<h1>Sign in</h1><form><label>Email <input type="email" autocomplete="username"></label>` +
				`<label>Password <input type="password" autocomplete="current-password"></label>` +
				`<button type="submit">Sign in</button></form></main></body></html>`,
		},
		{
			name: "login wall with a footer link",
			why: "every real sign-in page has a footer, and the link appendix it produces " +
				"used to switch the wall rule off",
			page: `<html><head><title>Sign in</title></head><body><main>` +
				`<h1>Sign in</h1><form action="/session">` +
				`<label>Password <input type="password" name="password"></label>` +
				`<button type="submit">Sign in</button></form></main>` +
				`<footer><a href="/terms">Terms</a></footer></body></html>`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", testCase.page)
			defer closeServer()

			_, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
			if err == nil {
				t.Fatalf("a 200 gate was served as the page. %s", testCase.why)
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
			if strings.Contains(reason, "function t(e)") || strings.Contains(reason, "hidden filler") {
				t.Fatalf("the reason carries the page's script or filler: %q", reason)
			}
			t.Logf("%s", reason)
		})
	}
}

// Every signal refuses a page when two agree, so the shapes below are the ones a
// real site serves as its document. Each states the signal it is closest to: a
// page with only one of them is never refused, and the two pairs that used to be
// decided by page text are decided here by whether a reader would see the field.
func TestLocalFetchServesPagesThatMerelyLookLikeAGate(t *testing.T) {
	article := strings.Repeat("This paragraph belongs to the page itself. ", 12)
	prose := strings.Repeat("The gateway answers a challenge with its own interstitial page. ", 30)
	style := `<style>` + strings.Repeat(".a{color:red}", 500) + `</style>`
	svg := `<svg viewBox="0 0 10 10">` + strings.Repeat(`<path d="M0 0 L10 10"/>`, 200) + `</svg>`
	cases := []struct {
		name string
		why  string
		page string
	}{
		{
			name: "a tutorial that teaches a login form in a code sample",
			why: "the form sits inside <pre><code>: a sample is not a field the reader can fill, " +
				"and counting it refused the page that explains how to build one",
			page: `<html><head><title>Login - Docs</title></head><body><div class="content"><h1>Login</h1>` +
				`<p>This page shows how to build a sign-in form. The form posts to the session endpoint ` +
				`and stores a cookie.</p><p>Start with the markup below, then wire the submit handler to your API.</p>` +
				`<pre><code>&lt;form action="/session"&gt;&lt;input type="password" name="pw"&gt;&lt;/form&gt;</code></pre>` +
				`<p>Finally, validate the response and redirect the reader to the dashboard.</p></div></body></html>`,
		},
		{
			name: "a help page that ships a hidden login dialog",
			why: "the password field is inside <div hidden>: a reader cannot fill a field that is " +
				"not shown, and the markup carrying it refused the page",
			page: `<html><head><title>Sign in</title></head><body><main><h1>Sign in</h1>` +
				`<p>Open the dashboard, choose the workspace, and paste the code the CLI prints. ` +
				`The session lasts one day.</p>` +
				`<div class="modal" hidden><form><input type="password" name="pw"></form></div></main></body></html>`,
		},
		{
			name: "a help page whose hidden dialog is styled away",
			why:  "display:none reads the same to a visitor as hidden, and the extractor already knows it",
			page: `<html><head><title>Sign in</title></head><body><main><h1>Sign in</h1>` +
				`<p>Open the dashboard, choose the workspace, and paste the code the CLI prints. ` +
				`The session lasts one day.</p>` +
				`<div class="modal" style="display: none"><form><input type="password" name="pw"></form></div></main></body></html>`,
		},
		{
			name: "a documentation page about security verification",
			why: "the page is named with a gate phrase and its body says it too, but it keeps " +
				"a paragraph of its own: the phrase alone must not refuse a page that explains it",
			page: `<html><head><title>安全验证</title></head><body><h1>安全验证</h1>` +
				`<p>本文介绍站点如何判断来访者是真人：服务端签发一个挑战，浏览器执行脚本后交回令牌，` +
				`令牌通过校验才放行后续请求。挑战的有效期是五分钟，失败三次就需要重新获取。</p></body></html>`,
		},
		{
			name: "a help page titled with the sign-in request",
			why:  "the heading asks for a credential and the page holds no field",
			page: `<html><body><h1>Sign in</h1><p>Open the dashboard, choose the workspace, ` +
				`and paste the code the CLI prints. The session lasts one day.</p>` +
				`<p><a href="/docs/cli">CLI reference</a></p></body></html>`,
		},
		{
			name: "a short page whose heading is a sign-in request",
			why:  "the heading matches a wall's, the page is one sentence of prose and holds no form",
			page: `<html><body><h1>Log in</h1>` +
				`<p>If your password stops working, reset it from the settings page.</p></body></html>`,
		},
		{
			name: "a CJK page whose heading is a sign-in request",
			why:  "the same page in the language of the targets the fetch reaches",
			page: `<html><body><h1>登录</h1><p>忘记密码时，可以在设置页面重置密码。</p></body></html>`,
		},
		{
			name: "a help page titled after login problems",
			why:  "the heading is about signing in rather than a request to do it",
			page: `<html><body><h1>Login issues</h1>` +
				`<p>Reset your password from the settings page.</p></body></html>`,
		},
		{
			name: "a help page titled after sign-in errors",
			why:  "same, and the page holds a sentence of its own",
			page: `<html><body><h1>Sign in errors</h1>` +
				`<p>Clear the cookie for this site and try again.</p></body></html>`,
		},
		{
			name: "a release note that says the service restarts in a moment",
			why: "the phrase is in the prose and the page keeps its own sentence around it: a " +
				"rule that matched a phrase anywhere in a short page refused this",
			page: `<html><body><h1>v1.4.2</h1>` +
				`<p>Wait just a moment while the service restarts after the upgrade.</p></body></html>`,
		},
		{
			name: "a FAQ that quotes a WAF refusal",
			why:  "the page writes about the sentence instead of saying it",
			page: `<html><body><h1>FAQ</h1>` +
				`<p>Why does the API say "You have been blocked"? Your key was revoked.</p></body></html>`,
		},
		{
			name: "a deploy notice that says attention is required",
			why:  "the phrase is the page's own heading, and the page keeps its sentence",
			page: `<html><body><h1>Deploy notice</h1>` +
				`<p>Attention required! Rotate the token before Friday.</p></body></html>`,
		},
		{
			name: "a page that quotes a gate phrase as inline code",
			why:  "a code span is a quotation, and the phrase is stripped as code before matching",
			page: `<html><body><h1>Messages</h1>` +
				`<p>Use the text <code>Sign in to continue</code> for the prompt.</p></body></html>`,
		},
		{
			name: "a challenge quoted in a code sample",
			why:  "the page is about challenges, and the phrase sits inside a fenced block",
			page: `<html><body><article><h1>How Cloudflare challenges work</h1>` +
				`<p>` + prose + `</p>` +
				"<pre><code>HTTP/1.1 200 OK\n&lt;h1&gt;Just a moment...&lt;/h1&gt;\n</code></pre>" +
				`</article></body></html>`,
		},
		{
			name: "a sign-in heading above an article",
			why:  "the heading is a wall's, and the page is an article: no field, and room for prose",
			page: `<html><body><article><h1>Sign in</h1><p>` + prose + `</p>` +
				`<p>` + prose + `</p></article></body></html>`,
		},
		{
			name: "a short page with little markup",
			why:  "a short page is all text, so its markup weighs nothing against its words",
			page: `<html><body><article><h1>Changelog</h1>` +
				`<p>Version 1.2 fixes the fetch timeout.</p></article></body></html>`,
		},
		{
			name: "a short page with one paragraph of its own",
			why: "500 characters of prose and a title that names the page: no article tag, no " +
				"gate phrase, and a page short enough that a bound on length alone refused it",
			page: `<html><head><title>Changelog</title></head><body><h1>Changelog</h1>` +
				`<p>Version 1.2 fixes the fetch timeout and the paging offset. The offset is now ` +
				`applied before the cap, so a page that asked for the second slice gets it, and a ` +
				`page that asked for more than the target holds gets the last slice it has.</p></body></html>`,
		},
		{
			name: "a short article inside inline styles and an inline svg",
			why:  "the ratio is measured against the rendered text, so an inline payload does not refuse it",
			page: `<html><head><title>Notes</title>` + style + `</head><body>` + svg +
				`<article><h1>Notes</h1><p>` + article + `</p></article></body></html>`,
		},
		{
			name: "an image journal whose text is in alt attributes and captions",
			why:  "the page's text lives outside its text nodes, and it is a page all the same",
			page: `<html><head><title>Journal</title></head><body><article><h1>Journal</h1>` +
				strings.Repeat(`<figure><img src="/ridge.jpg" alt="A pine ridge above the fog at dawn">`+
					`<figcaption>Morning light on the ridge</figcaption></figure>`, 40) +
				`</article></body></html>`,
		},
		{
			name: "a tiny page served through cloudflare",
			why: "a short page laid out in one block with the detector Cloudflare injects into " +
				"ordinary pages: the loader is not a challenge marker, and the missing structure " +
				"alone cannot refuse the page",
			page: `<html><head><title>Example Domain</title></head><body><div>` +
				`<h1>Example Domain</h1><p>This domain is for use in illustrative examples in documents.</p>` +
				`<p><a href="https://www.iana.org/domains/example">More information...</a></p></div>` +
				localCloudflareLoader() + `</body></html>`,
		},
		{
			name: "a page served through cloudflare that carries its detector script",
			why: "a CDN injects the detector into ordinary pages: it is not a challenge marker, and " +
				"this page renders thousands of characters with structure",
			page: `<html><head><title>Servers</title>` + localCloudflareLoader() + `</head>` +
				`<body><main><h1>Servers</h1><ul>` +
				strings.Repeat(`<li><a href="/server/1">A server with a description</a></li>`, 80) +
				`</ul></main><script>` + localGateFiller() + `</script></body></html>`,
		},
		{
			name: "a documentation page that embeds the widget it documents",
			why: "Cloudflare documents its own Turnstile widget with a live one on the page: the " +
				"widget's bytes are on every page that embeds it, so reading it as a challenge " +
				"refused the documentation of the element the reader asked for",
			page: `<html><head><title>Embed the widget · Cloudflare Turnstile docs</title></head>` +
				`<body><main><h1>Embed the widget</h1>` +
				`<p>Turnstile replaces the challenge a visitor has to solve with a check that runs ` +
				`on its own. Add the script to the page, then place the container where the widget ` +
				`should appear and render it with the site key from the dashboard.</p>` +
				`<div class="cf-turnstile" data-sitekey="1x00000000000000000000AA"></div>` +
				`<p>` + article + `</p></main></body></html>`,
		},
		{
			name: "a contact form built with the widget",
			why: "a site's own form embeds the widget as its spam check, and the page is a heading " +
				"and a paragraph of copy: one finding is not a gate",
			page: `<html><head><title>Contact</title></head><body><main><h1>Contact</h1>` +
				`<p>Send a note about the product and the team answers within two working days. ` +
				`Include the release you run when the note is about an upgrade.</p>` +
				`<form><label>Email <input type="email" name="email"></label>` +
				`<div class="cf-turnstile" data-sitekey="1x00000000000000000000AA"></div>` +
				`<button type="submit">Send</button></form></main></body></html>`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", testCase.page)
			defer closeServer()

			upstream, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
			if err != nil {
				t.Fatalf("an ordinary page was refused. %s\nerr = %v", testCase.why, err)
			}
			if strings.TrimSpace(string(upstream.Body)) == "" {
				t.Fatal("the page answered no content")
			}
		})
	}
}

// A title that carries a gate phrase is not a gate: the phrase has to be in the
// body as well, so a page named "Just a moment" whose text says something else is
// served. The condition had no test, so it could be deleted without a failure.
func TestLocalFetchKeepsAPageWhoseTitleSaysJustAMoment(t *testing.T) {
	page := `<html><head><title>Just a moment</title></head><body><h1>Just a moment</h1>` +
		`<p>This post is about the two seconds between a request and its answer. We spend ` +
		`them badly: a cache lookup, a lock, a rendered page nobody asked for. Measure the gap ` +
		`first, then remove the work.</p></body></html>`

	requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", page)
	defer closeServer()

	if _, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target}); err != nil {
		t.Fatalf("a page titled with a gate phrase was refused: %v", err)
	}
}

// A wall whose heading names the site is the shape most consoles use, and the
// live github.com/login is it: `<h1>Sign in to GitHub</h1>` above a visible
// password field. A whole-heading list cannot carry every site name, so the
// request is accepted as a prefix — but only when the page shows a credential
// field, which is what keeps a subject title that opens the same way a page.
func TestLocalFetchRefusesALoginWallThatNamesTheSite(t *testing.T) {
	cases := []struct {
		name string
		page string
	}{
		{
			name: "github login",
			page: `<html><head><title>Sign in to GitHub · GitHub</title></head><body><main>` +
				`<h1>Sign in to GitHub</h1>` +
				`<form action="/session"><label>Username or email address ` +
				`<input type="text" name="login" autocomplete="username"></label>` +
				`<label>Password <input type="password" name="password" autocomplete="current-password"></label>` +
				`<button type="submit">Sign in</button></form></main></body></html>`,
		},
		{
			name: "log in to a site",
			page: `<html><head><title>Log in to Acme</title></head><body><main>` +
				`<h1>Log in to Acme</h1><form><label>Password <input type="password" name="pw"></label></form>` +
				`</main></body></html>`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", testCase.page)
			defer closeServer()

			_, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
			if err == nil {
				t.Fatal("a login wall that names the site in its heading was served as the document")
			}
			if _, blocked := FetchBlocked(err); !blocked {
				t.Fatalf("the wall was reported as something other than blocked content: %v", err)
			}
		})
	}
}

// The prefix is only read beside a credential field, so a page titled with the
// same opening and holding no field is a page. Both fixtures below would be
// refused if the prefix decided on its own.
func TestLocalFetchServesAPageWhoseTitleOpensLikeAWall(t *testing.T) {
	cases := []struct {
		name string
		page string
	}{
		{
			name: "a blog post about signing in to a service",
			page: `<html><head><title>Sign in to GitHub from the terminal</title></head><body><article>` +
				`<h1>Sign in to GitHub from the terminal</h1>` +
				`<p>Run the CLI, paste the code it prints into the browser, and the session is stored ` +
				`under the account's own configuration directory.</p></article></body></html>`,
		},
		{
			name: "a help page that explains logging in to a site",
			page: `<html><body><h1>Log in to Acme</h1>` +
				`<p>Open the dashboard and choose the workspace. The session lasts one day.</p></body></html>`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", testCase.page)
			defer closeServer()

			if _, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target}); err != nil {
				t.Fatalf("a page whose title opens like a wall and holds no field was refused: %v", err)
			}
		})
	}
}

// A wall is refused at any length, because the length no longer decides it: the
// credential field and the page naming a sign-in above it are the rule. The
// previous round bounded the wall by a caption size, and one sentence of the
// wall's own copy pushed it past that bound and served it.
func TestLocalFetchRefusesALoginWallAtAnyLength(t *testing.T) {
	wall := func(paragraphs int) string {
		return `<html><head><title>Sign in</title></head><body><main>` +
			`<h1>Sign in</h1>` +
			`<form action="/session"><label>Password <input type="password" autocomplete="current-password"></label></form>` +
			`<p>` + strings.Repeat("A paragraph of the console's own writing. ", paragraphs) + `</p></main></body></html>`
	}

	for _, paragraphs := range []int{0, 1, 4, 40} {
		requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", wall(paragraphs))
		_, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
		closeServer()
		if err == nil {
			t.Fatalf("a login wall with %d paragraphs of its own copy was served as the document", paragraphs)
		}
		if _, blocked := FetchBlocked(err); !blocked {
			t.Fatalf("the wall was reported as something other than blocked content: %v", err)
		}
	}
}

// The page that holds a password field and is not a wall. Every case below is a
// page a reader asks the fetch to read, and refusing it costs the whole answer.
// The field alone is what an earlier round refused on.
func TestLocalFetchServesPagesThatHoldAPasswordField(t *testing.T) {
	field := `<form><input type="password"></form>`
	cases := []struct {
		name string
		why  string
		page string
	}{
		{
			name: "a documentation page teaching the element",
			why:  "the page is titled after the element and its prose describes it",
			page: `<html><body><h1>Password input</h1><p>Masks what the reader types.</p>` + field + `</body></html>`,
		},
		{
			name: "a documentation page that mentions a sign-in form",
			why: "the prose says the field is used on a sign-in form, which is a description " +
				"rather than a request: reading the prose refused this page",
			page: `<html><body><h1>Password input</h1>` +
				`<p>Masks what the reader types on a sign-in form.</p>` + field + `</body></html>`,
		},
		{
			name: "a blog post titled after login pages",
			why:  "the title names the subject, and the page is about it rather than behind it",
			page: `<html><body><h1>Login pages that work</h1>` +
				`<p>A good login page asks for one thing.</p>` + field + `</body></html>`,
		},
		{
			name: "a signed-in settings page changing the password",
			why: "the page names an action on an existing account, so the heading is not a " +
				"sign-in request and the session already exists",
			page: `<html><head><title>Account</title></head><body><h1>Change password</h1>` +
				`<form><label>New password <input type="password" autocomplete="new-password"></label>` +
				`<label>Confirm password <input type="password" autocomplete="new-password"></label>` +
				`<button type="submit">Save</button></form></body></html>`,
		},
		{
			name: "a settings page whose prose mentions signing in again",
			why: "the sentence says what happens afterwards, and reading the prose as a " +
				"request refused this page",
			page: `<html><body><h1>Change password</h1>` +
				`<p>After you change it, you must sign in again on every device.</p>` +
				`<form><label>New password <input type="password" autocomplete="new-password"></label>` +
				`<button type="submit">Save</button></form></body></html>`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", testCase.page)
			defer closeServer()

			if _, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target}); err != nil {
				t.Fatalf("a page holding a password field was refused. %s\nerr = %v", testCase.why, err)
			}
		})
	}
}

// The same "Sign in" heading is a wall with a field and a help page without one.
// The rendering no longer carries the field, so the wall has to be told from the
// markup: this pins the extractor's own entry point, which Fetch calls.
func TestLocalExtractTellsAWallFromAPageAboutSigningIn(t *testing.T) {
	wall := []byte(`<html><head><title>Sign in</title></head><body><main>` +
		`<h1>Sign in</h1><form action="/session"><label>Password <input type="password" autocomplete="current-password"></label></form></main></body></html>`)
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

// A target that answers non-2xx reports that status, and the status survives the
// error the cache and the relay layers wrap it in. It is the answer a fetch
// contract relays to the model, so it has to read as the target's refusal. A
// refusal status is not a gate, and must not be reported as one.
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
// below is the recorded Turnstile gate in miniature: two labels under a large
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
	filler := localGateFiller()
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

// A gate names itself twice: the phrase is in the title or a heading and in the
// body as well. A page titled "Just a moment" whose text is about something else
// is a page with that title, and the condition that tells them apart had no test
// of its own, so it could have been deleted without a failure.
func TestLocalGatePhraseNeedsTheBodyToSayItToo(t *testing.T) {
	body := "This post is about the two seconds between a request and its answer."
	if phrase, named := localNamesItselfAGate("Just a moment", body); named {
		t.Fatalf("a page titled with a gate phrase and saying something else named itself a gate: %q", phrase)
	}
	gate := "# Verifying you are human. This may take a few seconds.\n\nChecking your browser."
	phrase, named := localNamesItselfAGate("Just a moment...", gate)
	if !named || phrase != "verifying you are human" {
		t.Fatalf("a gate page did not name itself: phrase=%q named=%v", phrase, named)
	}
}

// A credential field counts only where a reader would see and fill it. The
// extractor drops `<form>` as chrome, so the document shape is read from the
// markup; this pins the two exclusions on their own, because the score refuses
// nothing on one signal and a fetch-level test cannot reach them.
func TestLocalDocumentShapeCountsOnlyAVisibleCredentialField(t *testing.T) {
	cases := []struct {
		name  string
		page  string
		field bool
	}{
		{
			name:  "a password field a visitor fills",
			page:  `<html><body><form><input type="password" name="pw"></form></body></html>`,
			field: true,
		},
		{
			name:  "a password field a browser fills from the credential store",
			page:  `<html><body><form><input name="pw" autocomplete="current-password"></form></body></html>`,
			field: true,
		},
		{
			name:  "a password field inside a hidden dialog",
			page:  `<html><body><div hidden><form><input type="password" name="pw"></form></div></body></html>`,
			field: false,
		},
		{
			name:  "a password field inside a dialog styled away",
			page:  `<html><body><div style="display:none"><input type="password" name="pw"></div></body></html>`,
			field: false,
		},
		{
			name:  "a password field inside an aria-hidden subtree",
			page:  `<html><body><div aria-hidden="true"><input type="password" name="pw"></div></body></html>`,
			field: false,
		},
		{
			// A sample is escaped on most sites, which leaves no element to count.
			// This one is not: the page renders a demo form inside <pre> as markup,
			// and the field it shows is not one a reader can fill.
			name:  "a password field a page shows as a code sample",
			page:  `<html><body><pre><input type="password" name="pw"></pre></body></html>`,
			field: false,
		},
		{
			name:  "a search box and an email field",
			page:  `<html><body><input type="search" name="q"><input type="email" name="e"></body></html>`,
			field: false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			doc, err := html.Parse(strings.NewReader(testCase.page))
			if err != nil {
				t.Fatal(err)
			}
			if got := readLocalDocumentShape(doc).credential; got != testCase.field {
				t.Fatalf("credential = %v, want %v", got, testCase.field)
			}
		})
	}
}

// localSoftBlockPageMaxRendered decides whether a caption is short enough to be
// a caption, and a bound that decides a verdict is pinned in both directions: a
// page just under it is refused, and the same page just over it is left to the
// signals that read what it says. The previous round's bound was unpinned in both
// directions, which is how a wall one sentence long survived a review.
func TestLocalFetchPinsTheStructurelessBoundFromBothSides(t *testing.T) {
	// A caption that names itself a gate, with no heading and no link. The phrase
	// in the title and the body is the strong finding; the missing structure is the
	// corroborating one, and the bound decides whether the second is measured at
	// all. The caption keeps enough writing of its own that gateWordsOnly stays
	// off, so the two findings are selfNaming and structureless.
	caption := func(fill int) string {
		return `<html><head><title>Just a moment...</title></head><body><div>` +
			`<p>Just a moment... ` + strings.Repeat("x", fill) + `</p></div></body></html>`
	}

	// Below the bound the page renders under the caption size and is measured: the
	// phrase it names itself with is strong, the missing structure is the second
	// finding, and the page is refused. The two sizes are written as literals
	// rather than derived from the constant: a test that computes its fixtures from
	// the value under test moves with it and detects nothing, which is how the
	// previous round's bound stayed free to move.
	requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", caption(160))
	_, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
	closeServer()
	if err == nil {
		t.Fatalf("a caption rendering 160 characters was served, so the bound sits under 160")
	}

	// Above it the second finding is not measured, and the phrase alone is one
	// finding. The page is therefore served, and that is the bound's measured
	// cost: raising the bound past 220 must change this answer or the bound is free
	// to move.
	requester, target, closeServer = serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", caption(220))
	defer closeServer()
	if _, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target}); err != nil {
		t.Fatalf("a caption rendering 220 characters was refused, so the bound sits over 220: %v", err)
	}
}

// localSoftBlockPayloadMin decides whether a page is a program with a caption.
// It is pinned in both directions: a page whose script holds well over the share
// is read as a program, and a page whose script holds well under it is not. The
// two fixtures land on either side of the constant rather than at it, so the test
// holds if the constant moves within that gap, and fails if it moves across it.
func TestLocalFetchPinsThePayloadShareFromBothSides(t *testing.T) {
	// The rendered text is fixed and small, so the share is decided by the script
	// payload alone. The page names itself a gate in its title and its body, which
	// is the strong finding; the payload share is the second one, and it is the
	// only reading that changes between the two sizes. The page keeps a sentence of
	// its own past the phrase, so gateWordsOnly stays off, and it renders well past
	// the structureless bound, so that signal stays off too.
	program := func(scriptBytes int) string {
		return `<html><head><title>Just a moment...</title></head>` +
			`<body><div><h1>Just a moment...</h1>` +
			`<p>Short note about the release window and the migration done last night.</p>` +
			`<script>` + strings.Repeat(";", scriptBytes) + `</script></div></body></html>`
	}

	// The script holds far more than the share, so the page is read as the program.
	requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", program(4000))
	_, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
	closeServer()
	if err == nil {
		t.Fatalf("a page whose script holds far more than %.2f of its markup was served", localSoftBlockPayloadMin)
	}

	// The script holds far less, and the page is served.
	requester, target, closeServer = serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", program(50))
	defer closeServer()
	if _, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target}); err != nil {
		t.Fatalf("a page whose script holds far less than %.2f of its markup was refused: %v", localSoftBlockPayloadMin, err)
	}
}

// localSoftBlockPayloadMaxRendered bounds what a page that is mostly program may
// render, and it decides a verdict: the payload share is one finding and it only
// counts on a page under this size. It is therefore pinned from both sides, like
// every other bound that decides a verdict. The fixtures render ~720 and ~4,700
// characters, so a bound lowered to 200 reddens the first and one raised to 20,000
// reddens the second.
func TestLocalFetchPinsThePayloadRenderedBoundFromBothSides(t *testing.T) {
	// Both fixtures are a program under a caption, and both carry the Turnstile
	// widget so the score has a second finding that does not depend on any other
	// bound: the phrase signals are only measured under 2,000 rendered characters,
	// so a fixture relying on them would pass whichever way this bound moved.
	program := func(chars, scriptBytes int) string {
		var text strings.Builder
		for text.Len() < chars {
			text.WriteString("The edge is checking this connection and the page is served while it finishes. ")
		}
		return `<html><head><title>example.test</title></head>` +
			`<body><div><h1>example.test</h1><p>` + text.String()[:chars] + `</p>` +
			`<div class="cf-turnstile" data-sitekey="1x00000000000000000000AA"></div>` +
			`<script>` + strings.Repeat(";", scriptBytes) + `</script></div></body></html>`
	}

	// Well under the bound the share counts beside the widget, and the page reaches
	// two findings.
	requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", program(700, 6000))
	_, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
	closeServer()
	if err == nil {
		t.Fatalf("a program rendering 720 characters was served, so the bound sits under 720")
	}

	// Well over it the share is not measured, so the widget is one finding and the
	// page is served. Raising the bound past 4,700 must change this answer or the
	// bound is free to move.
	requester, target, closeServer = serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", program(4600, 12000))
	defer closeServer()
	if _, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target}); err != nil {
		t.Fatalf("a program rendering 4,700 characters was refused, so the bound sits over 4,700: %v", err)
	}
}

// A real interstitial does not have to look like a caption. The answer Cloudflare
// serves for a site with a description in it carries a heading and several
// paragraphs of prose, and only the orchestration distinguishes it from a page —
// measured at 1,371 characters through the real extractor. A rule that required
// the marker to agree with a second finding served that answer, cached it for the
// whole TTL and billed it, so the marker is a verdict of its own and this is the
// shape that says so.
//
// The same bytes carry the loader instead and are served, which is the control:
// the marker is the only thing that changes between the two answers.
func TestLocalFetchRefusesAnInterstitialThatRendersProse(t *testing.T) {
	paragraphs := []string{
		`example.test is using a security service to protect itself from online attacks. ` +
			`The action you just performed triggered the security solution, so this page is served ` +
			`while the edge decides whether the request came from a person.`,
		`The check runs in your browser and finishes on its own. You do not need to close this tab, ` +
			`and reloading the page starts the check again.`,
		`While the check runs you can read about the product, the documentation and the site's ` +
			`recent releases. Nothing on this page is the article that was asked for.`,
		`If you are the site owner, review the security settings for this host in the dashboard and ` +
			`raise the challenge threshold when a trusted client is being stopped.`,
		`Ray ID: 8f2a05b1ce9d7a41, your address 203.0.113.7, served from the nearest edge.`,
	}
	var body strings.Builder
	body.WriteString(`<h2>Why am I seeing this?</h2>`)
	for _, paragraph := range paragraphs {
		body.WriteString(`<p>` + paragraph + `</p>`)
	}
	page := func(marker string) string {
		return `<html><head><title>example.test</title>` + marker + `</head><body><main>` +
			body.String() + `</main></body></html>`
	}

	// The control first: with the loader in place of the orchestration the answer is
	// a document of about 800 characters with a heading and five paragraphs. It is
	// served, so nothing but the marker can be what refuses the answer below.
	requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8",
		page(localCloudflareLoader()))
	upstream, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
	closeServer()
	if err != nil {
		t.Fatalf("the same answer behind the loader alone was refused: %v", err)
	}
	if len([]rune(string(upstream.Body))) < 700 {
		t.Fatalf("the control renders %d characters, so it is not the prose shape this test is about",
			len([]rune(string(upstream.Body))))
	}

	// The answer itself: the orchestration, a heading and the same five paragraphs.
	requester, target, closeServer = serveGatePage(t, http.StatusOK, "text/html; charset=utf-8",
		page(localCloudflareInterstitial()))
	defer closeServer()
	_, err = requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
	if err == nil {
		t.Fatal("an interstitial rendering a heading and five paragraphs of prose was served as the document")
	}
	if !errors.Is(err, abstract.ErrEmptyContent) {
		t.Fatalf("err = %v, want it to wrap %v", err, abstract.ErrEmptyContent)
	}
	reason, blocked := FetchBlocked(err)
	if !blocked || !strings.Contains(reason, "Cloudflare's interstitial orchestration") {
		t.Fatalf("the refusal does not name the orchestration: blocked=%v reason=%q", blocked, reason)
	}
}

// A challenge written in a language the phrase list does not cover is refused for
// the reason the phrase list cannot give: the orchestration the answer loads.
// Each case is the answer Cloudflare served while it decided about the visitor
// (the marker set measured on stackoverflow.com, medium.com and a private host),
// and each is refused without the phrase list matching a word of it.
func TestLocalFetchRefusesAChallengeInAnyLanguage(t *testing.T) {
	marker := localCloudflareInterstitial()
	cases := []struct {
		name string
		page string
	}{
		{
			name: "french",
			page: `<html><head><title>Un instant...</title>` + marker + `</head><body><div>` +
				`<p>Verifiez votre navigateur avant d'acceder a example.test.</p></div></body></html>`,
		},
		{
			name: "german",
			page: `<html><head><title>Einen Moment...</title>` + marker + `</head><body><div>` +
				`<p>Ihr Browser wird ueberprueft, bevor Sie example.test aufrufen.</p></div></body></html>`,
		},
		{
			name: "japanese",
			page: `<html><head><title>しばらくお待ちください</title>` + marker + `</head><body><div>` +
				`<p>example.test にアクセスする前に、ブラウザを確認しています。</p></div></body></html>`,
		},
		{
			name: "english written in a paragraph",
			page: `<html><head><title>Please wait</title>` + marker + `</head><body><div>` +
				`<p>We are checking your browser. This should only take a few seconds.</p></div></body></html>`,
		},
		{
			name: "cloudflare 1020 whose phrase is in the paragraph",
			page: `<html><head><title>Cloudflare</title></head><body>` +
				`<p>Sorry, you have been blocked.</p>` + marker + `</body></html>`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", testCase.page)
			defer closeServer()

			_, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
			if err == nil {
				t.Fatal("a challenge page was served as the document")
			}
			if _, blocked := FetchBlocked(err); !blocked {
				t.Fatalf("the challenge was not reported as blocked content: %v", err)
			}
		})
	}
}

// A Turnstile widget is not a verdict of its own, so it is fixed in both
// directions: the documentation page above is served with one, and a page that is
// only the widget under its caption is still refused. The recorded nowsecure gate
// is that page — a title and two labels under a large script payload — and it
// reaches two findings without the widget being a standalone challenge.
func TestLocalFetchRefusesAGateThatOnlyEmbedsTheWidget(t *testing.T) {
	gate := `<html><head><title>nowsecure.nl</title>` +
		`<style>` + strings.Repeat(".content{position:relative;display:grid}", 400) + `</style></head>` +
		`<body><main><h2>NOWSECURE</h2><h3>by nodriver</h3>` +
		`<div class="cf-turnstile" data-sitekey="3x00000000000000000000FF"></div></main>` +
		`<script>` + localGateFiller() + `</script></body></html>`

	requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", gate)
	defer closeServer()

	_, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
	if err == nil {
		t.Fatal("a gate that carries only the widget and its payload was served")
	}
	reason, blocked := FetchBlocked(err)
	if !blocked {
		t.Fatalf("the gate was not reported as blocked: %v", err)
	}
	if !strings.Contains(reason, "Turnstile widget") {
		t.Fatalf("the refusal does not name the widget it counted: %q", reason)
	}
}

// The loader alone does not refuse a page: Cloudflare injects its detector script
// into every page a site serves through it, so a page carrying only that script is
// a document. Discord's captured home page, a captured Minecraft server list and a
// twelve-word note are the three measured real pages that carry it, and all three
// are refused by a rule that reads the loader as a challenge. This is the control
// for the test above, and it is what the recorded upgrade of the marker set (from
// `challenge-platform` and `jsd` to the interstitial's own orchestration) fixed.
func TestLocalFetchServesAPageBehindACloudflareDetector(t *testing.T) {
	marker := localCloudflareLoader()
	cases := []struct {
		name string
		page string
	}{
		{
			name: "a short note keeping a heading",
			page: `<html><head><title>Notes</title></head><body><div><h1>Notes</h1>` +
				`<p>Short note about the release window and the migration done last night.</p></div>` + marker + `</body></html>`,
		},
		{
			name: "a twelve-word note in one block and no heading",
			page: `<html><head><title>Notes</title></head><body><div>` +
				`<p>Short note about the release window and the migration done last night.</p></div>` + marker + `</body></html>`,
		},
		{
			name: "a marketing page holding a long paragraph",
			page: `<html><head><title>Discord</title>` + marker + `</head><body><main><h1>Group chat that is all fun and games</h1>` +
				`<p>Discord is great for playing games and chilling with friends, or even building a worldwide community. ` +
				`Customize your own space to talk, play, and hang out.</p></main></body></html>`,
		},
		{
			name: "a listing page keeping a heading and its links",
			page: `<html><head><title>Servers</title>` + marker + `</head><body><main><h1>Servers</h1><ul>` +
				strings.Repeat(`<li><a href="/server/1">A server with a description</a></li>`, 40) +
				`</ul></main></body></html>`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			requester, target, closeServer := serveGatePage(t, http.StatusOK, "text/html; charset=utf-8", testCase.page)
			defer closeServer()

			if _, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target}); err != nil {
				t.Fatalf("an ordinary page behind Cloudflare's detector was refused: %v", err)
			}
		})
	}
}
