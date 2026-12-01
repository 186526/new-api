package websearch_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/service/websearch"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/service/websearch/request"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/setting/websearch_setting"

	"github.com/stretchr/testify/require"
)

// allowLoopbackFetch lifts the SSRF guard for one test, because a test server
// only listens on a loopback address and the in-process fetcher refuses one.
func allowLoopbackFetch(t *testing.T) {
	t.Helper()
	settings := system_setting.GetFetchSetting()
	previous := settings.EnableSSRFProtection
	settings.EnableSSRFProtection = false
	t.Cleanup(func() { settings.EnableSSRFProtection = previous })
}

// serveFetchPage answers one page for the in-process fetcher.
func serveFetchPage(t *testing.T, page string) *httptest.Server {
	t.Helper()
	return serveFetchPageCounting(t, page, nil)
}

// serveFetchPageCounting is serveFetchPage for a test that counts the reads the
// page server actually performed.
func serveFetchPageCounting(t *testing.T, page string, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	allowLoopbackFetch(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = strings.NewReader(page).WriteTo(w)
	}))
	t.Cleanup(server.Close)
	return server
}

// fetchOnePage answers one page through one fetch contract, which is the only
// way to say what a client receives rather than what the abstraction holds.
func fetchOnePage(t *testing.T, url string, contract abstract.Contract, fetchTTL int) websearch.Answer {
	t.Helper()
	// Local Fetch runs without a channel only when the builtin fallback is on,
	// which is the routing policy a deployment turns on to use it at all.
	ctx := abstract.WithRoutingPolicy(context.Background(), abstract.RoutingPolicy{
		Settings: websearch_setting.WebSearchSetting{BuiltinFallbackEnabled: true},
	})
	var channel abstract.ChannelContext
	channel.Settings.WebSearchFetchCacheTTLSeconds = fetchTTL
	answer, err := websearch.Fetch(ctx, channel, request.Query{Contract: contract, URL: url})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, answer.StatusCode)
	return answer
}

// The page's own <title> is what tools/fetch reports, and the same page through
// moonshot/fetch opens with that title as a level-1 heading. The body carries no
// heading of its own, so nothing is duplicated.
func TestFetchReportsTheLocalPageTitleOnBothContracts(t *testing.T) {
	page := `<html><head><title>An article about things</title></head><body><article>` +
		`<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p></article></body></html>`
	server := serveFetchPage(t, page)

	for _, testCase := range []struct {
		name      string
		contract  abstract.Contract
		firstLine string
		want      []string
	}{
		{
			name:     "tools/fetch writes the title member",
			contract: abstract.ContractToolsFetch,
			want:     []string{`"title":"An article about things"`},
		},
		{
			name:      "moonshot/fetch opens with the title as a heading",
			contract:  abstract.ContractMoonshotFetch,
			firstLine: "# An article about things",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			body := string(fetchOnePage(t, server.URL, testCase.contract, 0).Body)
			for _, want := range testCase.want {
				require.Contains(t, body, want)
			}
			if testCase.firstLine != "" {
				require.Equal(t, testCase.firstLine, strings.SplitN(body, "\n", 2)[0])
			}
			require.Contains(t, body, "This is the body of the page.")
		})
	}
}

// The title is carried beside the body rather than inside it, so a cache hit
// answers with the title the page was read with.
func TestFetchReportsTheSameTitleOnACacheHit(t *testing.T) {
	page := `<html><head><title>A cached article</title></head><body><article>` +
		`<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p></article></body></html>`

	var hits atomic.Int32
	server := serveFetchPageCounting(t, page, &hits)

	for _, contract := range []abstract.Contract{abstract.ContractToolsFetch, abstract.ContractMoonshotFetch} {
		t.Run(string(contract), func(t *testing.T) {
			// The two contracts key separate entries, so each one reads the page
			// once and is then answered from the cache.
			target := server.URL + "/cached/" + string(contract)
			miss := fetchOnePage(t, target, contract, 60)
			hit := fetchOnePage(t, target, contract, 60)
			require.True(t, hit.Cached, "the second fetch must be answered from the cache")
			require.Equal(t, string(miss.Body), string(hit.Body))
			require.Contains(t, string(hit.Body), "A cached article")
		})
	}
	require.EqualValues(t, 2, hits.Load(), "each contract must read the page exactly once")
}

// A body that already opens with its own level-1 heading keeps it, and the title
// is not written a second time. A deeper heading is not a title, so the page's
// title is still written above it.
func TestMoonshotFetchDoesNotRepeatALeadingHeading(t *testing.T) {
	body := `<p>` + strings.Repeat("This is the body of the page. ", 40) + `</p>`
	cases := []struct {
		name      string
		page      string
		firstLine string
		title     string
	}{
		{
			name:      "an ATX level-1 heading stands in for the title",
			page:      `<html><head><title>An article</title></head><body><article><h1>An article</h1>` + body + `</article></body></html>`,
			firstLine: "# An article",
			title:     "An article",
		},
		{
			name:      "a level-2 heading does not, so the title is added",
			page:      `<html><head><title>An article</title></head><body><article><h2>Section</h2>` + body + `</article></body></html>`,
			firstLine: "# An article",
			title:     "An article",
		},
		{
			name:      "a page without a title opens with its own heading",
			page:      `<html><body><article><h2>Section</h2>` + body + `</article></body></html>`,
			firstLine: "## Section",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server := serveFetchPage(t, testCase.page)
			got := string(fetchOnePage(t, server.URL, abstract.ContractMoonshotFetch, 0).Body)
			require.Equal(t, testCase.firstLine, strings.SplitN(got, "\n", 2)[0])
			if testCase.title != "" {
				require.Equal(t, 1, strings.Count(got, "# "+testCase.title+"\n"),
					"the title must be written once:\n%s", got)
			}
			require.Contains(t, got, "This is the body of the page.")
		})
	}
}
