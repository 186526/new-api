package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPRouter(t *testing.T) {
	setupRelayRouterTestDB(t)
	user := model.User{Username: "mcp-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "mcproutertestkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, model.DB.Create(&token).Error)

	engine := gin.New()
	SetRelayRouter(engine)
	SetMCPRouter(engine)

	for _, test := range []struct {
		name, method, key, origin string
		status                    int
	}{
		{"GET does not support SSE", http.MethodGet, token.Key, "", http.StatusMethodNotAllowed},
		{"POST requires authentication", http.MethodPost, "", "", http.StatusUnauthorized},
		{"POST rejects foreign origin", http.MethodPost, token.Key, "https://foreign.invalid", http.StatusForbidden},
		{"POST works without any tool channel", http.MethodPost, token.Key, "", http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "application/json, text/event-stream")
			if test.key != "" {
				request.Header.Set("Authorization", "Bearer "+test.key)
			}
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			require.Equal(t, test.status, response.Code, response.Body.String())
			if test.status == http.StatusMethodNotAllowed {
				assert.Equal(t, http.MethodPost, response.Header().Get("Allow"))
			}
		})
	}
}
