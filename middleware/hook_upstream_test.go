package middleware

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	require.NoError(t, err)
	return parsed
}

func TestRewrittenTargetChangesOnlyTheAddressTheScriptNames(t *testing.T) {
	current := requireURL(t, "https://api.example.com/v1/chat/completions?a=1")
	rewritten := rewrittenTarget(current, map[string]string{"host": "alt.example.com", "path": "/v1/messages", "query": "b=2"})
	require.NotNil(t, rewritten)
	assert.Equal(t, "https", rewritten.Scheme)
	assert.Equal(t, "alt.example.com", rewritten.Host)
	assert.Equal(t, "/v1/messages", rewritten.Path)
	assert.Equal(t, "b=2", rewritten.RawQuery)
	assert.Equal(t, "/v1/chat/completions", current.Path)

	assert.Nil(t, rewrittenTarget(current, map[string]string{"host": "api.example.com"}))
	assert.Nil(t, rewrittenTarget(current, nil))
}

func TestUpstreamTargetMapHidesCredentialHeaders(t *testing.T) {
	request, err := http.NewRequest(http.MethodPost, "https://api.example.com/v1/chat/completions?a=1", nil)
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer secret")
	request.Header.Set("X-Api-Key", "secret")
	request.Header.Set("Anthropic-Version", "2023-06-01")

	names := hookHeaderNames(request)
	assert.Equal(t, []string{"Anthropic-Version"}, names)
	assert.Equal(t, map[string]string{"host": "api.example.com", "path": "/v1/chat/completions", "query": "a=1", "method": http.MethodPost}, upstreamTargetMap(request))
}
