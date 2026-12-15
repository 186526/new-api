package request

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
)

// pagingPage is one page written with headings, so a reader can page from one
// section to the next. Each section holds enough prose that a small range cuts
// the page well before its end.
func pagingBody() string {
	return strings.Repeat("The body of this section, written to be long enough to page. ", 12)
}

var pagingPage = `<html><head><title>A long page</title></head><body><article>` +
	`<h1>A long page</h1>` +
	`<h2>First section</h2><p>` + pagingBody() + `</p>` +
	`<h2>Second section</h2><p>` + pagingBody() + `</p>` +
	`<h2>Third section</h2><p>` + pagingBody() + `</p>` +
	`</article></body></html>`

// pagingServer answers pagingPage and counts the reads it performed, so a test
// can tell a cache hit from a refetch. The reads are per test because the server
// is closed with it.
func pagingServer(t *testing.T, hits *atomic.Int32, agents *[]string) *httptest.Server {
	t.Helper()
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		if agents != nil {
			*agents = append(*agents, r.UserAgent())
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(pagingPage))
	}))
	t.Cleanup(server.Close)
	return server
}

// fetchPage runs one fetch against one page server. The URL is only defaulted to
// the server's own address, so a test that names an address of its own (an anchor
// of the page, say) keeps it.
func fetchPage(t *testing.T, server *httptest.Server, query Query) Upstream {
	t.Helper()
	if query.URL == "" {
		query.URL = server.URL
	}
	upstream, err := localRequesterFor(server).Fetch(context.Background(), abstract.ChannelContext{}, query)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	return upstream
}

// A fetch with no new argument answers the whole page, which is what every
// caller that predates paging receives.
func TestLocalFetchWithoutPagingAnswersTheWholePage(t *testing.T) {
	body := string(fetchPage(t, pagingServer(t, nil, nil), Query{}).Body)
	if strings.Contains(body, "[TRUNCATED") {
		t.Errorf("an unpaged answer carries a truncation footer:\n%s", body)
	}
	for _, section := range []string{"## First section", "## Second section", "## Third section"} {
		if !strings.Contains(body, section) {
			t.Errorf("the whole page is missing %q:\n%s", section, body)
		}
	}
}

// A range is answered from the page and the whole page stays cached, so reading
// the next range does not read the source again.
func TestLocalFetchSlicesWithoutRefetching(t *testing.T) {
	var hits atomic.Int32
	server := pagingServer(t, &hits, nil)

	first := string(fetchPage(t, server, Query{MaxChars: 80}).Body)
	if !strings.Contains(first, "[TRUNCATED: showing chars 0..80 of ") {
		t.Fatalf("the first range does not name the range it shows:\n%s", first)
	}
	if !strings.Contains(first, "Heading outline (offset | heading):") {
		t.Fatalf("the first range carries no heading outline:\n%s", first)
	}
	if hits.Load() != 1 {
		t.Fatalf("the first fetch read the page %d times", hits.Load())
	}

	second := fetchPage(t, server, Query{Offset: 80, MaxChars: 80})
	if hits.Load() != 1 {
		t.Errorf("turning to the next range read the page again: %d reads", hits.Load())
	}
	if !second.Cached {
		t.Errorf("the second range was not answered from the cache")
	}
	if !strings.Contains(string(second.Body), "[TRUNCATED: showing chars 80..160 of ") {
		t.Errorf("the second range does not name the range it shows:\n%s", string(second.Body))
	}
}

// The cache keeps the whole page whatever range was asked for first, so a later
// whole-page answer is the page rather than the stored slice.
func TestLocalFetchCacheKeepsTheWholePage(t *testing.T) {
	var hits atomic.Int32
	server := pagingServer(t, &hits, nil)

	sliced := fetchPage(t, server, Query{MaxChars: 60})
	whole := fetchPage(t, server, Query{})
	if hits.Load() != 1 {
		t.Errorf("the whole-page answer read the page again: %d reads", hits.Load())
	}
	if strings.Contains(string(whole.Body), "[TRUNCATED") {
		t.Errorf("the whole-page answer is the stored slice rather than the page:\n%s", string(whole.Body))
	}
	if !strings.Contains(string(whole.Body), "## Third section") {
		t.Errorf("the whole-page answer is missing the end of the page:\n%s", string(whole.Body))
	}
	if utf8.RuneCountInString(string(sliced.Body)) >= utf8.RuneCountInString(string(whole.Body)) {
		t.Errorf("the sliced answer is not shorter than the page")
	}
}

// An offset past the end of the page answers nothing rather than a part of the
// page, and an offset with no length answers the rest of it.
func TestLocalFetchAnswersAnOffsetPastTheEnd(t *testing.T) {
	total := utf8.RuneCountInString(string(fetchPage(t, pagingServer(t, nil, nil), Query{}).Body))

	server := pagingServer(t, nil, nil)
	past := fetchPage(t, server, Query{Offset: total + 100, MaxChars: 100})
	if len(past.Body) != 0 {
		t.Errorf("an offset past the end answered %d characters", utf8.RuneCountInString(string(past.Body)))
	}

	rest := fetchPage(t, server, Query{Offset: total / 2})
	if len(rest.Body) == 0 {
		t.Fatalf("an offset with no length answered nothing")
	}
	whole := string(fetchPage(t, server, Query{}).Body)
	if !strings.HasPrefix(string(rest.Body), string([]rune(whole)[total/2:total/2+10])) {
		t.Errorf("an offset with no length does not start where it was asked to: %q", string(rest.Body)[:min(40, len(rest.Body))])
	}
}

// A page is cut on a rune boundary, so a range never splits a character.
func TestLocalFetchSlicesOnARuneBoundary(t *testing.T) {
	page := `<html><body><article><h1>中文标题</h1><p>` + strings.Repeat("这是一段用来测试翻页的中文正文。", 40) + `</p></article></body></html>`
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)

	for offset := 0; offset < 120; offset += 7 {
		upstream := fetchPage(t, server, Query{Offset: offset, MaxChars: 11})
		if !utf8.Valid(upstream.Body) {
			t.Fatalf("the range at %d is not valid UTF-8", offset)
		}
		if strings.ContainsRune(string(upstream.Body), utf8.RuneError) {
			t.Errorf("the range at %d carries a replacement character", offset)
		}
	}
}

// A caller that does not want the page's links keeps the body and loses the
// appendix, and the two readings are two cache entries because the appendix is
// joined into the body before it is stored.
func TestLocalFetchDropsTheLinkAppendixWhenAsked(t *testing.T) {
	page := `<html><head><title>An article</title></head><body><article><h1>An article</h1><p>` + strings.Repeat("The body of the page. ", 20) + `</p></article>` +
		`<footer><a href="https://example.test/archive">The archive of this site</a></footer></body></html>`
	var hits atomic.Int32
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)

	withLinks := string(fetchPage(t, server, Query{}).Body)
	if !strings.Contains(withLinks, "The archive of this site") {
		t.Fatalf("the page's link appendix is missing:\n%s", withLinks)
	}
	withoutLinks := string(fetchPage(t, server, Query{IncludeLinks: boolPointer(false)}).Body)
	if strings.Contains(withoutLinks, "The archive of this site") {
		t.Errorf("the answer keeps the link appendix after include_links=false:\n%s", withoutLinks)
	}
	if hits.Load() != 2 {
		t.Errorf("the two modes share one cache entry: %d reads", hits.Load())
	}
}

// The cache key drops a bare #fragment, so two anchors of one page are one entry,
// and folds in the user agent, so changing the agent reads the page again.
func TestLocalFetchCacheKeyFollowsTheFragmentAndTheAgent(t *testing.T) {
	var hits atomic.Int32
	var agents []string
	server := pagingServer(t, &hits, &agents)

	fetchPage(t, server, Query{URL: server.URL + "#first"})
	second := fetchPage(t, server, Query{URL: server.URL + "#second"})
	if hits.Load() != 1 {
		t.Errorf("two anchors of one page read the source %d times", hits.Load())
	}
	if !second.Cached {
		t.Errorf("the second anchor was not answered from the same entry")
	}
	if len(agents) != 1 || strings.HasSuffix(agents[0], "#") {
		t.Errorf("the fetch sent the fragment to the source: %q", agents)
	}

	settings := config.GlobalConfig.Get("websearch_setting").(*websearch_setting.WebSearchSetting)
	previous := *settings
	t.Cleanup(func() {
		*settings = previous
		if err := websearch_setting.UpdateAndSync(); err != nil {
			t.Fatalf("restore the local fetch agent: %v", err)
		}
	})
	settings.LocalFetchUserAgent = "a custom agent"
	if err := websearch_setting.UpdateAndSync(); err != nil {
		t.Fatalf("set the local fetch agent: %v", err)
	}

	fetchPage(t, server, Query{})
	if hits.Load() != 2 {
		t.Errorf("a changed user agent answered from the old entry: %d reads", hits.Load())
	}
	if len(agents) != 2 || agents[1] != "a custom agent" {
		t.Errorf("the fetch did not name itself with the new agent: %q", agents)
	}
}

func boolPointer(value bool) *bool {
	return &value
}
