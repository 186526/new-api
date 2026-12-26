package request

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/service/redaction"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestFetchSummaryCacheGenerationAndIsolation(t *testing.T) {
	target := "https://example.test/summary"
	ctx := abstract.WithCacheTenant(t.Context(), 32)
	tenant := func(ctx context.Context) SummaryCache { return NewSummaryCache(ctx, target, time.Hour) }
	clear := func() {
		_, err := InvalidateWebSearchCache(ctx, CacheSelection{Scope: "forward", URL: target})
		require.NoError(t, err)
	}
	clear()
	var calls int
	generate := func() (string, error) { calls++; return fmt.Sprint(calls), nil }
	get := func(cache SummaryCache, digest string, hit bool) string {
		result, found, err := cache.GetOrGenerate(ctx, digest, generate)
		require.NoError(t, err)
		require.Equal(t, hit, found)
		return result
	}
	first := tenant(ctx)
	require.Equal(t, "1", get(first, "page", false))
	require.Equal(t, "1", get(tenant(ctx), "page", true))
	get(tenant(ctx), "changed-body", false)
	get(tenant(abstract.WithCacheTenant(ctx, 31)), "page", false)
	get(tenant(abstract.WithRoutingPolicy(ctx, abstract.RoutingPolicy{Group: "other"})), "page", false)
	protected := tenant(new(redaction.Session).ProtectedContext(ctx))
	get(protected, "page", false)
	get(protected, "page", false)
	clear()
	get(first, "late-publication", false)
	get(tenant(ctx), "late-publication", false)
	get(tenant(ctx), "page", false)
	require.Equal(t, 9, calls)
}

func TestFetchSummaryCacheCoalescesBilledCalls(t *testing.T) {
	ctx := abstract.WithCacheTenant(t.Context(), 54)
	cache := NewSummaryCache(ctx, "https://example.test/concurrent", time.Minute)
	digest := time.Now().String()
	var calls atomic.Int32
	var group sync.WaitGroup
	start := make(chan struct{})
	for range 10 {
		group.Go(func() {
			<-start
			value, _, err := cache.GetOrGenerate(ctx, digest, func() (string, error) {
				calls.Add(1)
				return "answer", nil
			})
			if err != nil || value != "answer" {
				t.Error("missing shared summary")
			}
		})
	}
	close(start)
	group.Wait()
	require.Equal(t, int32(1), calls.Load())
}

func TestFetchSummaryRedisLockOwner(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer client.Close()
	require.NoError(t, client.Set(t.Context(), "summary-test", "new", time.Minute).Err())
	releaseSummaryLock(client, "summary-test", "old")
	require.True(t, server.Exists("summary-test"))
	releaseSummaryLock(client, "summary-test", "new")
	require.False(t, server.Exists("summary-test"))
}

func TestFetchSummarySectionsOnFullSource(t *testing.T) {
	prefix := "package sample\n" + strings.Repeat("// "+strings.Repeat("字", 96)+"\n", 260)
	source := prefix + "func Last() {\n" + strings.Repeat("// "+strings.Repeat("end", 30)+"\n", 200) + "}\n"
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, source)
	}))
	query := Query{Contract: abstract.ContractToolsFetch, URL: server.URL + "/test.go", Surface: SurfaceHTTP}
	first := fetchPage(t, server, query)
	require.True(t, first.Meta.Truncated)
	query.Summary = true
	whole := fetchPage(t, server, query)
	require.True(t, whole.Cached)
	require.False(t, whole.Meta.Truncated)
	sections := SummarySections(string(whole.Body), "go")
	require.Len(t, sections, 2)
	require.Equal(t, utf8.RuneCountInString(prefix), sections[1].Offset)
	require.True(t, strings.HasPrefix(sections[1].Text, "func Last"))
	require.Equal(t, string(whole.Body), sections[0].Text+sections[1].Text)
	require.Contains(t, SummaryFallback("", string(whole.Body), "go").Content, "Last")
	minified := strings.Repeat("字", 41000)
	fallback := SummarySections(minified, "go")
	require.Len(t, fallback, 2)
	require.Equal(t, minified, fallback[0].Text+fallback[1].Text)
}

func TestFetchSummarySectionsOnHeadings(t *testing.T) {
	prefix := "## Alpha\n" + strings.Repeat("中", 30000) + "\n"
	text := prefix + "## Beta\n" + strings.Repeat("b", 20000)
	sections := SummarySections(text, "")
	require.Len(t, sections, 2)
	require.Equal(t, prefix, sections[0].Text)
	require.Equal(t, sections[0].Length, sections[1].Offset)
	require.Nil(t, SummarySections(strings.Repeat("x", MaxPagingMaxChars+1), ""))
}
