package request

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/url"
	"os"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
)

// The marker set was chosen from captures, so these fixtures replay the capture's
// own bytes rather than a phrase list's. localCloudflareLoader is the detector
// script exactly as discord.com, a Minecraft server list and a twelve-word note
// carry it; localCloudflareInterstitial is the pair stackoverflow.com, medium.com
// and a private host carry instead. The first must never be read as a challenge,
// the second always must be, and the test states both on the marker alone so a
// change to the list is visible without a full page deciding it.
//
// The Turnstile widget is the third case: the same bytes are on the gate and on
// every page that embeds the widget, so it is a scored marker rather than a
// verdict. The fixture therefore asserts it is not a standalone challenge and is
// read as a scored one.
func TestLocalFetchReadsTheInterstitialMarkersAndNotTheLoader(t *testing.T) {
	if localMarkersOf(t, localCloudflareLoader()).orchestration != "" {
		t.Fatal("the detector script Cloudflare injects into ordinary pages was read as a challenge")
	}
	for _, artifact := range []string{
		`<script>window._cf_chl_opt = {cFPWv: 'b'};</script>`,
		`<script src="/cdn-cgi/challenge-platform/h/b/orchestrate/chl_page/v1?ray=a6a517e348519c94"></script>`,
		`<script src="/cdn-cgi/challenge-platform/h/b/orchestrate/jsch/v1"></script>`,
	} {
		if localMarkersOf(t, artifact).orchestration == "" {
			t.Fatalf("an artifact measured on a captured interstitial was not read as a challenge: %s", artifact)
		}
	}
	// The widget is on the gate and on the documentation of the gate, so it is a
	// finding of the score and not a verdict of its own.
	widget := `<div class="cf-turnstile" data-sitekey="3x00000000000000000000FF"></div>`
	if localMarkersOf(t, widget).orchestration != "" {
		t.Fatal("a Turnstile widget was read as a standalone challenge, so the page that embeds one is refused")
	}
	if !localMarkersOf(t, widget).turnstile {
		t.Fatal("a Turnstile widget was not read as a scored finding")
	}
	// The word alone is prose or JSON, not the path the script is loaded from: a
	// page about orchestration must not become a gate through its own writing.
	for _, prose := range []string{`Orchestrate complex multi-step processes`, `{"path":"orchestrate"}`} {
		if localMarkersOf(t, prose).orchestration != "" {
			t.Fatalf("a page that writes the word was read as a challenge: %s", prose)
		}
	}
}

// A page that teaches the challenge quotes it, so the markers are read from the
// document with its code samples and its link targets left out. The measured
// article this pins is 216,682 bytes and carries nine `_cf_chl_opt` occurrences,
// every one inside `<pre>` or `<code>`, and links the orchestration script from
// its prose: read from the raw bytes it was refused, read from the document it is
// a page.
func TestLocalFetchReadsNoMarkerFromACodeSampleOrALinkTarget(t *testing.T) {
	article := `<html><head><title>How to Bypass Cloudflare</title></head><body><article><h1>How to Bypass Cloudflare</h1>` +
		`<p>Learn the challenge flow.</p>` +
		`<pre><code>window._cf_chl_opt = {cFPWv: 'b'};</code></pre>` +
		`<ul><li><p>Fetch the <a href="https://example.test/cdn-cgi/challenge-platform/h/g/orchestrate/jsch/v1">initial challenge</a> script.</p>` +
		`<p>Then read <code>cf-turnstile-response</code>.</p></li></ul></article></body></html>`

	markers := localMarkersOf(t, article)
	if markers.orchestration != "" || markers.turnstile {
		t.Fatalf("an article quoting the challenge was read as one: %+v", markers)
	}
	pageURL, err := url.Parse("https://example.test/bypass-cloudflare")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractLocalHTML([]byte(article), pageURL); err != nil {
		t.Fatalf("an article that quotes the challenge was refused: %v", err)
	}
}

// localMarkersOf reads the marker sets from markup the way the extractor does.
func localMarkersOf(t *testing.T, markup string) localMarkupMarkers {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		t.Fatalf("parse the fixture markup: %v", err)
	}
	return readLocalDocumentShape(doc).markers
}

// The question the round turned on: a page the edge serves and a page the edge
// withholds carry different orchestration, and the same page text decides
// differently under each. Both cases are the same French caption; the control
// carries the loader alone and is served, the answer carries the interstitial's
// markers and is refused. Nothing else about the bytes changes, so the marker is
// the only finding that moved.
func TestLocalFetchKeepsTheSamePageServedUnderTheLoaderAlone(t *testing.T) {
	caption := `<html><head><title>Un instant...</title>%s</head><body><div>` +
		`<p>Verifiez votre navigateur avant d'acceder a example.test.</p></div></body></html>`
	pageURL, err := url.Parse("https://example.test/page")
	if err != nil {
		t.Fatal(err)
	}

	served := strings.Replace(caption, "%s", localCloudflareLoader(), 1)
	if _, err := ExtractLocalHTML([]byte(served), pageURL); err != nil {
		t.Fatalf("a caption carrying the loader alone was refused: %v", err)
	}

	refused := strings.Replace(caption, "%s", localCloudflareInterstitial(), 1)
	if _, err := ExtractLocalHTML([]byte(refused), pageURL); err == nil {
		t.Fatal("the same caption carrying the interstitial's orchestration was served")
	}
}

// A captured document is served and a captured answer is refused, each rebuilt
// from its measurable facts: what the capture carries, what it renders, and
// whether it names a section. The documents are discord.com (14 headings, 23k
// characters), a Minecraft server list (28 headings, 16k characters) and a
// twelve-word note (one heading, 79 characters); the answers are
// stackoverflow.com and medium.com (`_cf_chl_opt` with `orchestrate/chl_page`,
// one caption, no heading).
func TestLocalFetchServesACapturedDocumentAndRefusesACapturedAnswer(t *testing.T) {
	pageURL, err := url.Parse("https://example.test/page")
	if err != nil {
		t.Fatal(err)
	}
	documents := map[string]string{
		"discord": `<html><head><title>Discord - Group Chat That is All Fun &amp; Games</title>` +
			localCloudflareLoader() + `</head><body><main><h1>Group chat that is all fun and games</h1>` +
			`<p>Discord is great for playing games and chilling with friends, or even building a worldwide community. ` +
			`Customize your own space to talk, play, and hang out.</p></main></body></html>`,
		"server list": `<html><head><title>Minecraft Servers</title>` + localCloudflareLoader() + `</head>` +
			`<body><main><h2>Browse Minecraft Servers 2026</h2><ul>` +
			strings.Repeat(`<li><a href="/server/1">Complex Gaming</a></li>`, 40) + `</ul></main></body></html>`,
		"twelve-word note": `<html><head><title>Notes</title></head><body><div><h1>Notes</h1>` +
			`<p>Short note about the release window and the migration done last night.</p></div>` +
			localCloudflareLoader() + `</body></html>`,
	}
	for name, page := range documents {
		if _, err := ExtractLocalHTML([]byte(page), pageURL); err != nil {
			t.Fatalf("the captured %s document was refused: %v", name, err)
		}
	}

	answers := map[string]string{
		"stackoverflow": `<html><head><title>Just a moment...</title>` + localCloudflareInterstitial() +
			`</head><body><main><div></div></main></body></html>`,
		"medium": `<html><head><title>Just a moment...</title>` + localCloudflareInterstitial() +
			`</head><body><div><p>This is taking longer than expected.</p></div></body></html>`,
	}
	for name, page := range answers {
		if _, err := ExtractLocalHTML([]byte(page), pageURL); err == nil {
			t.Fatalf("the captured %s answer was served as the page", name)
		}
	}
}

// The captured live interstitials are replayed through the extractor itself, not
// only through the fetch: the recorded stackoverflow answer carries the marker
// set the rule was chosen from, and a marker set that moved must redden this test
// whatever status the edge answered. The capture arrived with 403 and
// `cf-mitigated: challenge` in 2026-12, so the corpus records it as an http_error;
// the body is the same interstitial the edge has served as 200, which is the shape
// the soft-block guard refuses.
func TestLocalExtractRefusesTheCapturedCloudflareInterstitial(t *testing.T) {
	markup := evalCaptureBody(t, "stackoverflow-challenge")
	pageURL, err := url.Parse("https://stackoverflow.com/questions/11227809/")
	if err != nil {
		t.Fatal(err)
	}

	page, err := ExtractLocalHTML(markup, pageURL)
	if err == nil {
		t.Fatalf("the captured interstitial was served as a %d-character page", len([]rune(page.Content)))
	}
	if !errors.Is(err, abstract.ErrEmptyContent) {
		t.Fatalf("err = %v, want it to wrap %v", err, abstract.ErrEmptyContent)
	}
	reason, blocked := FetchBlocked(err)
	if !blocked || !strings.Contains(reason, "interstitial orchestration") {
		t.Fatalf("the refusal does not name the orchestration: blocked=%v reason=%q", blocked, reason)
	}
}

// The captured GitHub wall is the canonical `Sign in to <site>` shape, and it is
// refused at the extractor so the prefix rule is defended by a real page rather
// than by a fixture built for it.
func TestLocalExtractRefusesTheCapturedLoginWall(t *testing.T) {
	markup := evalCaptureBody(t, "github-login-wall")
	pageURL, err := url.Parse("https://github.com/login")
	if err != nil {
		t.Fatal(err)
	}

	page, err := ExtractLocalHTML(markup, pageURL)
	if err == nil {
		t.Fatalf("the captured GitHub wall was served as a %d-character page", len([]rune(page.Content)))
	}
	if !errors.Is(err, abstract.ErrEmptyContent) {
		t.Fatalf("err = %v, want it to wrap %v", err, abstract.ErrEmptyContent)
	}
	reason, blocked := FetchBlocked(err)
	if !blocked || !strings.Contains(reason, "login wall") {
		t.Fatalf("the refusal does not name the wall: blocked=%v reason=%q", blocked, reason)
	}
}

// evalCaptureBody reads a corpus snapshot's body the way the replay does: the bytes
// as they arrived, decompressed by the encoding named in meta.json. The snapshot
// is recorded with a compressed body, so a reader that skipped the encoding would
// be parsing the archive rather than the page.
func evalCaptureBody(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/fetch-eval/" + name + "/body.raw")
	if err != nil {
		t.Fatalf("read the recorded %s body: %v", name, err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return raw
	}
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("decompress the recorded %s body: %v", name, err)
	}
	return body
}
