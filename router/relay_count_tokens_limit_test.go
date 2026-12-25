package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// limitRequestCount pins the request limit of the test to one request in a
// one-minute window, so the second count in it is refused. The in-memory
// limiter keeps its window for the process, so each case starts from an empty
// one and every request of the case belongs to the case's own user.
func limitRequestCount(t *testing.T) {
	t.Helper()

	setRequestLimit(t, 1, 0)
}

// limitRequestSuccessCount pins the same window to a single successful request,
// the case a countTokens answer settles itself.
func limitRequestSuccessCount(t *testing.T) {
	t.Helper()

	setRequestLimit(t, 0, 1)
}

func setRequestLimit(t *testing.T, total, success int) {
	t.Helper()

	previous := struct {
		enabled bool
		minutes int
		total   int
		success int
	}{
		enabled: setting.ModelRequestRateLimitEnabled,
		minutes: setting.ModelRequestRateLimitDurationMinutes,
		total:   setting.ModelRequestRateLimitCount,
		success: setting.ModelRequestRateLimitSuccessCount,
	}
	setting.ModelRequestRateLimitEnabled = true
	setting.ModelRequestRateLimitDurationMinutes = 1
	setting.ModelRequestRateLimitCount = total
	setting.ModelRequestRateLimitSuccessCount = success
	middleware.ResetModelRequestLimitWindow()
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled = previous.enabled
		setting.ModelRequestRateLimitDurationMinutes = previous.minutes
		setting.ModelRequestRateLimitCount = previous.total
		setting.ModelRequestRateLimitSuccessCount = previous.success
	})
}

// TestClaudeCountTokensTakesTheRequestLimit pins that /v1/messages/count_tokens
// is registered outside the request Hook group and still counts against the
// request limit: the second count in the window answers 429.
func TestClaudeCountTokensTakesTheRequestLimit(t *testing.T) {
	limitRequestCount(t)
	key := setupCountTokensTestToken(t, "gemini-3.6-flash")

	originalCountToken := constant.CountToken
	constant.CountToken = false
	t.Cleanup(func() { constant.CountToken = originalCountToken })

	engine := gin.New()
	SetRelayRouter(engine)

	count := func() int {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens?beta=true",
			strings.NewReader(`{"model":"gemini-3.6-flash","messages":[{"role":"user","content":"count this prompt"}]}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("x-api-key", key)
		request.Header.Set("anthropic-version", "2023-06-01")
		engine.ServeHTTP(recorder, request)
		return recorder.Code
	}

	require.Equal(t, http.StatusOK, count())
	assert.Equal(t, http.StatusTooManyRequests, count())
}

// TestGeminiCountTokensTakesTheRequestLimit pins the same for
// /v1beta/models/{model}:countTokens, which is answered before Distribute and
// so applies the limit itself.
func TestGeminiCountTokensTakesTheRequestLimit(t *testing.T) {
	limitRequestCount(t)
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	first := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}`)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}`)
	assert.Equal(t, http.StatusTooManyRequests, recorder.Code, recorder.Body.String())
	assert.Zero(t, upstreamHits.Load(), "a count must not reach the upstream")
}

// TestGeminiCountTokensSettlesTheSuccessCount pins that a successful count
// fills the success-count window of the request limit: the limit runs before
// Distribute for this path, so the count's own answer must settle its slot.
func TestGeminiCountTokensSettlesTheSuccessCount(t *testing.T) {
	limitRequestSuccessCount(t)
	engine, token, upstreamHits := setupGeminiCountTokensGateway(t)

	first := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}`)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	recorder := postGeminiCountTokens(engine, token.Key, "gemini-3.6-flash",
		`{"contents":[{"role":"user","parts":[{"text":"Count this prompt."}]}]}`)
	assert.Equal(t, http.StatusTooManyRequests, recorder.Code, recorder.Body.String())
	assert.Zero(t, upstreamHits.Load(), "a count must not reach the upstream")
}
