package request

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newStubServer starts a stub server and leaves no cache entry behind for a
// later test to read.
//
// A stub's URL is 127.0.0.1:<ephemeral port> and both caches key an entry on the
// target URL, so once the kernel hands a freed port to a later test the two
// servers share one key and the later fetch answers with the earlier test's
// page. The teardown below advances both cache generations, which puts every
// entry one test stored out of reach of the next test while leaving everything
// that test itself read exactly as the production cache stores it. It runs after
// the test's own assertions, so a test that checks a cache hit still reads the
// entry it wrote.
func newStubServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	return newStubServerAt(t, nil, handler)
}

// newStubServerAt is newStubServer for a test that supplies the listener, which
// is how a test rebinds the exact address a closed server used.
func newStubServerAt(t *testing.T, listener net.Listener, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	if listener != nil {
		server.Listener = listener
	}
	server.Start()
	// Registered first, so it runs after the close below: the server is closed
	// before the generation advances.
	t.Cleanup(func() { advanceStubCacheGenerations(t) })
	t.Cleanup(server.Close)
	return server
}

func advanceStubCacheGenerations(t *testing.T) {
	t.Helper()
	for _, scope := range []*cacheGenerations{&forwardGenerations, &redirectGenerations} {
		if err := scope.invalidate(context.Background(), cacheRedis(), ""); err != nil {
			t.Fatalf("advance the %s cache generation: %v", scope.scope, err)
		}
	}
}
