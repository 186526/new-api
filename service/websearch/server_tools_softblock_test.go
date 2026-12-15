package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/websearch/abstract"
	"github.com/QuantumNous/new-api/service/websearch/request"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/setting/websearch_setting"
	"github.com/gin-gonic/gin"
)

// Every failure that is not a target's answer keeps the gateway error it
// reported before, because nothing in it names a status a caller could relay.
func TestServerToolErrorKeepsTheGatewayFailure(t *testing.T) {
	for _, err := range []error{
		errors.New("dial tcp: connection refused"),
		abstract.ErrUnsupportedChannel,
		errors.New("websearch: parse html: unexpected EOF"),
	} {
		apiErr := serverToolError(err)
		if apiErr.StatusCode != http.StatusInternalServerError {
			t.Fatalf("%v: status = %d, want 500", err, apiErr.StatusCode)
		}
		if apiErr.GetErrorCode() != types.ErrorCodeDoRequestFailed {
			t.Fatalf("%v: code = %q, want %q", err, apiErr.GetErrorCode(), types.ErrorCodeDoRequestFailed)
		}
	}
}

// A page answered with a bot gate is an empty page, not a refusal: the caller
// that releases the reservation for an empty fetch must keep doing so.
func TestServerToolErrorTreatsABlockedPageAsEmpty(t *testing.T) {
	apiErr := serverToolError(ErrEmptyContent)
	if apiErr.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", apiErr.StatusCode)
	}
	if !errors.Is(apiErr, ErrEmptyContent) {
		t.Fatalf("the error no longer names an empty page: %v", apiErr)
	}
}

// Execute is where the status is decided, so this runs the real call against a
// target that refuses it. The in-process fetcher answers it because that needs no
// channel credential, which is also how a deployment runs the fallback.
func TestServerFetchExecutionKeepsTheTargetStatus(t *testing.T) {
	allowLoopbackForServerTool(t)
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			target := startServerToolTarget(t, status,
				`<html><body><h1>Not here</h1></body></html>`)

			_, apiErr := serverFetchTool(t, target).Execute(nil)
			if apiErr == nil {
				t.Fatalf("a %d target answered a successful call", status)
			}
			if apiErr.StatusCode != status {
				t.Fatalf("status = %d, want the target's %d", apiErr.StatusCode, status)
			}
			if apiErr.GetErrorCode() != types.ErrorCodeBadResponseStatusCode {
				t.Fatalf("code = %q, want %q", apiErr.GetErrorCode(), types.ErrorCodeBadResponseStatusCode)
			}
		})
	}
}

// A 200 gate is an empty page: the call succeeds with a body that carries no
// content, which the caller releases the reservation for instead of billing.
func TestServerFetchExecutionReportsAGateAsEmpty(t *testing.T) {
	allowLoopbackForServerTool(t)
	target := startServerToolTarget(t, http.StatusOK,
		`<html><head><title>Just a moment...</title></head>`+
			`<body><h1>Checking your browser before accessing the site.</h1></body></html>`)

	tool := serverFetchTool(t, target)
	answer, apiErr := tool.Execute(nil)
	if apiErr != nil {
		t.Fatalf("a gate was reported as a failed call: %v", apiErr)
	}
	if tool.Billable(answer) {
		t.Fatal("a gate was billed as a page")
	}
	// The answer keeps the title/content shape a page answers with, and the
	// content carries the reason the fetch was refused instead of being blank:
	// a model reading an empty page cannot tell a gate from a blank one and
	// fetches the same URL again.
	var page struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(answer.Body, &page); err != nil {
		t.Fatalf("the refused answer is not the page shape: %v", err)
	}
	if page.Title != "" {
		t.Fatalf("a refused fetch named a page: %q", page.Title)
	}
	if !strings.Contains(page.Content, "the page is a bot gate") {
		t.Fatalf("the answer does not name the block the detector found: %q", page.Content)
	}
	if !strings.Contains(page.Content, "Fetching the same URL again returns the same answer") {
		t.Fatalf("the answer does not tell the model the retry is wasted: %q", page.Content)
	}
}

// allowLoopbackForServerTool lifts the SSRF guard for one test, because a test
// server only listens on a loopback address and the in-process fetcher refuses
// one.
func allowLoopbackForServerTool(t *testing.T) {
	t.Helper()
	settings := system_setting.GetFetchSetting()
	previous := settings.EnableSSRFProtection
	settings.EnableSSRFProtection = false
	t.Cleanup(func() { settings.EnableSSRFProtection = previous })
}

// startServerToolTarget answers one page with the given status.
func startServerToolTarget(t *testing.T, status int, page string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, page)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// serverFetchTool is the authorized execution of one web_fetch call against
// target. The routing policy carries the builtin fallback, because that is the
// policy under which the in-process fetcher runs without a channel: Get returns a
// copy of the published settings, so setting the field on the copy leaves the
// package's own state alone.
func serverFetchTool(t *testing.T, target string) *ServerToolExecution {
	t.Helper()
	settings := websearch_setting.Get()
	settings.BuiltinFallbackEnabled = true

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/tools/fetch", nil)
	c.Request = c.Request.WithContext(abstract.WithRoutingPolicy(context.Background(),
		abstract.RoutingPolicy{Settings: settings}))
	query := request.Query{
		Contract: abstract.ContractToolsFetch,
		URL:      target,
		Raw:      []byte(`{"url":"` + target + `"}`),
	}
	return &ServerToolExecution{Context: c, query: query}
}
