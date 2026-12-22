package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSafeguardRoutesRequireAuthentication(t *testing.T) {
	setupRelayRouterTestDB(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)
	SetRelayRouter(engine)

	for _, test := range []struct{ name, path string }{
		{"public tool", "/v1/tools/safeguard"},
		{"admin test", "/api/option/safeguard_classifier/test"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(`{}`))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			assert.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())
		})
	}
}

func TestSafeguardRoutesAreRegistered(t *testing.T) {
	setupRelayRouterTestDB(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)
	SetRelayRouter(engine)
	registered := map[string]bool{}
	for _, route := range engine.Routes() {
		registered[route.Method+" "+route.Path] = true
	}
	require.True(t, registered["POST /v1/tools/safeguard"])
	require.True(t, registered["POST /api/option/safeguard_classifier/test"])
}
