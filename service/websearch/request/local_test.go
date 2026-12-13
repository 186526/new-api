package request

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
)

// localRequesterFor injects a plain client: the default one refuses a loopback
// address through the SSRF guard, and a test server only listens there.
func localRequesterFor(server *httptest.Server) localRequester {
	return localRequester{client: server.Client()}
}

const localPageFixture = `<!DOCTYPE html>
<html><head><title>An article</title><script>stealEverything()</script></head>
<body><nav>menu</nav>
<article><h1>An article</h1><p>The body a caller asked for.</p>
<p>Second paragraph of the article.</p></article>
<footer>footer text</footer></body></html>`

func TestLocalFetchReturnsExtractedBody(t *testing.T) {
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(localPageFixture))
	}))
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: server.URL})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if upstream.Family != websearch_setting.ProviderLocal {
		t.Fatalf("Family = %q, want %q", upstream.Family, websearch_setting.ProviderLocal)
	}
	if upstream.StatusCode != http.StatusOK {
		t.Fatalf("StatusCode = %d, want 200", upstream.StatusCode)
	}
	body := string(upstream.Body)
	if !strings.Contains(body, "The body a caller asked for.") {
		t.Fatalf("body does not carry the article text: %s", body)
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, "stealEverything") {
		t.Fatalf("body still carries the script element: %s", body)
	}
}

func TestLocalFetchRejectsANonHTTPURL(t *testing.T) {
	server := newStubServer(t, http.NotFoundHandler())
	t.Cleanup(server.Close)

	_, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: "file:///etc/passwd"})
	if err == nil {
		t.Fatal("expected an error for a non-http url")
	}
	if WasSent(err) {
		t.Fatalf("WasSent = true, want false for a url refused before any request: %v", err)
	}
}

func TestLocalSearchIsUnsupported(t *testing.T) {
	requester, err := For(websearch_setting.ProviderLocal)
	if err != nil {
		t.Fatalf("For(%s): %v", websearch_setting.ProviderLocal, err)
	}
	_, err = requester.Search(context.Background(), abstract.ChannelContext{}, Query{Text: "anything"})
	if err == nil {
		t.Fatal("expected the local requester to refuse a search")
	}
	if !strings.Contains(err.Error(), abstract.ErrUnsupportedChannel.Error()) {
		t.Fatalf("error = %v, want ErrUnsupportedChannel", err)
	}
	if WasSent(err) {
		t.Fatalf("WasSent = true, want false: %v", err)
	}
}

// A repeated local fetch must not read the page again. The local requester
// builds no request of its own, so this also pins that it reaches the shared
// cache rather than fetching on every call.
func TestLocalFetchServesASecondCallFromTheCache(t *testing.T) {
	var hits atomic.Int32
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(localPageFixture))
	}))
	t.Cleanup(server.Close)

	requester := localRequesterFor(server)
	query := Query{URL: server.URL + "/cached"}
	first, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, query)
	if err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	if first.Cached {
		t.Fatal("the first fetch reported a cache hit")
	}
	second, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, query)
	if err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	if !second.Cached {
		t.Fatal("the second fetch reported a cache miss")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("the page was read %d times, want 1", got)
	}
	if string(second.Body) != string(first.Body) {
		t.Fatalf("the cached body differs from the fetched one")
	}
}

// The extractor hands the renderer markdown, which holds no <title> element, so
// the page's title cannot be read back out of the body. The fetcher reports it
// beside the body instead, and that is what the tools/fetch contract writes.
func TestLocalFetchReportsThePageTitle(t *testing.T) {
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>An article</title></head>` +
			`<body><article><h1>An article</h1><p>The body a caller asked for.</p></article></body></html>`))
	}))
	t.Cleanup(server.Close)

	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: server.URL})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if upstream.Title != "An article" {
		t.Fatalf("title = %q, want %q\nbody:\n%s", upstream.Title, "An article", upstream.Body)
	}
	if !strings.Contains(string(upstream.Body), "The body a caller asked for.") {
		t.Fatalf("the body was lost:\n%s", upstream.Body)
	}
}

// The fetch cache keys an entry on the target URL, and a stub server's URL is
// only 127.0.0.1:<ephemeral port>. Once a server closes the kernel can hand the
// same port to the next one, so without isolation the second server's page is
// never read: the cache answers with the first server's body, which is the
// failure a full test run reported between two unrelated page fixtures. The two
// subtests stand in for those two tests: the first stores an entry, the second
// answers on the identical URL.
func TestLocalFetchDoesNotReadAnEarlierStubServersCachedPage(t *testing.T) {
	pageWithBody := func(title, sentence string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>` + title + `</title></head><body><article><h1>` + title +
				`</h1><p>` + strings.Repeat(sentence+" ", 40) + `</p></article></body></html>`))
		}
	}

	var (
		address string
		target  string
	)
	t.Run("first server", func(t *testing.T) {
		server := newStubServer(t, pageWithBody("First", "The first page states its own body."))
		address = server.Listener.Addr().String()
		target = server.URL + "/page"

		upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
		if err != nil {
			t.Fatalf("first fetch: %v", err)
		}
		if upstream.Cached {
			t.Fatal("the first fetch reported a cache hit on an empty cache")
		}
		if !strings.Contains(string(upstream.Body), "The first page states its own body.") {
			t.Fatalf("the first fetch lost the page it was served:\n%s", upstream.Body)
		}
	})

	t.Run("second server on the same address", func(t *testing.T) {
		server := newStubServerAt(t, rebindLoopback(t, address), pageWithBody("Second", "The second page states its own body."))
		if server.URL+"/page" != target {
			t.Fatalf("the second server answers %s, want the first server's %s", server.URL+"/page", target)
		}

		upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, Query{URL: target})
		if err != nil {
			t.Fatalf("second fetch: %v", err)
		}
		if upstream.Cached {
			t.Fatal("the second fetch was answered from the first server's cache entry")
		}
		if strings.Contains(string(upstream.Body), "The first page states its own body.") {
			t.Fatalf("the second fetch read the first server's page:\n%s", upstream.Body)
		}
		if !strings.Contains(string(upstream.Body), "The second page states its own body.") {
			t.Fatalf("the second fetch lost the page it was served:\n%s", upstream.Body)
		}
		if upstream.Title != "Second" {
			t.Fatalf("title = %q, want %q", upstream.Title, "Second")
		}
	})
}

// rebindLoopback listens on the address a closed stub server used, so the next
// server answers on the identical URL. The listening socket closes into
// TIME_WAIT with its accepted connections and net.Listen sets SO_REUSEADDR, so
// the bind succeeds; the retry covers a port the kernel still reports in use.
func rebindLoopback(t *testing.T, address string) net.Listener {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		listener, err := net.Listen("tcp", address)
		if err == nil {
			return listener
		}
		if time.Now().After(deadline) {
			t.Fatalf("rebind %s: %v", address, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The title the page states is the title the client reads, and it survives the
// fetch cache: the entry stores it beside the body, so the second call answers
// with the same title as the first.
func TestLocalFetchKeepsTheTitleAcrossACacheHit(t *testing.T) {
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Cached page</title></head>` +
			`<body><article><p>The body a caller asked for.</p></article></body></html>`))
	}))
	t.Cleanup(server.Close)

	requester := localRequesterFor(server)
	query := Query{URL: server.URL + "/titled"}
	first, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, query)
	if err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	second, err := requester.Fetch(context.Background(), abstract.ChannelContext{}, query)
	if err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	if first.Title != "Cached page" {
		t.Fatalf("first title = %q, want %q", first.Title, "Cached page")
	}
	if !second.Cached {
		t.Fatal("the second fetch reported a cache miss")
	}
	if second.Title != first.Title {
		t.Fatalf("cached title = %q, want %q", second.Title, first.Title)
	}
}
