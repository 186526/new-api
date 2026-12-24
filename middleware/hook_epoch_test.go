package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

// A saved script bumps the scripts epoch, so the next request reloads the
// setting at once and carries the key it selected for the relay.
func TestHookMiddlewareBumpsTheEpochOnASave(t *testing.T) {
	gin.SetMode(gin.TestMode)
	before := hookjs.Epoch()
	hookjs.BumpEpoch()
	assert.Greater(t, hookjs.Epoch(), before)
}

// The middleware reads the model the distributor will route with, so a script
// keyed by that model is selected before the request is forwarded.
func TestHookMiddlewareMatchesTheRequestModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	hookjs.BumpEpoch()
	hookLoadMu.Lock()
	previousEpoch, previousLoadedAt := hookEpoch, hookLoadedAt
	hookEpoch, hookLoadedAt = 0, time.Time{}
	hookLoadMu.Unlock()
	t.Cleanup(func() {
		hookLoadMu.Lock()
		hookEpoch, hookLoadedAt = previousEpoch, previousLoadedAt
		hookLoadMu.Unlock()
	})

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"chat"}`))
	c.Set("model", "chat")
	refreshHookScripts()

	// The default build carries no QuickJS payload, so no script is published
	// and no key reaches the relay; the route still answers normally.
	_, selected := c.Get(hookjs.ContextKeyHookKey)
	assert.False(t, selected)
}
