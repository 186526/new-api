package request

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/service/websearch/abstract"
	"github.com/stretchr/testify/require"
)

const viewAddress = "/code/example.js"
const sourceAddress = "/plain/example.js"
const viewerRawLink = `<a href="../plain/example.js#L4">View Raw</a>`
const missingFileView = `<main><h1>example.js</h1><pre aria-busy="true">Loading...</pre>` + viewerRawLink + `</main>`
const rawJS = "// 中文\nfunction open() {\n\treturn 1;  \n}\n"

type viewerRequests struct {
	views, files atomic.Int32
}

func newFileServer(t *testing.T, markup string, raw http.HandlerFunc) (*httptest.Server, *viewerRequests) {
	t.Helper()
	counts := new(viewerRequests)
	server := newStubServer(t, http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case viewAddress:
			counts.views.Add(1)
			writer.Header().Set("Content-Type", "text/html")
			writer.Header().Set("ETag", `"page"`)
			fmt.Fprint(writer, markup)
		case sourceAddress:
			counts.files.Add(1)
			raw(writer, req)
		default:
			t.Errorf("unexpected target %s", req.URL.Path)
			http.NotFound(writer, req)
		}
	}))
	return server, counts
}

func TestFetchCompleteViewerMatchesRaw(t *testing.T) {
	const markup = `<main><h1>example.js</h1>` + viewerRawLink + `<div><div><a href="#L1">1</a><a href="#L2">2</a><a href="#L3">3</a><a href="#L4">4</a><a href="#L5">5</a></div><div style="white-space: pre"><span>// 中文</span>
<span>function</span> open() {
	return 1;&#32;&#32;
}
</div></div></main>`
	server, counts := newFileServer(t, markup, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, rawJS) })
	keep := true
	page := fetchPage(t, server, Query{URL: server.URL + viewAddress, IncludeLinks: &keep})
	require.Equal(t, rawJS, string(page.Body))
	require.Equal(t, "example.js", page.Title)
	require.Zero(t, counts.files.Load())
	require.Equal(t, int32(1), counts.views.Load())
	query := Query{URL: server.URL + viewAddress, Contract: abstract.ContractToolsFetch}
	view := fetchPage(t, server, query)
	require.Zero(t, counts.files.Load())
	query.URL = server.URL + sourceAddress
	file := fetchPage(t, server, query)
	require.Equal(t, file.Body, view.Body)
	require.NotEmpty(t, view.Meta.Outline)
	require.Equal(t, file.Meta.Outline, view.Meta.Outline)
}

func TestFetchIncompleteViewerUsesOneRawRead(t *testing.T) {
	server, counts := newFileServer(t, missingFileView, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		w.Header().Set("Content-Disposition", `attachment; filename="example.js"`)
		fmt.Fprint(w, rawJS)
	})
	query := Query{URL: server.URL + viewAddress, Contract: abstract.ContractToolsFetch, Surface: SurfaceMCP}
	first := fetchPage(t, server, query)
	require.Equal(t, server.URL+sourceAddress, first.Meta.FinalURL)
	require.Len(t, first.Meta.Outline, 1)
	entry := first.Meta.Outline[0]
	query.Offset, query.MaxChars = entry.Offset, entry.Length
	next := fetchPage(t, server, query)
	require.True(t, next.Cached)
	require.Equal(t, strings.TrimPrefix(rawJS, "// 中文\n"), string(next.Body))
	require.Equal(t, int32(1), counts.views.Load())
	require.Equal(t, int32(1), counts.files.Load())
}

func TestFetchRawFailureKeepsPageWithoutCaching(t *testing.T) {
	for name, raw := range map[string]http.HandlerFunc{
		"404": http.NotFound,
		"HTML": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, missingFileView)
		},
		"binary": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			fmt.Fprint(w, "\x00DATA")
		},
		"different attachment": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Disposition", `attachment; filename="other.js"`)
			fmt.Fprint(w, rawJS)
		},
		"wrong file": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/bad.js", 302) },
		"cross site": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://another.invalid/example.js", 302)
		},
	} {
		t.Run(name, func(t *testing.T) {
			server, counts := newFileServer(t, missingFileView, raw)
			for range 2 {
				answer := fetchPage(t, server, Query{URL: server.URL + viewAddress})
				require.Contains(t, string(answer.Body), "Loading")
				require.True(t, answer.Meta.NoStore)
				require.False(t, answer.Cached)
				require.Equal(t, server.URL+viewAddress, answer.Meta.FinalURL)
			}
			require.Equal(t, int32(2), counts.views.Load())
			require.Equal(t, int32(2), counts.files.Load())
		})
	}
}

func TestFetchViewerRejectsUnconfirmedLinks(t *testing.T) {
	for _, link := range []string{
		"",
		viewerRawLink + `<a href="/alternate/example.js">raw</a>`,
		`<a href="https://other.invalid/example.js">Raw</a>`,
		`<a href="/plain/example.js">Documentation</a>`,
		`<a download href="/plain/other.js">Download</a>`,
		`<a href="/code/example.js#L1">Raw</a>`,
	} {
		server, counts := newFileServer(t, strings.Replace(missingFileView, viewerRawLink, link, 1), http.NotFound)
		answer := fetchPage(t, server, Query{URL: server.URL + viewAddress})
		require.Contains(t, string(answer.Body), "Loading")
		require.Zero(t, counts.files.Load())
	}
}

func TestFetchViewerIgnoresLinksInsideSource(t *testing.T) {
	for _, markup := range []string{
		`<div><div id="LC1">partial</div><div id="LC3">` + viewerRawLink + `</div></div>`,
		`<table data-truncated="true"><tr><th>1</th><td>partial ` + viewerRawLink + `</td></tr></table>`,
	} {
		server, counts := newFileServer(t, markup, http.NotFound)
		original := fetchPage(t, server, Query{URL: server.URL + viewAddress})
		require.Contains(t, string(original.Body), "partial")
		require.Zero(t, counts.files.Load())
	}
}

func TestFetchRawDestinations(t *testing.T) {
	for _, test := range []struct {
		from, to string
		ok       bool
	}{
		{"view.example.co.uk", "https://raw.example.co.uk/example.js", true},
		{"view.example.co.uk", "https://raw.other.co.uk/example.js", false},
		{"first.github.io", "https://second.github.io/example.js", false},
		{"view.example.org", "https://name@view.example.org/example.js", false},
		{"view.example.org", "http://view.example.org/example.js", false},
		{"view.example.org", "ftp://view.example.org/example.js", false},
	} {
		page := &url.URL{Scheme: "https", Host: test.from, Path: viewAddress}
		link, err := page.Parse(test.to)
		require.NoError(t, err)
		require.Equal(t, test.ok, localRawDestination(page, link, "example.js"), test.to)
	}
}

func TestFetchViewerRejectsGates(t *testing.T) {
	const login = `<h1>Sign in</h1><form><input type="password"></form>`
	for _, html := range []string{
		login + `<pre>console.log("user")</pre>`,
		login + missingFileView,
		localCloudflareInterstitial() + missingFileView,
		localCloudflareInterstitial() + `<pre>console.log("user")</pre>`,
	} {
		server, counts := newFileServer(t, html, http.NotFound)
		_, err := localRequesterFor(server).extract(t.Context(), server.URL+viewAddress, 8192)
		require.ErrorAs(t, err, new(localSoftBlockError))
		require.Zero(t, counts.files.Load())
	}
}

func TestFetchRawViewerDisablesValidation(t *testing.T) {
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
			t.Error("a composite document cannot be validated by either resource alone")
		}
		if r.URL.Path == viewAddress {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("ETag", `"viewer"`)
			w.Header().Set("Cache-Control", "no-cache")
			fmt.Fprint(w, missingFileView)
			return
		}
		w.Header().Set("ETag", `"file"`)
		w.Header().Set("Cache-Control", "max-age=3600")
		fmt.Fprint(w, rawJS)
	}))
	download := localDownload{target: server.URL + viewAddress, mode: localFetchMode{limit: 8192}, key: "view", revalidate: true, ttl: time.Hour}
	previous := forwardEntry{}
	for range 2 {
		next, err := download.read(t.Context(), server.Client(), previous)
		require.NoError(t, err)
		require.Equal(t, rawJS, string(next.Body))
		require.Empty(t, next.Header)
		require.LessOrEqual(t, next.publication.retention, time.Duration(0))
		previous = next
	}
}

func TestFetchRawSharedDeadline(t *testing.T) {
	server, _ := newFileServer(t, missingFileView, http.NotFound)
	target, err := url.Parse(server.URL + sourceAddress)
	require.NoError(t, err)
	raw := localRawRead{target: target, budget: newLocalBodyBudget(128)}
	download := localDownload{}
	view := forwardEntry{Body: []byte("Loading"), publication: &localPublication{}}
	expired, stop := context.WithTimeoutCause(t.Context(), 0, errLocalFetchTimeout)
	defer stop()
	result, err := download.completeView(expired, server.Client(), raw, view)
	require.NoError(t, err)
	require.Equal(t, view.Body, result.Body)
	require.True(t, result.publication.noStore)

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = download.completeView(cancelled, server.Client(), raw, view)
	require.ErrorIs(t, err, context.Canceled)
}

func TestFetchRawDeadlineAndBudget(t *testing.T) {
	server, counts := newFileServer(t, missingFileView, func(w http.ResponseWriter, r *http.Request) {
		if countsHeader := r.Header.Get("User-Agent"); countsHeader == "timeout" {
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, rawJS)
	})
	target := server.URL + viewAddress
	page, err := localRequesterFor(server).extract(t.Context(), target, int64(len(missingFileView)+5))
	require.NoError(t, err)
	require.Contains(t, page.Content, "Loading")
	require.Equal(t, int32(1), counts.files.Load())
	page, err = localRequesterFor(server).extract(t.Context(), target, int64(len(missingFileView)+len(rawJS)))
	require.NoError(t, err)
	require.Equal(t, rawJS, page.Content)
	client := *server.Client()
	client.Timeout = 300 * time.Millisecond
	page, err = (localRequester{client: &client}).extractMode(t.Context(), target, target, localFetchMode{limit: 4096, userAgent: "timeout"})
	require.NoError(t, err)
	require.Contains(t, page.Content, "Loading")
	require.Equal(t, int32(3), counts.files.Load())
}

func TestFetchRawHonorsStricterCachePolicy(t *testing.T) {
	for _, directive := range []string{"no-store", "private", "max-age=0"} {
		t.Run(directive, func(t *testing.T) {
			server, counts := newFileServer(t, missingFileView, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("If-None-Match") != "" {
					t.Error("viewer validator sent to raw target")
				}
				w.Header().Set("Cache-Control", directive)
				w.Header().Set("ETag", `"raw"`)
				fmt.Fprint(w, rawJS)
			})
			for range 2 {
				read, err := localRequesterFor(server).Fetch(t.Context(), abstract.ChannelContext{}, Query{URL: server.URL + viewAddress})
				require.NoError(t, err)
				require.Equal(t, rawJS, string(read.Body))
				require.False(t, read.Cached)
			}
			require.Equal(t, int32(2), counts.views.Load())
			require.Equal(t, int32(2), counts.files.Load())
		})
	}
}
