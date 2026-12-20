package request

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// A GitHub blob address is a viewer page, so the fetch is rewritten to the raw
// file. The rewrite keeps the address's query and drops its fragment; an address
// that names no file is left alone.
func TestLocalFetchTargetRewritesAGitHubBlobAddress(t *testing.T) {
	cases := map[string]string{
		"https://github.com/o/r/blob/main/src/a.ts":       "https://raw.githubusercontent.com/o/r/main/src/a.ts",
		"https://github.com/O/R/blob/v1.2.3/a/b.go?x=1":   "https://raw.githubusercontent.com/O/R/v1.2.3/a/b.go?x=1",
		"https://GitHub.com/o/r/blob/main/a.ts#L10-L20":   "https://raw.githubusercontent.com/o/r/main/a.ts",
		"https://github.com:443/o/r/blob/main/a.ts":       "https://raw.githubusercontent.com/o/r/main/a.ts",
		"https://github.com:8443/o/r/blob/main/a.ts":      "https://github.com:8443/o/r/blob/main/a.ts",
		"https://github.com/o/r/tree/main/src":            "https://github.com/o/r/tree/main/src",
		"https://github.com/o/r/blob/main/":               "https://github.com/o/r/blob/main/",
		"https://github.com/o/r/blob":                     "https://github.com/o/r/blob",
		"https://gist.github.com/o/r/blob/main/a.ts":      "https://gist.github.com/o/r/blob/main/a.ts",
		"https://raw.githubusercontent.com/o/r/main/a.ts": "https://raw.githubusercontent.com/o/r/main/a.ts",
	}
	for address, want := range cases {
		if got := localFetchTarget(address); got != want {
			t.Errorf("localFetchTarget(%q) = %q, want %q", address, got, want)
		}
	}
}

// A target's refusal names the address the client pasted, not the host the
// rewritten fetch was sent to, so a blob page that is missing reads as the page
// the caller asked for.
func TestLocalFetchTargetReportsTheAddressAsPasted(t *testing.T) {
	server := newStubServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)

	pasted := "https://github.com/o/r/blob/main/missing.ts"
	_, err := localRequesterFor(server).extractMode(context.Background(),
		server.URL+"/missing.ts", pasted, localFetchMode{limit: 1 << 16, userAgent: "test"})
	if err == nil {
		t.Fatal("a 404 answered the fetch instead of failing it")
	}
	var refusal localFetchStatusError
	if !errors.As(err, &refusal) {
		t.Fatalf("the refusal is not a status error: %v", err)
	}
	if refusal.URL != pasted {
		t.Errorf("the refusal names %q, want the address as pasted %q", refusal.URL, pasted)
	}
	if !strings.Contains(err.Error(), pasted) {
		t.Errorf("the message does not name the pasted address: %v", err)
	}
}
