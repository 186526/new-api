package request

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/service/redaction"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/stretchr/testify/require"
)

func TestLocalFetchConditionalRevalidation(t *testing.T) {
	const modified = "Wed, 21 Oct 2015 07:28:00 GMT"
	var hits atomic.Int32
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Cache-Control", "max-age=0")
		switch hits.Add(1) {
		case 1:
			w.Header().Set("ETag", `"one"`)
			w.Header().Set("Last-Modified", modified)
			fmt.Fprint(w, "first page")
		case 2:
			if req.Header.Get("If-None-Match") != `"one"` || req.Header.Get("If-Modified-Since") != modified {
				t.Error("missing request validators")
			}
			w.Header().Set("ETag", `"two"`)
			fmt.Fprint(w, "updated page")
		case 3:
			if req.Header.Get("If-None-Match") != `"two"` || req.Header.Get("If-Modified-Since") != "" {
				t.Error("wrong replacement validators")
			}
			w.Header().Set("Cache-Control", "max-age=60")
			w.WriteHeader(http.StatusNotModified)
		default:
			t.Error("revalidated page fetched again")
		}
	}))
	query := Query{URL: server.URL + "/page.md"}
	require.Equal(t, "first page", string(fetchPage(t, server, query).Body))
	updated := fetchPage(t, server, query)
	require.Equal(t, "updated page", string(updated.Body))
	for range 2 {
		hit := fetchPage(t, server, query)
		require.True(t, hit.Cached)
		require.Equal(t, updated.Body, hit.Body)
		require.Equal(t, updated.Meta, hit.Meta)
	}
	require.Equal(t, int32(3), hits.Load())
}

func TestLocalFetchConditionalRedirect(t *testing.T) {
	var requests, checks atomic.Int32
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		switch requests.Add(1) {
		case 1:
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("ETag", `"original"`)
			w.Header().Set("Last-Modified", "Wed, 21 Oct 2015 07:28:00 GMT")
			fmt.Fprint(w, "first page")
		case 2:
			if req.Header.Get("If-None-Match") != `"original"` {
				t.Error("original URL missing validator")
			}
			http.Redirect(w, req, "/other", http.StatusFound)
		case 3:
			if req.Header.Get("If-None-Match") != "" || req.Header.Get("If-Modified-Since") != "" {
				t.Error("request validators reached the redirect target")
			}
			fmt.Fprint(w, "different page")
		}
	}))
	server.Client().CheckRedirect = func(req *http.Request, via []*http.Request) error {
		checks.Add(1)
		return nil
	}
	query := Query{URL: server.URL + "/original"}
	require.Equal(t, "first page", string(fetchPage(t, server, query).Body))
	require.Equal(t, "different page", string(fetchPage(t, server, query).Body))
	require.Equal(t, int32(1), checks.Load())
}

func enablePublicFetch(t *testing.T) {
	t.Helper()
	before := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(before) })
	policy := before
	policy.Enabled = true
	policy.PublicFetch = true
	gatewaypolicy.Publish(policy)
}

func TestLocalFetchPublicCacheScope(t *testing.T) {
	enablePublicFetch(t)
	for _, test := range []struct {
		name, target, control, vary string
		shared, cacheable           bool
	}{
		{"public", "/doc", "public, max-age=60", "Accept-Encoding, User-Agent", true, true},
		{"query", "/doc?q=x", "public", "", false, true},
		{"private", "/doc", "private", "", false, false},
		{"no-store", "/doc", "no-store", "", false, false},
		{"vary-cookie", "/doc", "public", "Cookie", false, false},
		{"vary-star", "/doc", "public", "*", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var hits atomic.Int32
			server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "text/plain")
				w.Header().Set("Cache-Control", test.control)
				w.Header().Set("Vary", test.vary)
				fmt.Fprintf(w, "sample %d", hits.Add(1))
			}))
			read := func(ctx context.Context) Upstream {
				answer, err := localRequesterFor(server).Fetch(ctx, abstract.ChannelContext{}, Query{URL: server.URL + test.target})
				require.NoError(t, err)
				return answer
			}
			first := abstract.WithCacheTenant(t.Context(), 1)
			other := abstract.WithCacheTenant(t.Context(), 2)
			require.False(t, read(first).Cached)
			require.Equal(t, test.cacheable, read(first).Cached)
			require.Equal(t, test.shared, read(other).Cached)
			protected := new(redaction.Session).ProtectedContext(other)
			require.False(t, read(protected).Cached)
			require.False(t, read(protected).Cached)
			_, err := InvalidateWebSearchCache(t.Context(), CacheSelection{Scope: "forward", URL: server.URL + test.target})
			require.NoError(t, err)
			require.False(t, read(first).Cached)
		})
	}
}

func TestFetchSummaryControls(t *testing.T) {
	for _, bad := range []string{`{"summary":true,"offset":0}`, `{"summary":true,"max_chars":10}`, `{"summary":null}`, `{"summary":"true"}`, `{"summary":false,"summary":true}`} {
		_, err := ReadFetchRange([]byte(bad))
		require.ErrorIs(t, err, ErrInvalidFetchRange)
	}
	require.JSONEq(t, `{"url":"doc"}`, string(WithoutFetchRange([]byte(`{"url":"doc","summary":true,"include_links":false}`))))
}
