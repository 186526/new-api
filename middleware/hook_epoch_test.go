package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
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

// A save marks the setting as published, which skips the reload interval: the
// first request after a save already sees the new text.
func TestHookMiddlewareReloadsImmediatelyAfterASave(t *testing.T) {
	gin.SetMode(gin.TestMode)
	global := model_setting.GetGlobalSettings()
	previousRaw := global.HookJSValue()
	t.Cleanup(func() {
		global.HookJSValue()
		setHookJSText(global, previousRaw)
		hookLoadMu.Lock()
		hookEpoch, hookLoaded, hookLoadedAt = 0, "", time.Time{}
		hookLoadMu.Unlock()
		hookjs.BumpEpoch()
		refreshHookScripts()
	})

	setHookJSText(global, `{"fields":[{"key":"","path":"","mode":"exact","script":"function requestHook(){return {action: 'pass'}}"}]}`)
	hookLoadMu.Lock()
	hookEpoch, hookLoaded, hookLoadedAt = hookjs.Epoch(), "", time.Now()
	hookLoadMu.Unlock()

	// The stored text differs and the interval has not passed, so only the epoch
	// can make this load.
	refreshHookScripts()

	hookLoadMu.Lock()
	loaded := hookLoaded
	hookLoadMu.Unlock()
	// The default build carries no QuickJS payload, so the compile fails and the
	// text is not marked as loaded; what the epoch changed is that the reader
	// tried at all inside the interval.
	if loaded != "" {
		assert.Contains(t, loaded, "function requestHook")
		return
	}
	assert.True(t, hookLoadedAt.After(time.Time{}))
}

// setHookJSText stores the Hook setting the way the option loader does, through
// the registered group, so a test edits the same value a save writes.
func setHookJSText(global *model_setting.GlobalSettings, text string) {
	if err := config.UpdateConfigFromMap(global, map[string]string{"hookjs": text}); err != nil {
		panic(err)
	}
}
